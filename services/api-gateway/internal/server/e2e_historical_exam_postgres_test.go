package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"github.com/google/uuid"
)

// 历史数据库尚无 000320 的登录代码解析函数。仅用当时存在的账号和租户表定位演示管理员，
// 校验密码、签发和持久化会话仍走登录处理器，升级后再用完整路由核对原令牌。
type historicalAdminCredentials struct {
	*auth.PostgresStore
	owner *sql.DB
}

func (s historicalAdminCredentials) FindUserByLogin(ctx context.Context, code, username string) (auth.UserWithPassword, error) {
	var tenant, actor string
	err := s.owner.QueryRowContext(ctx, `
SELECT t.id::text, u.id::text FROM tenant t JOIN app_user u ON u.tenant_id=t.id
WHERE t.code=$1 AND u.username=$2 AND t.status='active' AND t.deleted_at IS NULL
 AND u.status='active' AND u.deleted_at IS NULL`, code, username).Scan(&tenant, &actor)
	if err != nil {
		return auth.UserWithPassword{}, err
	}
	return s.PostgresStore.FindUserByID(ctx, tenant, actor)
}

// 000229 和 000246 已能用口令签发会话，但受保护的路由要到 000315 才能解析令牌。
// 在旧库直接核对会话并建立考试，升级后再用原令牌检查账号和学校，避免给旧库提前装新函数。
func seedHistoricalMigrationExam(t *testing.T, db *sql.DB) (story056AcceptanceFixture, func()) {
	t.Helper()
	ctx := t.Context()
	router := e2ePostgresRouter(db)
	legacy := auth.NewHandler(historicalAdminCredentials{PostgresStore: auth.NewPostgresStore(db), owner: db}, time.Hour)
	token := e2eLoginWithTenant(t, http.HandlerFunc(legacy.TokenLogin), "demo", "tenant_admin", "ChangeMe123!")
	f := story056AcceptanceFixture{
		SchoolID: uuid.NewString(), ClassID: uuid.NewString(), ExamID: uuid.NewString(),
		PaperFileAssetID: uuid.NewString(), QuestionIDs: map[string]string{},
	}
	var sessionType string
	if err := db.QueryRowContext(ctx, `
SELECT u.tenant_id::text,u.id::text,s.session_type
FROM auth_session s
JOIN app_user u ON u.tenant_id=s.tenant_id AND u.id=s.user_id AND u.security_epoch=s.security_epoch
JOIN tenant t ON t.id=u.tenant_id
WHERE s.token_hash=$1 AND s.revoked_at IS NULL AND s.locked_at IS NULL AND s.expires_at>statement_timestamp()
  AND t.code='demo' AND t.status='active' AND t.deleted_at IS NULL
  AND u.username='tenant_admin' AND u.status='active' AND u.deleted_at IS NULL`, auth.HashToken(token)).Scan(&f.TenantID, &f.AdminID, &sessionType); err != nil {
		t.Fatalf("resolve historical administrator session: %v", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed historical exam: %v", err)
		}
	}

	// 000229 没有 000242 的租户日历字段。沿用历史学年标记，升级后仍应读到这个学年。
	year, cohort, grade := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO school(id,tenant_id,name,code,status)
VALUES($1,$2,'Synthetic migration school','migration-school','active')`, f.SchoolID, f.TenantID)
	exec(`INSERT INTO academic_year(id,tenant_id,school_id,name,start_year,end_year,starts_at,ends_at,is_current)
VALUES($1,$2,$3,'2025-2026',2025,2026,'2025-09-01','2026-08-31',true)`, year, f.TenantID, f.SchoolID)
	exec(`INSERT INTO grade_cohort(id,tenant_id,school_id,education_stage,entry_year,expected_graduation_year,name)
VALUES($1,$2,$3,'senior',2025,2028,'2025 cohort')`, cohort, f.TenantID, f.SchoolID)
	exec(`INSERT INTO grade(id,tenant_id,school_id,name,level_no,academic_year,academic_year_id,grade_cohort_id,education_stage,status)
VALUES($1,$2,$3,'Grade 10',10,'2025-2026',$4,$5,'senior','active')`, grade, f.TenantID, f.SchoolID, year, cohort)
	exec(`INSERT INTO school_class(id,tenant_id,school_id,grade_id,academic_year_id,grade_cohort_id,name,code,status)
VALUES($1,$2,$3,$4,$5,$6,'Class 1','migration-class','active')`, f.ClassID, f.TenantID, f.SchoolID, grade, year, cohort)
	for _, no := range []string{"MIG-001", "MIG-002"} {
		student := uuid.NewString()
		exec(`INSERT INTO student(id,tenant_id,school_id,class_id,student_no,name,status)
VALUES($1,$2,$3,$4,$5,$5,'active')`, student, f.TenantID, f.SchoolID, f.ClassID, no)
		exec(`INSERT INTO student_enrollment(tenant_id,school_id,student_id,academic_year_id,grade_cohort_id,class_id,status,start_date)
VALUES($1,$2,$3,$4,$5,$6,'enrolled','2025-09-01')`, f.TenantID, f.SchoolID, student, year, cohort, f.ClassID)
		f.StudentIDs = append(f.StudentIDs, student)
	}
	exec(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'Synthetic migration exam','physics','unit_test',3,'draft','auto_objective_only','manual_after_confirmation',$4)`,
		f.ExamID, f.TenantID, f.SchoolID, f.AdminID)
	exec(`INSERT INTO exam_class(tenant_id,exam_id,class_id) VALUES($1,$2,$3)`, f.TenantID, f.ExamID, f.ClassID)
	exec(`INSERT INTO file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES($1,$2,$3,$4,'exam',$4,'exam.pdf','application/pdf',128,repeat('a',64),'migration','exam.pdf','private',$5)`,
		f.PaperFileAssetID, f.TenantID, f.SchoolID, f.ExamID, f.AdminID)
	for index, kind := range []string{"single_choice", "true_false", "multiple_choice"} {
		id := uuid.NewString()
		exec(`INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES($1,$2,$3,$4,$5,1,$6,'active')`, id, f.TenantID, f.ExamID, fmt.Sprintf("Q%d", index+1), kind, index+1)
		f.QuestionIDs[kind] = id
	}

	// 名册只允许在草稿或配置阶段重建。进入 ready 时由旧库触发器冻结题目，再开始收卷。
	if err := exam.RebuildCandidateSnapshot(ctx, tx, f.TenantID, f.ExamID); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE exam SET status='ready' WHERE tenant_id=$1 AND id=$2`, f.TenantID, f.ExamID)
	exec(`UPDATE exam SET status='collecting' WHERE tenant_id=$1 AND id=$2`, f.TenantID, f.ExamID)
	var candidates, questions int
	err = tx.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM exam_candidate_snapshot WHERE tenant_id=$1 AND exam_id=$2),
       (SELECT count(*) FROM exam_question_snapshot WHERE tenant_id=$1 AND exam_id=$2)
FROM exam WHERE tenant_id=$1 AND id=$2 AND status='collecting'`, f.TenantID, f.ExamID).Scan(&candidates, &questions)
	if err != nil || candidates != 2 || questions != 3 {
		t.Fatalf("historical collecting exam has %d candidates and %d questions: %v", candidates, questions, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	return f, func() {
		t.Helper()
		user := e2eGetJSON(t, router, "/api/v1/auth/me", token, http.StatusOK)["user"].(map[string]any)
		if user["id"] != f.AdminID || user["tenant_id"] != f.TenantID || user["current_session_type"] != sessionType {
			t.Fatal("upgrade changed the historical session identity")
		}
		schools := e2eGetJSON(t, router, "/api/v1/schools", token, http.StatusOK)["schools"].([]any)
		for _, raw := range schools {
			school := raw.(map[string]any)
			if school["id"] == f.SchoolID && school["tenant_id"] == f.TenantID && school["current_academic_year_start"] == float64(2025) {
				return
			}
		}
		t.Fatal("historical session could not read the original school and academic year after upgrade")
	}
}
