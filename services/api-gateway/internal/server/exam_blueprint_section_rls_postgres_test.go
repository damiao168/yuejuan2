package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestExamBlueprintSectionTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	gatewayDB := panelRoleRLSPostgresDB(t, admin, dsn)
	workerDB := maintenanceRLSFixturePool(t, admin, dsn)
	router := e2ePostgresRouter(gatewayDB)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	session := createExamBlueprintSession(t, router, token)
	tenant, actor := e2eString(t, session, "tenant_id"), e2eString(t, session, "created_by")
	examID := e2eString(t, session["exams"].([]any)[0].(map[string]any), "id")
	ctx := db.WithTenant(t.Context(), tenant)
	store := paper.NewPostgresStore(gatewayDB)
	questions, err := store.ListQuestions(ctx, tenant, examID)
	if err != nil || len(questions) != 2 || questions[0].Score != 5 || questions[1].Score != 5 {
		t.Fatalf("exam session did not create its blueprint placeholders: %+v err=%v", questions, err)
	}
	// 同一连接交替读取，验证考试请求归还连接后不会把分区暴露给下一个作用域。
	for _, scope := range []string{"", tenant, auth.PlatformTenantID, tenant, ""} {
		want := 0
		if scope == tenant {
			want = 1
		}
		var count int
		err := gatewayDB.QueryRowContext(db.WithTenant(t.Context(), scope), `
SELECT count(*) FROM exam_blueprint_section WHERE exam_id=$1 AND title='Short answers'
  AND question_count=2 AND score_per_question=5 AND deleted_at IS NULL`, examID).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("wrong section visibility for scope %q: rows=%d want=%d err=%v", scope, count, want, err)
		}
	}

	// 模拟旧数据仍标为预设的改分，预览须读取实际分区才能保留这次人工修改。
	bookmarkExec(t, admin, `UPDATE question SET score=4 WHERE tenant_id=$1 AND id=$2 AND score_source='preset'`, tenant, questions[0].ID)
	recovered := parseExamBlueprintFixture(t, admin, workerDB, tenant, actor, examID)
	assertExamBlueprintMismatches(t, recovered)

	importPath := "/api/v1/paper-imports/" + recovered.ID
	review := paper.ReviewPaperImportInput{
		ExpectedGeneration: recovered.Generation, ExpectedUpdatedAt: recovered.UpdatedAt.Format(time.RFC3339Nano),
		Questions: recovered.Questions,
	}
	e2ePostJSON(t, router, http.MethodPut, importPath+"/review", token, story056JSON(t, review), http.StatusOK)
	reviewed, err := store.GetPaperImport(ctx, tenant, recovered.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertExamBlueprintMismatches(t, reviewed)

	preview := e2eGetJSON(t, router, importPath+"/structure-preview", token, http.StatusOK)
	changes := preview["changes"].([]any)
	if len(changes) != 2 || changes[0].(map[string]any)["score"] != float64(4) || changes[1].(map[string]any)["action"] != "remove" {
		t.Fatalf("preview did not distinguish the manually changed score and unused placeholder: %#v", changes)
	}
	adopt := paper.AdoptPaperStructureInput{
		ExpectedGeneration: reviewed.Generation, PreviewHash: e2eString(t, preview, "preview_hash"), CompletePaperConfirmed: true,
	}
	adopted := e2ePostJSON(t, router, http.MethodPost, importPath+"/adopt-structure", token, story056JSON(t, adopt), http.StatusOK)
	if adopted["confirmed"] != true {
		t.Fatalf("structure adoption did not confirm the current import: %#v", adopted)
	}
	var deleted bool
	err = gatewayDB.QueryRowContext(ctx, `
SELECT deleted_at IS NOT NULL FROM exam_blueprint_section WHERE exam_id=$1 AND title='Short answers'`, examID).Scan(&deleted)
	if err != nil || !deleted {
		t.Fatalf("structure adoption did not retire the original section: deleted=%v err=%v", deleted, err)
	}
	applied, err := store.ListQuestions(ctx, tenant, examID)
	if err != nil || len(applied) != 1 || applied[0].ID != questions[0].ID || applied[0].Score != 4 || applied[0].ScoreSource != "human" {
		t.Fatalf("structure adoption lost the edited score or kept the unused placeholder: %+v err=%v", applied, err)
	}
}

