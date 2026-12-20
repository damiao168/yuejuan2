package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/org"
)

func TestExamCommandRepairTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin, runtimeDSN := repairPostgresFixture(t, dsn)
	runtime, closeRuntime, err := db.OpenPostgres(config.PostgresConfig{
		DSN: runtimeDSN, TenantRLSEnabled: true, MaxOpenConns: 2, MaxIdleConns: 1,
	})
	if err != nil {
		t.Fatal("configure isolated repair runtime pool")
	}
	t.Cleanup(func() { _ = closeRuntime() })
	// 两租户使用同一命令键，并各自在场次提交后留下 processing 回执。
	own, ownSession := seedExamCommandRepair(t, admin, runtime, exam.ExamSessionCommandRoute)
	other, otherSession := seedExamCommandRepair(t, admin, runtime, exam.LegacyExamSessionCommandRoute)
	readReceipt := func(input idempotency.BeginInput) (id, snapshot string) {
		t.Helper()
		err := admin.QueryRowContext(t.Context(), `SELECT id::text,to_jsonb(r)::text FROM idempotency_record r
WHERE tenant_id=$1 AND actor_id=$2 AND method=$3 AND route=$4 AND idempotency_key=$5`,
			input.TenantID, input.ActorID, input.Method, input.Route, input.Key).Scan(&id, &snapshot)
		if err != nil {
			t.Fatal(err)
		}
		return id, snapshot
	}
	ownID, ownBefore := readReceipt(own)
	otherID, otherBefore := readReceipt(other)

	run := func(target idempotency.BeginInput, sessionID string, apply bool, wantState, wantReason string, wantMutations int) {
		t.Helper()
		args := []string{"--database-url", runtimeDSN, "--tenant-id", target.TenantID}
		mode := "dry-run"
		if apply {
			args = append(args, "--apply")
			mode = "apply"
		}
		var output bytes.Buffer
		if err := runRepairCommand(args, &output, &output); err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(&output)
		var before struct {
			Mode     string           `json:"mode"`
			Count    int              `json:"count"`
			Commands []commandFinding `json:"exam_command_findings"`
		}
		wantRepairs := 0
		if wantState != "" {
			wantRepairs = 1
		}
		if err := decoder.Decode(&before); err != nil || before.Mode != mode || before.Count != wantRepairs || len(before.Commands) != wantRepairs {
			t.Fatalf("%s findings=%+v, want %d, err=%v", mode, before, wantRepairs, err)
		}
		if wantRepairs == 1 {
			f := before.Commands[0]
			wantAction := "complete_replay_from_business_fact"
			wantStatus := "completed"
			if wantState == "ambiguous" || wantReason != "" {
				wantAction = "use_business_command_recovery"
			}
			if wantReason == "command_needs_review" {
				wantStatus = "needs_review"
			}
			if f.TenantID != target.TenantID || f.ActorID != target.ActorID || f.CommandID != target.Key || f.SessionID != sessionID ||
				f.CommandStatus != wantStatus || f.ReplayState != wantState || f.Action != wantAction || f.Reason != wantReason {
				t.Fatalf("unexpected repair finding: %+v", f)
			}
		}
		if apply {
			var after struct {
				Applied   bool `json:"applied"`
				Mutations int  `json:"mutations"`
			}
			if err := decoder.Decode(&after); err != nil || !after.Applied || after.Mutations != wantMutations {
				t.Fatalf("apply result=%+v, want %d mutations, err=%v", after, wantMutations, err)
			}
		}
		if target.TenantID == own.TenantID {
			if _, got := readReceipt(other); got != otherBefore {
				t.Fatalf("%s changed the other tenant's pending receipt", mode)
			}
		}
	}
	run(own, ownSession.ID, false, "processing", "", 0)
	if _, got := readReceipt(own); got != ownBefore {
		t.Fatal("dry-run changed the pending receipt")
	}

	// 先取得可补写的诊断，再分别撤权、换校、停用、转入复核。旧诊断和重新执行都不得写入原来的 201。
	ctx := db.WithTenant(t.Context(), own.TenantID)
	eligible, err := inspectExamCommandFindings(ctx, runtime, own.TenantID, "", "")
	if err != nil || len(eligible) != 1 || eligible[0].Action != "complete_replay_from_business_fact" {
		t.Fatalf("failed to inspect the original authorization: count=%d err=%v", len(eligible), err)
	}
	assertBlocked := func(reason string) {
		t.Helper()
		after, err := applyRepairTransaction(ctx, runtime, own.TenantID, "", nil, eligible)
		if err == nil || !strings.Contains(err.Error(), reason) || after.mutations != 0 {
			t.Fatalf("stale inspection accepted after %s: mutations=%d err=%v", reason, after.mutations, err)
		}
		run(own, ownSession.ID, true, "processing", reason, 0)
		if _, got := readReceipt(own); got != ownBefore {
			t.Fatalf("repair changed the pending receipt after %s", reason)
		}
	}
	execRepairTestSQL(t, admin, `UPDATE role_permission SET deleted_at=now() WHERE tenant_id=$1`, own.TenantID)
	assertBlocked("actor_permission_denied")
	execRepairTestSQL(t, admin, `UPDATE role_permission SET deleted_at=NULL WHERE tenant_id=$1`, own.TenantID)
	var newSchool string
	if err := admin.QueryRowContext(t.Context(), `INSERT INTO school(tenant_id,code,name,status)
VALUES($1,'synthetic-transfer','Synthetic transfer school','active') RETURNING id::text`, own.TenantID).Scan(&newSchool); err != nil {
		t.Fatal(err)
	}
	execRepairTestSQL(t, admin, `UPDATE app_user SET school_id=$2 WHERE id=$1`, own.ActorID, newSchool)
	assertBlocked("actor_scope_denied")
	execRepairTestSQL(t, admin, `UPDATE app_user SET school_id=$2 WHERE id=$1`, own.ActorID, ownSession.SchoolID)
	execRepairTestSQL(t, admin, `UPDATE app_user SET deleted_at=now() WHERE id=$1`, own.ActorID)
	assertBlocked("actor_unavailable")
	execRepairTestSQL(t, admin, `UPDATE app_user SET deleted_at=NULL WHERE id=$1`, own.ActorID)
	execRepairTestSQL(t, admin, `UPDATE exam_session SET command_status='needs_review' WHERE id=$1`, ownSession.ID)
	assertBlocked("command_needs_review")
	execRepairTestSQL(t, admin, `UPDATE exam_session SET command_status='completed' WHERE id=$1`, ownSession.ID)
	run(own, ownSession.ID, true, "processing", "", 1)
	_, completed := readReceipt(own)
	replay, reserved, err := idempotency.NewPostgresStore(runtime).Begin(db.WithTenant(t.Context(), own.TenantID), own)
	if err != nil || reserved || replay.State != "completed" || replay.RequestHash != own.RequestHash ||
		replay.ResponseStatus != http.StatusCreated || replay.ResponseHeaders["Content-Type"] != "application/json" {
		t.Fatalf("transport replay: state=%s reserved=%t status=%d err=%v", replay.State, reserved, replay.ResponseStatus, err)
	}
	var body struct {
		Session exam.ExamSession `json:"exam_session"`
	}
	if err := json.Unmarshal(replay.ResponseBody, &body); err != nil || body.Session.ID != ownSession.ID ||
		body.Session.TenantID != own.TenantID || len(body.Session.Exams) != 1 || body.Session.Exams[0].ID != ownSession.Exams[0].ID ||
		body.Session.Name != ownSession.Name || body.Session.GradeID != ownSession.GradeID ||
		body.Session.Exams[0].SessionID != body.Session.ID || body.Session.Exams[0].SessionName != body.Session.Name ||
		body.Session.Exams[0].SessionGradeID != body.Session.GradeID ||
		!slices.Equal(body.Session.Exams[0].ClassIDs, ownSession.Exams[0].ClassIDs) {
		t.Fatalf("replay lost the committed exam session, subject, or class: %+v err=%v", body, err)
	}
	run(own, ownSession.ID, true, "", "", 0)
	if _, got := readReceipt(own); got != completed {
		t.Fatal("repair retry changed the completed receipt")
	}

	// 命令诊断自带租户条件。另用同一低权连接只按回执 ID 查询，确认数据库策略本身也过滤行。
	for _, scope := range []string{own.TenantID, other.TenantID, auth.PlatformTenantID, ""} {
		var first, second bool
		err := runtime.QueryRowContext(db.WithTenant(t.Context(), scope), `SELECT
 EXISTS(SELECT FROM idempotency_record WHERE id=$1),EXISTS(SELECT FROM idempotency_record WHERE id=$2)`, ownID, otherID).Scan(&first, &second)
		if err != nil || first != (scope == own.TenantID) || second != (scope == other.TenantID) {
			t.Fatalf("receipt visibility for scope %q: first=%t second=%t err=%v", scope, first, second, err)
		}
	}

	// 新旧键同时存在时，已完成的正式回执和仍在处理的旧回执都应保留。
	duplicate := own
	duplicate.Route = exam.LegacyExamSessionCommandRoute
	duplicate.RequestHash = strings.Repeat("b", 64)
	if _, reserved, err := idempotency.NewPostgresStore(runtime).Begin(db.WithTenant(t.Context(), own.TenantID), duplicate); err != nil || !reserved {
		t.Fatalf("reserve duplicate legacy receipt: reserved=%t err=%v", reserved, err)
	}
	duplicateID, duplicateBefore := readReceipt(duplicate)
	run(own, ownSession.ID, true, "ambiguous", "", 0)
	if _, got := readReceipt(duplicate); got != duplicateBefore {
		t.Fatal("repair modified one of the ambiguous receipts")
	}
	if _, got := readReceipt(own); got != completed {
		t.Fatal("repair modified the completed receipt of an ambiguous command")
	}
	run(other, otherSession.ID, true, "processing", "", 1)
	run(other, otherSession.ID, true, "", "", 0)
	_, otherBefore = readReceipt(other)

	// 旧响应过期后，同键可为新正文预留。中断发生在业务入口拒绝改正文之前。
	execRepairTestSQL(t, admin, `DELETE FROM idempotency_record WHERE id=$1`, duplicateID)
	execRepairTestSQL(t, admin, `UPDATE idempotency_record SET expires_at=now()-interval '1 hour' WHERE id=$1`, ownID)
	changed := own
	changed.RequestHash = strings.Repeat("c", 64)
	var changedInput exam.CreateSessionInput
	if err := json.Unmarshal(own.RequestBody, &changedInput); err != nil {
		t.Fatal(err)
	}
	changedInput.Name = "Different synthetic session"
	changed.RequestBody, err = json.Marshal(changedInput)
	if err != nil {
		t.Fatal(err)
	}
	if _, reserved, err := idempotency.NewPostgresStore(runtime).Begin(ctx, changed); err != nil || !reserved {
		t.Fatalf("reserve changed request after expiration: reserved=%t err=%v", reserved, err)
	}
	changedID, changedBefore := readReceipt(changed)
	if changedID == ownID {
		t.Fatal("expired reservation was not replaced")
	}
	run(changed, ownSession.ID, true, "processing", "request_body_mismatch", 0)
	if _, got := readReceipt(changed); got != changedBefore {
		t.Fatal("repair completed a reservation for a different command body")
	}
	for _, legacy := range []struct {
		body   []byte
		reason string
	}{
		{nil, "missing_request_body"},
		{[]byte(`{`), "invalid_request_body"},
	} {
		execRepairTestSQL(t, admin, `UPDATE idempotency_record SET request_body=$2 WHERE id=$1`, changedID, legacy.body)
		_, before := readReceipt(changed)
		run(changed, ownSession.ID, true, "processing", legacy.reason, 0)
		if _, got := readReceipt(changed); got != before {
			t.Fatalf("repair modified an unverifiable receipt: %s", legacy.reason)
		}
	}

	// 诊断后只改正文，保持同一行 ID 和 HTTP 指纹，验证事务更新也检查正文。
	execRepairTestSQL(t, admin, `UPDATE idempotency_record SET request_body=$2 WHERE id=$1`, changedID, own.RequestBody)
	findings, err := inspectExamCommandFindings(ctx, runtime, own.TenantID, "", "")
	if err != nil || len(findings) != 1 || findings[0].Action != "complete_replay_from_business_fact" {
		t.Fatalf("matching receipt was not eligible for repair: count=%d err=%v", len(findings), err)
	}
	execRepairTestSQL(t, admin, `UPDATE idempotency_record SET request_body=$2 WHERE id=$1`, changedID, changed.RequestBody)
	_, before := readReceipt(changed)
	if after, err := applyRepairTransaction(ctx, runtime, own.TenantID, "", nil, findings); err == nil ||
		err.Error() != "exam command replay receipt changed concurrently" || after.mutations != 0 {
		t.Fatalf("repair accepted a body changed after inspection: mutations=%d err=%v", after.mutations, err)
	}
	if _, got := readReceipt(changed); got != before {
		t.Fatal("failed repair changed the replacement receipt")
	}
}

