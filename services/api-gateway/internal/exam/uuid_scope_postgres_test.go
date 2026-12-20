package exam

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
)

func TestPostgresExamUUIDScopeAndFilters(t *testing.T) {
	db := examScopeTestDB(t, "school", "grade", "school_class", "student_enrollment", "student", "exam_candidate_snapshot",
		"exam_template", "exam_template_subject", "exam_readiness_snapshot", "score_release_current", "score_release",
		"submission", "exam_question_snapshot", "review_task", "arbitration_task", "ocr_task", "submission_grade", "final_grade", "answer_segment")
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	tenant, actor, year, cohort := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO school(id,tenant_id,name,code,status) VALUES($1,$2,'Synthetic school','school','active')`, examTestSchool, tenant)
	exec(`INSERT INTO grade(id,tenant_id,school_id,name,status,academic_year_id,grade_cohort_id)
VALUES($1,$2,$3,'Synthetic grade','active',$4,$5)`, examTestGrade, tenant, examTestSchool, year, cohort)
	for _, class := range []string{examTestClass, examTestSubjectClass} {
		exec(`INSERT INTO school_class(id,tenant_id,school_id,grade_id,name,code,status,academic_year_id,grade_cohort_id)
VALUES($1,$2,$3,$4,'Synthetic class',$5,'active',$6,$7)`, class, tenant, examTestSchool, examTestGrade, class, year, cohort)
	}
	template := uuid.NewString()
	exec(`INSERT INTO exam_template(id,tenant_id,school_id,code,name,education_stage) VALUES($1,$2,$3,'own','Synthetic template','junior')`, template, tenant, examTestSchool)

	store := NewPostgresStore(db)
	admin := auth.AccessScope{TenantID: tenant, ActorID: actor, TenantWide: true}
	standalone, err := store.CreateExam(ctx, admin, actor, CreateInput{
		SchoolID: examTestSchool, ClassIDs: []string{examTestClass, examTestSubjectClass}, Name: "Standalone", Subject: "math",
		ExamType: "quiz", GradingMode: "ai_assisted", PublishPolicy: "manual_after_confirmation", TotalScore: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	input := CreateSessionInput{
		SchoolID: examTestSchool, GradeID: examTestGrade, ClassIDs: []string{examTestClass}, Name: "Session", TemplateID: template,
		ExamType: "quiz", GradingMode: "ai_assisted", PublishPolicy: "manual_after_confirmation",
		Subjects: []SessionSubjectInput{
			{Subject: "math", TotalScore: 100, DurationMinutes: 90},
			{Subject: "english", TotalScore: 100, DurationMinutes: 90, CandidateRule: "subject_selected_classes", ClassIDs: []string{examTestSubjectClass}},
		},
	}
	session, err := store.CreateExamSession(ctx, admin, actor, input)
	if err != nil || len(session.Exams) != 2 {
		t.Fatalf("session=%+v err=%v", session, err)
	}
	// 整场与历史单科同一时刻创建，跨页时必须按整场键区分两项。
	exec(`UPDATE exam SET created_at=$1 WHERE tenant_id=$2 AND id=$3`, session.CreatedAt, tenant, standalone.ID)

	t.Run("management cursor", func(t *testing.T) {
		scope := auth.AccessScope{TenantID: tenant, AssignedOnly: true, ExamIDs: []string{standalone.ID, session.Exams[0].ID, session.Exams[1].ID}}
		filter := ManagementListFilter{SchoolID: examTestSchool, GradeID: examTestGrade, ExamType: "quiz", Search: "s", Limit: 1}
		for _, want := range []string{max(standalone.ID, session.ID), min(standalone.ID, session.ID)} {
			page, err := store.ListManagementExams(ctx, scope, filter)
			if err != nil || len(page) != 1 || page[0].ID != want || !page[0].ScopeComplete || page[0].CanManage {
				t.Fatalf("want group %s, got %+v err=%v", want, page, err)
			}
			if want == session.ID && len(page[0].Exams) != 2 {
				t.Fatalf("session split across pages: %+v", page)
			}
			filter.CursorID, filter.CursorAt = page[0].ID, page[0].CreatedAt
		}
		// 旧解码器也接受非 UUID 文本作为位置。这里的 "0" 排在两个完整 ID 之前。
		for _, position := range []string{filter.CursorID, "0"} {
			filter.CursorID = position
			if page, err := store.ListManagementExams(ctx, scope, filter); err != nil || len(page) != 0 {
				t.Fatalf("cursor %q: got %+v err=%v", position, page, err)
			}
		}
	})

	t.Run("mixed grants", func(t *testing.T) {
		// 同一考试中只能聚合可见班级。整场管理还要计入不可见学科，不能因只返回一科就允许整场写入。
		scope := auth.AccessScope{TenantID: tenant, ClassIDs: []string{examTestClass, strings.ToUpper(examTestSubjectClass), "bad"}}
		item, err := store.GetExam(ctx, scope, standalone.ID)
		if err != nil || !slices.Equal(item.ClassIDs, []string{examTestClass}) {
			t.Fatalf("class visibility=%v err=%v", item.ClassIDs, err)
		}
		children, err := store.ListSessionExams(ctx, scope, session.ID)
		if err != nil || len(children) != 1 || children[0].ID != session.Exams[0].ID {
			t.Fatalf("subject visibility=%+v err=%v", children, err)
		}
		scope.SchoolIDs = []string{examTestSchool}
		items, err := store.ListManagementExams(ctx, scope, ManagementListFilter{SchoolID: examTestSchool, GradeID: examTestGrade})
		if err != nil || len(items) != 2 {
			t.Fatalf("management list=%+v err=%v", items, err)
		}
		for _, item := range items {
			if item.CanManage || item.ScopeComplete != (item.ID == standalone.ID) || len(item.Exams) != 1 || item.GradeID != examTestGrade {
				t.Fatalf("partial management scope=%+v", item)
			}
		}
	})

	t.Run("invalid IDs cannot match", func(t *testing.T) {
		alias := strings.ReplaceAll(standalone.ID, "-", "")
		grants := auth.AccessScope{TenantID: tenant, SchoolIDs: []string{strings.ToUpper(examTestSchool)}, ClassIDs: []string{"bad"}, ExamIDs: []string{alias}}
		if items, err := store.ListExams(ctx, grants, ListFilter{}); err != nil || len(items) != 0 {
			t.Fatalf("invalid grants=%+v err=%v", items, err)
		}
		for _, id := range []string{"", "bad", strings.ReplaceAll(session.ID, "-", "")} {
			if items, err := store.ListSessionExams(ctx, admin, id); err != nil || len(items) != 0 {
				t.Fatalf("session %q: got %+v err=%v", id, items, err)
			}
		}
		for _, id := range []string{"", "bad", alias} {
			if _, err := store.GetExam(ctx, admin, id); !errors.Is(err, ErrNotFound) {
				t.Fatalf("get %q: %v", id, err)
			}
			if _, err := store.UpdateExam(ctx, admin, id, UpdateInput{ExpectedRevision: standalone.Revision}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("update %q: %v", id, err)
			}
			if _, err := store.CheckManagementArchive(ctx, admin, "standalone", id); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archive check %q: %v", id, err)
			}
		}
		if items, err := store.ListExams(ctx, admin, ListFilter{SchoolID: strings.ToUpper(examTestSchool)}); err != nil || len(items) != 0 {
			t.Fatalf("noncanonical school matched=%+v err=%v", items, err)
		}
		if items, err := store.ListManagementExams(ctx, admin, ManagementListFilter{GradeID: "bad"}); err != nil || len(items) != 0 {
			t.Fatalf("invalid grade matched=%+v err=%v", items, err)
		}
	})

	t.Run("template and class boundaries", func(t *testing.T) {
		scope := auth.AccessScope{TenantID: tenant, SchoolIDs: []string{"bad", strings.ToUpper(examTestSchool)}}
		if items, err := store.ListExamTemplates(ctx, scope, ExamTemplateFilter{}); err != nil || len(items) != 0 {
			t.Fatalf("out-of-scope templates=%+v err=%v", items, err)
		}
		permitted := scope
		permitted.SchoolIDs = append(scope.SchoolIDs, examTestSchool)
		if items, err := store.ListExamTemplates(ctx, permitted, ExamTemplateFilter{}); err != nil || len(items) != 1 || items[0].ID != template {
			t.Fatalf("granted templates=%+v err=%v", items, err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := requireExamTemplate(ctx, tx, scope, template); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("out-of-scope template selectable: %v", err)
		}
		// 模板 ID 原本就是 UUID 参数，旧请求可以省略连字符。学校授权仍须逐项按旧文本语义过滤。
		if version, err := requireExamTemplate(ctx, tx, permitted, strings.ReplaceAll(template, "-", "")); err != nil || version != 1 {
			t.Fatalf("valid grant lost: version=%d err=%v", version, err)
		}
		for _, grade := range []string{"", examTestGrade} {
			if err := requireManagementClasses(ctx, tx, tenant, examTestSchool, grade, input.ClassIDs); err != nil {
				t.Fatalf("grade %q: %v", grade, err)
			}
		}
		for _, grade := range []string{uuid.NewString(), strings.ToUpper(examTestGrade), "bad"} {
			if err := requireManagementClasses(ctx, tx, tenant, examTestSchool, grade, input.ClassIDs); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("unexpected class match for grade %q: %v", grade, err)
			}
		}
	})

	t.Run("invalid class rolls back whole session", func(t *testing.T) {
		bad := input
		bad.Subjects = slices.Clone(input.Subjects)
		bad.Subjects[1].ClassIDs = []string{strings.ToUpper(examTestSubjectClass)}
		if _, err := store.CreateExamSession(ctx, admin, actor, bad); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("noncanonical class: %v", err)
		}
		var sessions, exams int
		if err := db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM exam_session), (SELECT count(*) FROM exam)`).Scan(&sessions, &exams); err != nil || sessions != 1 || exams != 3 {
			t.Fatalf("sessions=%d exams=%d err=%v", sessions, exams, err)
		}
	})

	t.Run("locked updates", func(t *testing.T) {
		// 先用旧写法不会命中的学校 ID 尝试更新，再用原修订号正常写入，验证失败未推进版本。
		school := strings.ToUpper(examTestSchool)
		if _, err := store.UpdateExam(ctx, admin, standalone.ID, UpdateInput{ExpectedRevision: standalone.Revision, SchoolID: &school}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("noncanonical school on update: %v", err)
		}
		name := "Updated"
		item, err := store.UpdateExam(ctx, admin, standalone.ID, UpdateInput{ExpectedRevision: standalone.Revision, Name: &name})
		if err != nil || item.Name != name || item.Revision != standalone.Revision+1 || len(item.ClassIDs) != 2 {
			t.Fatalf("standalone update=%+v err=%v", item, err)
		}
		if next, err := store.UpdateStatus(ctx, admin, item.ID, "configured", item.Revision); err != nil || next.Status != "configured" || next.Revision != item.Revision+1 {
			t.Fatalf("status update=%+v err=%v", next, err)
		}
		revisions := map[string]int64{}
		for _, child := range session.Exams {
			revisions[child.ID] = child.Revision
		}
		group, err := store.UpdateManagementExam(ctx, admin, "session", session.ID, ManagementUpdateInput{
			Name: &name, ExpectedRevision: session.Revision, ExpectedSubjectRevisions: revisions,
		})
		if err != nil || group.Name != name || group.Revision != session.Revision+1 || len(group.Exams) != len(revisions) {
			t.Fatalf("session update=%+v err=%v", group, err)
		}
		for _, child := range group.Exams {
			if child.Revision != revisions[child.ID]+1 || child.SessionName != name {
				t.Fatalf("session subject=%+v", child)
			}
		}
	})
}
