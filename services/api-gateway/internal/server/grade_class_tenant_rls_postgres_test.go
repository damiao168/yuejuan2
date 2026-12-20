package server

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/org"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
	"github.com/google/uuid"
)

func TestSubjectiveGradeClassTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	var gradeRLS, classRLS bool
	if err := runtime.QueryRowContext(t.Context(), `SELECT row_security_active('public.grade'::regclass),
 row_security_active('public.school_class'::regclass)`).Scan(&gradeRLS, &classRLS); err != nil || !gradeRLS || !classRLS {
		t.Fatalf("runtime role must enforce grade and class RLS: grade=%t class=%t err=%v", gradeRLS, classRLS, err)
	}
	junior := seedSubjectiveGradeClass(t, runtime, "junior", 7)
	senior := seedSubjectiveGradeClass(t, runtime, "senior", 10)
	store := subjective.NewPostgresStore(runtime)

	// 单连接交替使用初中、高中和无权作用域，核对单条和批量都返回各自的冻结学段。
	assertDenied := func(scope string, target subjectiveGradeClassFixture) {
		t.Helper()
		ctx := db.WithTenant(t.Context(), scope)
		if _, err := store.LoadContext(ctx, target.tenant, target.segments[0]); !errors.Is(err, subjective.ErrNotFound) {
			t.Fatalf("scope %q read another tenant's single answer: %v", scope, err)
		}
		if _, err := store.LoadContexts(ctx, target.tenant, target.segments); !errors.Is(err, subjective.ErrNotFound) {
			t.Fatalf("scope %q read another tenant's answer batch: %v", scope, err)
		}
	}
	for _, own := range []subjectiveGradeClassFixture{junior, senior} {
		ctx := db.WithTenant(t.Context(), own.tenant)
		segment := own.segments[0]
		if got, err := store.LoadContext(ctx, own.tenant, segment); err != nil || got.GradeLevel != own.stage || got.SegmentID != segment {
			t.Fatalf("single answer %s: segment=%s stage=%q want=%q err=%v", segment, got.SegmentID, got.GradeLevel, own.stage, err)
		}
		want := []string{own.segments[1], own.segments[0]}
		rows, err := store.LoadContexts(ctx, own.tenant, want)
		if err != nil || len(rows) != len(want) {
			t.Fatalf("batch for %s: count=%d want=%d err=%v", own.stage, len(rows), len(want), err)
		}
		for i, row := range rows {
			if row.SegmentID != want[i] || row.GradeLevel != own.stage {
				t.Fatalf("batch row %d: got %s/%s want %s/%s", i, row.SegmentID, row.GradeLevel, want[i], own.stage)
			}
		}
	}
	assertDenied(junior.tenant, senior)
	assertDenied(senior.tenant, junior)
	assertDenied(auth.PlatformTenantID, senior)
	assertDenied("", junior)
}

type subjectiveGradeClassFixture struct {
	tenant, stage string
	segments      []string
}

func seedSubjectiveGradeClass(t *testing.T, runtime *sql.DB, stage string, level int) subjectiveGradeClassFixture {
	t.Helper()
	organizations := org.NewPostgresStore(runtime)
	const username = "subjective_fixture"
	tenant, err := organizations.CreateTenant(db.WithTenant(t.Context(), auth.PlatformTenantID), org.TenantProvision{
		Code: "subjective-grade-class-" + stage, Name: "Synthetic " + stage + " school",
		AdminUsername: username, AdminDisplayName: "Synthetic administrator", PasswordHash: "unused",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := db.WithTenant(t.Context(), tenant.ID)
	var actor, school string
	if err := runtime.QueryRowContext(ctx, `SELECT id::text,school_id::text FROM app_user WHERE tenant_id=$1 AND username=$2`,
		tenant.ID, username).Scan(&actor, &school); err != nil {
		t.Fatal(err)
	}
	grade, err := organizations.CreateGrade(ctx, tenant.ID, org.Grade{SchoolID: school, Name: "Synthetic grade", EducationStage: stage, LevelNo: level})
	if err != nil {
		t.Fatal(err)
	}
	class, err := organizations.CreateClass(ctx, tenant.ID, org.Class{SchoolID: school, GradeID: grade.ID, Name: "Synthetic class", Code: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := runtime.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exam, question, rubric, asset := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'Synthetic exam','physics','quiz',5,'draft','ai_assisted','manual_after_confirmation',$4)`, exam, tenant.ID, school, actor)
	exec(`INSERT INTO exam_class(tenant_id,exam_id,class_id) VALUES($1,$2,$3)`, tenant.ID, exam, class.ID)
	exec(`INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES($1,$2,$3,'Q1','short_answer',5,1,'active')`, question, tenant.ID, exam)
	exec(`INSERT INTO rubric_version(id,tenant_id,question_id,version,status,content_hash,created_by)
VALUES($1,$2,$3,'rubric-v1','approved',repeat('a',64),$4)`, rubric, tenant.ID, question, actor)
	exec(`INSERT INTO question_rubric(tenant_id,question_id,rubric_version_id,status,max_score,created_by)
VALUES($1,$2,$3,'approved',5,$4)`, tenant.ID, question, rubric, actor)
	// 默认配置从已选班级解析学段，再由生产函数冻结题目。单条和批量评分都读取该快照。
	exec(`SELECT assessment_apply_default_question_config($1,$2,$3)`, tenant.ID, exam, question)
	exec(`SELECT assessment_freeze_question_snapshot($1,$2,$3)`, tenant.ID, exam, question)
	exec(`INSERT INTO file_asset(id,tenant_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES($1::uuid,$2,$3,'exam',$3,'synthetic.png','image/png',1,repeat('a',64),'test',($1::uuid)::text,'tenant',$4)`, asset, tenant.ID, exam, actor)
	fixture := subjectiveGradeClassFixture{tenant: tenant.ID, stage: stage}
	for range 2 {
		submission, page, segment := uuid.NewString(), uuid.NewString(), uuid.NewString()
		exec(`INSERT INTO submission(id,tenant_id,exam_id,source_type,status,collected_by)
VALUES($1,$2,$3,'manual_import','created',$4)`, submission, tenant.ID, exam, actor)
		exec(`INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status)
VALUES($1,$2,$3,$4,1,'accepted')`, page, tenant.ID, submission, asset)
		exec(`INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,$5,'Q1','{}','manual','accepted')`, segment, tenant.ID, submission, page, question)
		exec(`INSERT INTO answer_segment_answer(tenant_id,answer_segment_id,answer_text,source,recorded_by)
VALUES($1,$2,'Synthetic answer','manual_entry',$3)`, tenant.ID, segment, actor)
		fixture.segments = append(fixture.segments, segment)
	}
	return fixture
}
