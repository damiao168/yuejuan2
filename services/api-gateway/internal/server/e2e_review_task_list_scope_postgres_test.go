package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/review"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type reviewTaskScopeQueryTrace struct {
	assignmentProjections atomic.Int64
	schoolProjections     atomic.Int64
	schoolBindings        atomic.Int64
}

func (trace *reviewTaskScopeQueryTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	switch {
	case strings.Contains(data.SQL, "WITH assigned_tasks AS"):
		trace.assignmentProjections.Add(1)
	case strings.Contains(data.SQL, "WITH scoped_school AS"):
		trace.schoolProjections.Add(1)
	case strings.Contains(data.SQL, "SELECT u.school_id::text FROM app_user u"):
		trace.schoolBindings.Add(1)
	}
	return ctx
}

func (*reviewTaskScopeQueryTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func TestReviewTaskListUsesCurrentScopeInPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"grader", "school_admin"})
	managed := seedBookmarkPostgresFixture(t, db)
	foreign := seedBookmarkPostgresFixture(t, db)
	manager := e2eLookupUserID(t, db, "demo", "school_admin")
	// 仅在账户上绑定本校，确保列表的 SQL 范围确实使用持久化关系。本人外校分派的优先级更高。
	bookmarkExec(t, db, `
UPDATE app_user SET school_id=(SELECT school_id FROM exam WHERE tenant_id=$2 AND id=$3)
WHERE id=$1 AND tenant_id=$2`, manager, managed.tenant, managed.exam)
	bookmarkExec(t, db, `
INSERT INTO user_role (tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2,id,jsonb_build_object('scope', CASE code WHEN 'school_admin' THEN 'school' ELSE 'exam_task' END)
FROM role WHERE tenant_id=$1 AND code IN ('school_admin','grader')
ON CONFLICT (tenant_id,user_id,role_id) DO UPDATE SET data_scope=EXCLUDED.data_scope,deleted_at=NULL
`, managed.tenant, manager)
	bookmarkExec(t, db, `UPDATE review_task SET assigned_to=$2,priority=20 WHERE id=$1`, foreign.task, manager)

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
	graderToken := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	managerToken := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	const list = "/api/v1/review-tasks"
	assertList := func(token, query, taskID string, wantBindings, wantAssignmentProjections int64) {
		t.Helper()
		assignmentQueries, schoolQueries := trace.assignmentProjections.Load(), trace.schoolProjections.Load()
		bindingQueries := trace.schoolBindings.Load()
		response := e2eExpectStatus(t, router, http.MethodGet, list+query, token, "", http.StatusOK)
		var body struct {
			Tasks     []review.ReviewTask  `json:"tasks"`
			Aggregate review.TaskAggregate `json:"aggregate"`
			HasMore   bool                 `json:"has_more"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if taskID == "" {
			if len(body.Tasks) != 0 || body.Aggregate.TotalCount != 0 || body.HasMore {
				t.Fatalf("task escaped collection scope: %s", response.Body.String())
			}
		} else if len(body.Tasks) != 1 || body.Tasks[0].ID != taskID || body.Aggregate.TotalCount != 1 || body.HasMore {
			t.Fatalf("want only %s in page and aggregate, got %s", taskID, response.Body.String())
		}
		gotAssignments := trace.assignmentProjections.Load() - assignmentQueries
		gotSchools := trace.schoolProjections.Load() - schoolQueries
		gotBindings := trace.schoolBindings.Load() - bindingQueries
		if gotAssignments != wantAssignmentProjections || gotSchools != 0 || gotBindings != wantBindings {
			t.Fatalf("query=%s assignment queries=%d school projections=%d school bindings=%d", query, gotAssignments, gotSchools, gotBindings)
		}
		t.Logf("collection query=%s assignment projections=%d school projections=%d school binding reads=%d", query, gotAssignments, gotSchools, gotBindings)
	}

	assertList(managerToken, "?limit=1", managed.task, 1, 0)
	assertList(managerToken, "?exam_id="+foreign.exam, "", 1, 0)
	assertList(graderToken, "?assigned_to="+manager, managed.task, 0, 0)
	assignmentQueries, schoolQueries := trace.assignmentProjections.Load(), trace.schoolProjections.Load()
	e2eGetJSON(t, router, list+"/"+managed.task, graderToken, http.StatusOK)
	e2eExpectStatus(t, router, http.MethodGet, list+"/"+foreign.task, managerToken, "", http.StatusForbidden)
	if gotAssignments, gotSchools := trace.assignmentProjections.Load()-assignmentQueries, trace.schoolProjections.Load()-schoolQueries; gotAssignments != 1 || gotSchools != 1 {
		t.Fatalf("direct requests must keep full scope: assignment projections=%d school projections=%d", gotAssignments, gotSchools)
	}

	// 两次读取之间重派，同一会话必须失去旧任务并取得新任务。管理学校仍只能读取本校。
	bookmarkExec(t, db, `UPDATE review_task SET assigned_to=$2 WHERE id=$1`, managed.task, managed.other)
	bookmarkExec(t, db, `UPDATE review_task SET assigned_to=$2 WHERE id=$1`, foreign.task, managed.grader)
	assertList(graderToken, "?limit=1", foreign.task, 0, 0)
	assertList(managerToken, "?limit=1", managed.task, 1, 0)
	e2eExpectStatus(t, router, http.MethodGet, list+"/"+managed.task, graderToken, "", http.StatusForbidden)
	e2eGetJSON(t, router, list+"/"+foreign.task, graderToken, http.StatusOK)

	// 旧阅卷角色未声明 exam_task 时，列表仍以有效分派派生的考试范围限制读取。
	bookmarkExec(t, db, `
UPDATE user_role SET data_scope='{"scope":"none"}'
FROM role WHERE user_role.role_id=role.id AND role.code='grader' AND user_role.user_id=$1`, managed.grader)
	graderToken = e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	assertList(graderToken, "?limit=1", foreign.task, 0, 1)
}
