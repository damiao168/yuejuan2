package auth

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type auditActivityTargets struct {
	tenant, school, actor, exam, submission, review, batch string
}

func auditActivityMigration(t *testing.T, name string) string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(source)
}

func applyAuditActivityMigration(t *testing.T, ctx context.Context, db *sql.DB, source string) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, source); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func auditActivityFilterFixture(t *testing.T) (context.Context, *sql.DB, auditActivityTargets) {
	t.Helper()
	ctx, db := authScopePostgresFixture(t)
	for _, table := range []string{"tenant", "school", "capture_batch", "capture_page"} {
		execAuthScopeFixture(t, ctx, db, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)")
	}
	applyAuditActivityMigration(t, ctx, db, auditActivityMigration(t, "000115_school_activity_projection.sql"))
	installHistoricalAuditTrigger(t, ctx, db)
	applyAuditAppendOrderMigration(t, ctx, db)
	// 安装正式范围触发器时只替换隔离 schema 的搜索路径，避免读取 public 业务关系。
	var searchPath string
	if err := db.QueryRowContext(ctx, `SELECT format('SET search_path = %I, public, pg_temp',current_schema())`).Scan(&searchPath); err != nil {
		t.Fatal(err)
	}
	scopeMigration := strings.ReplaceAll(auditActivityMigration(t, "000223_school_audit_scope.sql"), "SET search_path = public, pg_temp", searchPath)
	applyAuditActivityMigration(t, ctx, db, scopeMigration)
	applyAuditActivityMigration(t, ctx, db, auditActivityMigration(t, "000243_audit_activity_filter.sql"))

	// 仅在隔离 schema 包装真实投影器；序列不随回滚撤销，可观察被异常处理器吞掉的调用尝试。
	execAuthScopeFixture(t, ctx, db, `
CREATE SEQUENCE audit_activity_projector_calls;
ALTER FUNCTION project_key_activity(uuid) RENAME TO project_key_activity_before_probe;
CREATE FUNCTION project_key_activity(p_audit_id uuid) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  PERFORM nextval('audit_activity_projector_calls');
  PERFORM project_key_activity_before_probe(p_audit_id);
END $$;`)
	target := auditActivityTargets{tenant: uuid.NewString(), school: uuid.NewString(), actor: uuid.NewString(), exam: uuid.NewString(), submission: uuid.NewString(), review: uuid.NewString(), batch: uuid.NewString()}
	execAuthScopeFixture(t, ctx, db, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1::uuid,$1::uuid,'Activity test',$1::uuid::text,'active')`, target.tenant)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO school(id,tenant_id,name,code,status) VALUES($1::uuid,$2::uuid,'Synthetic school',$1::uuid::text,'active')`, target.school, target.tenant)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status) VALUES($1,$2,$3,'activity-actor','Synthetic actor','unused','active')`, target.actor, target.tenant, target.school)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by) VALUES($1,$2,$3,'Synthetic exam','math','quiz',10,'grading','ai_assisted','manual_after_confirmation',$4)`, target.exam, target.tenant, target.school, target.actor)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO submission(id,tenant_id,exam_id,source_type,status,collected_by) VALUES($1,$2,$3,'manual_import','created',$4)`, target.submission, target.tenant, target.exam, target.actor)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO review_task(id,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,source,status,created_by) VALUES($1,$2,$3,$4,'1',$5,$6,'synthetic','manual_sample','pending',$7)`, target.review, target.tenant, target.exam, uuid.NewString(), uuid.NewString(), target.submission, target.actor)
	execAuthScopeFixture(t, ctx, db, `INSERT INTO capture_batch(id,tenant_id,exam_id,name,source_type,operator_id) VALUES($1,$2,$3,'Synthetic capture','web_upload',$4)`, target.batch, target.tenant, target.exam, target.actor)
	return ctx, db, target
}

func assertAuditActivityCounts(t *testing.T, ctx context.Context, db *sql.DB, calls, activities, scopes int) {
	t.Helper()
	var gotCalls, gotActivities, gotScopes int
	if err := db.QueryRowContext(ctx, `SELECT
  (SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM audit_activity_projector_calls),
  (SELECT count(*) FROM activity_event), (SELECT count(*) FROM audit_log_scope)`).Scan(&gotCalls, &gotActivities, &gotScopes); err != nil {
		t.Fatal(err)
	}
	if gotCalls != calls || gotActivities != activities || gotScopes != scopes {
		t.Fatalf("projector calls=%d activity=%d scope=%d, want %d/%d/%d", gotCalls, gotActivities, gotScopes, calls, activities, scopes)
	}
}