func seedExamCommandRepair(t *testing.T, admin, runtime *sql.DB, route string) (idempotency.BeginInput, exam.ExamSession) {
	t.Helper()
	tenant, actor, _, _ := seedRepairImportTenant(t, admin)
	ctx := db.WithTenant(t.Context(), tenant)
	var school string
	if err := runtime.QueryRowContext(ctx, `SELECT school_id::text FROM app_user WHERE tenant_id=$1 AND id=$2`, tenant, actor).Scan(&school); err != nil {
		t.Fatal(err)
	}
	execRepairTestSQL(t, admin, `INSERT INTO role(tenant_id,code,name,scope_type)
VALUES($1,'school_admin','Synthetic school administrator','school') ON CONFLICT (tenant_id,code) DO NOTHING`, tenant)
	execRepairTestSQL(t, admin, `INSERT INTO permission(tenant_id,code,name,resource,action)
VALUES($1,'exam:manage','Synthetic exam management','exam','manage') ON CONFLICT (tenant_id,code) DO NOTHING`, tenant)
	execRepairTestSQL(t, admin, `INSERT INTO role_permission(tenant_id,role_id,permission_id)
SELECT r.tenant_id,r.id,p.id FROM role r JOIN permission p ON p.tenant_id=r.tenant_id
WHERE r.tenant_id=$1 AND r.code='school_admin' AND p.code='exam:manage' ON CONFLICT DO NOTHING`, tenant)
	execRepairTestSQL(t, admin, `INSERT INTO user_role(tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2,id,'{"scope":"school"}' FROM role WHERE tenant_id=$1 AND code='school_admin'`, tenant, actor)
	organization := org.NewPostgresStore(runtime)
	grade, err := organization.CreateGrade(ctx, tenant, org.Grade{SchoolID: school, Name: "Synthetic grade", EducationStage: "junior", LevelNo: 7})
	if err != nil {
		t.Fatal(err)
	}
	class, err := organization.CreateClass(ctx, tenant, org.Class{SchoolID: school, GradeID: grade.ID, Name: "Synthetic class", Code: "repair"})
	if err != nil {
		t.Fatal(err)
	}
	const key = "synthetic-exam-repair"
	input := exam.CreateSessionInput{
		CommandID: key, SchoolID: school, GradeID: grade.ID, Name: "Synthetic exam session", ExamType: "quiz",
		GradingMode: "human_review_required", PublishPolicy: "manual_after_confirmation", ClassIDs: []string{class.ID},
		Subjects: []exam.SessionSubjectInput{{Subject: "mathematics", TotalScore: 10, DurationMinutes: 30}},
	}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	reservation := idempotency.BeginInput{
		TenantID: tenant, ActorID: actor, Method: http.MethodPost, Route: route,
		Key: key, RequestHash: strings.Repeat("a", 64), RequestBody: body, ExpiresAt: time.Now().Add(time.Hour), AllowTakeover: true,
	}
	if record, reserved, err := idempotency.NewPostgresStore(runtime).Begin(ctx, reservation); err != nil || !reserved || record.State != "processing" {
		t.Fatalf("reserve transport receipt: state=%s reserved=%t err=%v", record.State, reserved, err)
	}
	session, err := exam.NewPostgresStore(runtime).CreateExamSession(ctx, auth.AccessScope{TenantID: tenant, TenantWide: true}, actor, input)
	if err != nil || session.ID == "" || len(session.Exams) != 1 {
		t.Fatalf("commit exam command: id=%s subjects=%d err=%v", session.ID, len(session.Exams), err)
	}
	return reservation, session
}