func createExamBlueprintSession(t *testing.T, router http.Handler, token string) map[string]any {
	t.Helper()
	post := func(path, body string) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, path, token, body, http.StatusCreated)
	}
	school := e2eString(t, post("/api/v1/schools", `{"name":"Synthetic blueprint school","code":"exam-blueprint-rls"}`)["school"].(map[string]any), "id")
	grade := e2eString(t, post("/api/v1/grades", story056JSON(t, map[string]any{
		"school_id": school, "name": "Synthetic blueprint grade", "level_no": 8,
	}))["grade"].(map[string]any), "id")
	class := e2eString(t, post("/api/v1/classes", story056JSON(t, map[string]any{
		"school_id": school, "grade_id": grade, "name": "Synthetic blueprint class", "code": "exam-blueprint-rls",
	}))["class"].(map[string]any), "id")
	body := story056JSON(t, exam.CreateSessionInput{
		SchoolID: school, GradeID: grade, Name: "Synthetic blueprint session", ExamType: "quiz",
		GradingMode: "human_review_required", PublishPolicy: "manual_after_confirmation", ClassIDs: []string{class},
		Subjects: []exam.SessionSubjectInput{{Subject: "mathematics", TotalScore: 10, DurationMinutes: 30,
			Sections: []exam.BlueprintSectionInput{{Title: "Short answers", QuestionType: "short_answer", QuestionCount: 2, ScorePerQuestion: 5}},
		}},
	})
	headers := map[string]string{"Idempotency-Key": "create-blueprint-session"}
	first := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exam-sessions", token, body, http.StatusCreated, headers)["exam_session"].(map[string]any)
	replayed := e2ePostJSON(t, router, http.MethodPost, "/api/v1/exam-sessions", token, body, http.StatusCreated, headers)["exam_session"].(map[string]any)
	if replayed["id"] != first["id"] || replayed["exams"].([]any)[0].(map[string]any)["id"] != first["exams"].([]any)[0].(map[string]any)["id"] {
		t.Fatalf("session replay changed the exam holding the sections: %#v", replayed)
	}
	return first
}

func parseExamBlueprintFixture(t *testing.T, admin, workerDB *sql.DB, tenant, actor, examID string) paper.PaperImportJob {
	t.Helper()
	ctx := t.Context()
	file, err := files.NewPostgresStore(admin).Create(ctx, files.CreateAssetInput{
		TenantID: tenant, ExamID: examID, OwnerType: "exam", OwnerID: examID,
		OriginalName: "blueprint.pdf", ContentType: "application/pdf", SizeBytes: 1, HashSHA256: strings.Repeat("a", 64),
		StorageBucket: "paper-import-e2e", StorageKey: "blueprint.pdf", Visibility: "tenant", UploadedBy: actor,
	})
	if err != nil {
		t.Fatal(err)
	}
	recovery := paperParseRecovery{Gate: paperApplyGateScenario{
		Context: ctx, DB: admin, Store: paper.NewPostgresStore(admin), Runtime: workerruntime.NewPostgresStore(admin),
		TenantID: tenant, UserID: actor, ExamID: examID, PaperFileID: file.ID,
	}}
	recovery.Files, recovery.Objects, recovery.Job, recovery.ClaimedOCR = e2eCreatePaperOCRRecovery(t, recovery)
	e2eCompleteOCRAndAssertParseHandoff(t, recovery)

	// 领取可走维护作用域，完成时的分区读取必须使用领取到的任务租户。
	bookmarkExec(t, admin, `CREATE POLICY exam_blueprint_task_tenant_probe ON exam_blueprint_section AS RESTRICTIVE
FOR SELECT TO edugrade_tenant_runtime USING (current_setting('edugrade.tenant_id',true)=tenant_id::text)`)
	score := 5.0
	sourceID := recovery.Job.Sources[0].ID
	result := paper.PaperImportParseResult{
		Documents: []paper.PaperImportDetectedDocument{{SourceID: sourceID, DetectedRole: "question", RoleConfidence: .99}},
		QuestionCandidates: []paper.QuestionCandidate{{
			CandidateID: "blueprint-question", QuestionNoRaw: "1", QuestionType: "short_answer", Stem: "Synthetic imported question",
			Score: &score, Confidence: .99, SourceRefs: []paper.PaperImportSourceRef{{SourceID: sourceID, DocumentIndex: 0, PageNo: 1}},
		}},
		AnswerCandidates: []paper.AnswerCandidate{}, SolutionCandidates: []paper.SolutionCandidate{},
		RubricCandidates: []paper.RubricCandidate{}, Issues: []paper.PaperImportIssue{},
	}
	parser := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result); err != nil {
			t.Errorf("write synthetic parse result: %v", err)
		}
	}))
	defer parser.Close()
	workerStore := paper.NewPostgresStore(workerDB)
	service := paper.NewDocumentImportService(workerStore, files.NewPostgresStore(workerDB), recovery.Objects, parser.URL, strings.Repeat("t", 32), time.Minute).WithModelResolver(recoveryVisionResolver(tenant))
	executor, err := paper.NewParseTaskExecutor(service, workerruntime.NewPostgresStore(workerDB), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if worked, err := executor.RunOnce(db.WithTenantMaintenance(ctx)); err != nil || !worked {
		t.Fatalf("finish paper parse for claimed tenant: worked=%v err=%v", worked, err)
	}
	recovered, err := workerStore.GetPaperImport(db.WithTenant(ctx, tenant), tenant, recovery.Job.ID)
	if err != nil || recovered.Status != "review_required" || len(recovered.Questions) != 1 {
		t.Fatalf("missing parsed import draft: status=%q questions=%d err=%v", recovered.Status, len(recovered.Questions), err)
	}
	return recovered
}

func assertExamBlueprintMismatches(t *testing.T, job paper.PaperImportJob) {
	t.Helper()
	for _, code := range []string{"SECTION_COUNT_MISMATCH", "QUESTION_COUNT_MISMATCH"} {
		if !slices.ContainsFunc(job.StructuredIssues, func(issue paper.PaperImportIssue) bool { return issue.Code == code }) {
			t.Fatalf("blueprint mismatch %s disappeared from import %s: %+v", code, job.ID, job.StructuredIssues)
		}
	}
}