func TestPostgresAuditActivityFilterPreservesSupportedProjectionsAndSkipsOtherActions(t *testing.T) {
	ctx, db, target := auditActivityFilterFixture(t)
	store := NewPostgresStore(db)
	for _, item := range []struct {
		action, kind, id, title, severity, page string
	}{
		{"exam.created", "exam", target.exam, "已创建考试", "info", "overview"},
		{"exam.readiness_confirmed", "exam", target.exam, "考试已准备就绪", "success", "overview"},
		{"exam.collection_started", "exam", target.exam, "已开始答卷采集", "info", "overview"},
		{"submission.pages_processing_started", "submission", target.submission, "答卷处理已开始", "info", "capture"},
		{"capture.student_match_confirmed", "submission", target.submission, "答卷学生身份已确认", "info", "capture"},
		{"capture.student_marked_unknown", "submission", target.submission, "答卷学生身份待处理", "warning", "capture"},
		{"capture.submissions_merged", "capture_batch", target.batch, "答卷已合并", "info", "capture"},
		{"capture.submission_split", "capture_batch", target.batch, "答卷已拆分", "info", "capture"},
		{"review.tasks_batch_assigned", "review_task", target.review, "阅卷任务已分配", "info", "grading"},
		{"review.task_returned", "review_task", target.review, "阅卷任务已退回", "warning", "grading"},
		{"score.confirmed", "exam", target.exam, "成绩已确认", "success", "scores"},
		{"score.finalized", "exam", target.exam, "成绩已定稿", "success", "scores"},
		{"score.published", "exam", target.exam, "成绩已发布", "success", "scores"},
	} {
		t.Run(item.action, func(t *testing.T) {
			if err := store.Audit(ctx, AuditEvent{TenantID: target.tenant, ActorID: target.actor, Action: item.action, TargetType: item.kind, TargetID: item.id}); err != nil {
				t.Fatal(err)
			}
			var matching int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM activity_event e JOIN audit_log a ON a.id=e.source_audit_id
WHERE e.tenant_id=$1 AND e.school_id=$2 AND e.exam_id=$3 AND e.actor_id=$4
  AND e.event_type=$5 AND e.target_type=$6 AND e.target_id=$7 AND e.title=$8 AND e.severity=$9
  AND e.action_path=$10 AND e.summary<>'' AND e.dedupe_key=$5||':'||$3::uuid::text AND e.happened_at=a.created_at`,
				target.tenant, target.school, target.exam, target.actor, item.action, item.kind, item.id, item.title, item.severity, "/exams/"+target.exam+"/"+item.page).Scan(&matching); err != nil || matching != 1 {
				t.Fatalf("supported activity changed: matching=%d error=%v", matching, err)
			}
		})
	}
	assertAuditActivityCounts(t, ctx, db, 13, 13, 13)
	for _, item := range []struct{ action, kind, id string }{
		{"worker.task_claimed", "agent_worker_task", uuid.NewString()},
		{"auth.login_succeeded", "user", target.actor},
		{"strong.review_task.update", "review_task", target.review},
		{"synthetic.not_allowed", "exam", target.exam},
	} {
		if err := store.Audit(ctx, AuditEvent{TenantID: target.tenant, ActorID: target.actor, Action: item.action, TargetType: item.kind, TargetID: item.id}); err != nil {
			t.Fatal(err)
		}
	}
	assertAuditActivityCounts(t, ctx, db, 13, 13, 16)
	assertAuditAppendOrderLinear(t, ctx, db, target.tenant, 17)
	// 直接调用仍受原函数白名单约束；触发器过滤不能成为唯一校验。
	execAuthScopeFixture(t, ctx, db, `SELECT project_key_activity(id) FROM audit_log WHERE action='synthetic.not_allowed'`)
	assertAuditActivityCounts(t, ctx, db, 14, 13, 16)
}

func TestPostgresAuditActivityFilterRollsBackAndKeepsProjectionFailuresBestEffort(t *testing.T) {
	ctx, db, target := auditActivityFilterFixture(t)
	appendSQL := `INSERT INTO audit_log(tenant_id,actor_id,action,target_type,target_id) VALUES($1,$2,'exam.created','exam',$3)`
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, appendSQL, target.tenant, target.actor, target.exam); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	assertAuditActivityCounts(t, ctx, db, 1, 0, 0)
	assertAuditAppendOrderLinear(t, ctx, db, target.tenant, 0)

	// 让真实投影器在写活动时失败；原有异常隔离必须保留同事务的业务修改、审计摘要及学校归属。
	execAuthScopeFixture(t, ctx, db, `CREATE FUNCTION reject_synthetic_activity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic activity failure'; END $$;
CREATE TRIGGER reject_synthetic_activity BEFORE INSERT ON activity_event FOR EACH ROW EXECUTE FUNCTION reject_synthetic_activity();`)
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE exam SET name='Committed despite activity failure' WHERE id=$1`, target.exam); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, appendSQL, target.tenant, target.actor, target.exam); err != nil {
		t.Fatalf("activity failure rejected audit: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := db.QueryRowContext(ctx, `SELECT name FROM exam WHERE id=$1`, target.exam).Scan(&name); err != nil || name != "Committed despite activity failure" {
		t.Fatalf("business transaction was not retained: name=%q error=%v", name, err)
	}
	assertAuditActivityCounts(t, ctx, db, 2, 0, 1)
	assertAuditAppendOrderLinear(t, ctx, db, target.tenant, 1)
	execAuthScopeFixture(t, ctx, db, `DROP TRIGGER reject_synthetic_activity ON activity_event`)
	if err := NewPostgresStore(db).Audit(ctx, AuditEvent{TenantID: target.tenant, ActorID: target.actor, Action: "score.confirmed", TargetType: "exam", TargetID: target.exam}); err != nil {
		t.Fatal(err)
	}
	assertAuditActivityCounts(t, ctx, db, 3, 1, 2)
	assertAuditAppendOrderLinear(t, ctx, db, target.tenant, 2)
}
