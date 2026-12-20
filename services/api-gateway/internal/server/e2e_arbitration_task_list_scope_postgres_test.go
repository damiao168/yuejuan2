package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/review"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestArbitrationTaskListUsesCurrentScopeInPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"arbitrator", "grader", "school_admin", "teacher", "tenant_admin"})
	e2eActivatePostgresUsers(t, db, "platform", []string{"platform_admin"})
	managed := seedBookmarkPostgresFixture(t, db)
	foreignSchool := seedBookmarkPostgresFixture(t, db)
	manager := e2eLookupUserID(t, db, "demo", "school_admin")
	arbitrator := e2eLookupUserID(t, db, "demo", "arbitrator")
	bookmarkExec(t, db, `
UPDATE app_user SET school_id=(SELECT school_id FROM exam WHERE tenant_id=$3 AND id=$4)
WHERE id IN ($1::uuid,$2::uuid) AND tenant_id=$3
`, manager, arbitrator, managed.tenant, managed.exam)

	// 管理员经学校绑定查询本校；兼任仲裁员并在外校受派也不能扩大管理列表。
	bookmarkExec(t, db, `
INSERT INTO user_role (tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2,id,jsonb_build_object('scope', CASE code WHEN 'school_admin' THEN 'school' ELSE 'exam_task' END)
FROM role WHERE tenant_id=$1 AND code IN ('school_admin','arbitrator')
ON CONFLICT (tenant_id,user_id,role_id) DO UPDATE SET data_scope=EXCLUDED.data_scope,deleted_at=NULL
`, managed.tenant, manager)
	managedSession, _ := seedArbitrationReviewerConflictSession(t, db, managed)
	foreignSession, _ := seedArbitrationReviewerConflictSession(t, db, foreignSchool)
	own := seedArbitrationListTask(t, db, managedSession, arbitrator, 1)
	pending := seedArbitrationListTask(t, db, managedSession, "", 2)
	outside := seedArbitrationListTask(t, db, foreignSession, manager, 3)

	trace := &reviewTaskScopeQueryTrace{}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var cfg *pgx.ConnConfig
	err = conn.Raw(func(raw any) error {
		cfg = raw.(*stdlib.Conn).Conn().Config().Copy()
		return nil
	})
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Tracer = trace
	traced := stdlib.OpenDB(*cfg)
	defer traced.Close()
	router := e2ePostgresRouter(traced)
	managerToken := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	arbitratorToken := e2eLoginWithTenant(t, router, "demo", "arbitrator", "ChangeMe123!")
	otherTenantToken := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")
	const list = "/api/v1/arbitration-tasks"
	assertList := func(token, query string, wantIDs []string, wantMore bool, wantBindings, wantAssignments int64) string {
		t.Helper()
		assigned, school := trace.assignmentProjections.Load(), trace.schoolProjections.Load()
		binding := trace.schoolBindings.Load()
		response := e2eExpectStatus(t, router, http.MethodGet, list+query, token, "", http.StatusOK)
		var body struct {
			Tasks      []review.ArbitrationTask `json:"arbitration_tasks"`
			HasMore    bool                     `json:"has_more"`
			NextCursor string                   `json:"next_cursor"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(body.Tasks))
		for _, task := range body.Tasks {
			ids = append(ids, task.ID)
		}
		if !slices.Equal(ids, wantIDs) || body.HasMore != wantMore || (body.NextCursor != "") != wantMore {
			t.Fatalf("query=%s want ids=%v more=%t, got %s", query, wantIDs, wantMore, response.Body.String())
		}
		if gotAssigned, gotSchool, gotBinding := trace.assignmentProjections.Load()-assigned, trace.schoolProjections.Load()-school, trace.schoolBindings.Load()-binding; gotAssigned != wantAssignments || gotSchool != 0 || gotBinding != wantBindings {
			t.Fatalf("query=%s assignment projections=%d school projections=%d school bindings=%d", query, gotAssigned, gotSchool, gotBinding)
		}
		return body.NextCursor
	}

	cursor := assertList(managerToken, "?limit=1", []string{pending}, true, 1, 0)
	assertList(managerToken, "?limit=1&cursor="+url.QueryEscape(cursor), []string{own}, false, 1, 0)
	assertList(managerToken, "?exam_id="+foreignSchool.exam, nil, false, 1, 0)
	assertList(arbitratorToken, "?assigned_to="+manager, []string{own}, false, 0, 0)
	assertList(otherTenantToken, "?exam_id="+managed.exam, nil, false, 0, 0)

	assigned, school := trace.assignmentProjections.Load(), trace.schoolProjections.Load()
	e2eGetJSON(t, router, list+"/"+own, arbitratorToken, http.StatusOK)
	e2eExpectStatus(t, router, http.MethodGet, list+"/"+outside, managerToken, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodPost, list+"/"+outside+"/assign", managerToken, "{}", http.StatusForbidden)
	if gotAssigned, gotSchool := trace.assignmentProjections.Load()-assigned, trace.schoolProjections.Load()-school; gotAssigned != 1 || gotSchool != 2 {
		t.Fatalf("details and writes must keep full scope: assignment projections=%d school projections=%d", gotAssigned, gotSchool)
	}

	bookmarkExec(t, db, `UPDATE arbitration_task SET assigned_to=$2 WHERE id=$1`, own, manager)
	assertList(arbitratorToken, "?limit=1", nil, false, 0, 0)
	bookmarkExec(t, db, `UPDATE arbitration_task SET assigned_to=$2 WHERE id=$1`, outside, arbitrator)
	assertList(arbitratorToken, "?limit=1", []string{outside}, false, 0, 0)
	assertList(managerToken, "?exam_id="+foreignSchool.exam, nil, false, 1, 0)

	// 旧账号没有 exam_task 声明时，原 class 模式仍依赖活动分派派生考试范围。
	bookmarkExec(t, db, `
UPDATE user_role SET data_scope='{"scope":"none"}'
FROM role WHERE user_role.role_id=role.id AND role.code='arbitrator' AND user_role.user_id=$1
`, arbitrator)
	assertList(arbitratorToken, "?limit=1", []string{outside}, false, 0, 1)
	bookmarkExec(t, db, `UPDATE arbitration_task SET assigned_to=$2 WHERE id=$1`, outside, manager)
	e2eExpectStatus(t, router, http.MethodGet, list, arbitratorToken, "", http.StatusForbidden)
}

func seedArbitrationListTask(t *testing.T, db *sql.DB, sessionID, assignee string, minute int) string {
	t.Helper()
	id := uuid.NewString()
	bookmarkExec(t, db, `
INSERT INTO arbitration_task (
  id,tenant_id,double_mark_session_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  first_reviewer_id,second_reviewer_id,first_score,second_score,score_difference,status,assigned_to,context,created_by,created_at
)
SELECT $1::uuid,tenant_id,id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,
  first_reviewer_id,second_reviewer_id,5,2,3,CASE WHEN $3='' THEN 'pending' ELSE 'assigned' END,
  NULLIF($3,'')::uuid,'{"question":{},"rubric":{}}',created_by,'2026-01-01T00:00:00Z'::timestamptz + $4::int * interval '1 minute'
FROM double_mark_session WHERE id=$2::uuid
`, id, sessionID, assignee, minute)
	return id
}
