package exam

import (
	"errors"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

// 脚本驱动也经过真实的入参校验，模拟命中的记录须使用 PostgreSQL 会输出的 UUID 写法。
const (
	examTestID           = "a0000000-0000-4000-8000-000000000001"
	examTestSchool       = "b0000000-0000-4000-8000-000000000002"
	examTestGrade        = "c0000000-0000-4000-8000-000000000003"
	examTestClass        = "d0000000-0000-4000-8000-000000000004"
	examTestSubjectClass = "e0000000-0000-4000-8000-000000000005"
)

func TestPostgresExamWritesCheckParentTenant(t *testing.T) {
	raw, err := os.ReadFile("store_postgres.go")
	if err != nil {
		t.Fatalf("read postgres store: %v", err)
	}
	sqlText := compactSQL(string(raw))
	for _, want := range []string{
		"FROM school WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL",
		"FROM school_class WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("Postgres exam writes must check parent tenant with %q", want)
		}
	}
}

func compactSQL(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func TestPostgresExamScopeBindsOnlyCanonicalUUIDs(t *testing.T) {
	scope := auth.AccessScope{
		TenantID:  "tenant",
		SchoolIDs: []string{"", examTestSchool, strings.ToUpper(examTestSchool)},
		ExamIDs:   []string{"bad", examTestID, strings.ReplaceAll(examTestID, "-", "")},
		ClassIDs:  []string{" " + examTestClass, examTestClass},
	}
	// 学校、考试与班级的三个 OR 分支不能互换。非法筛选值只能让等值条件落空，不能省略条件。
	store, script := openExamBatch29Store(t, []examBatch29Step{
		{
			kind: "query", fragment: "AND e.school_id = $7::uuid",
			args: examBatch49Arguments("tenant", false, []string{examTestSchool}, []string{examTestID}, []string{examTestClass}, "draft", nil),
		},
		{
			kind: "query", fragment: "e.id = $6::uuid",
			args: examBatch49Arguments("tenant", false, []string{}, []string{}, []string{}, nil),
		},
		{
			kind: "query", fragment: "e.exam_session_id=$6::uuid",
			args: examBatch49Arguments("tenant", false, []string{examTestSchool}, []string{}, []string{}, examTestID),
		},
	})
	if _, err := store.ListExams(t.Context(), scope, ListFilter{Status: "draft", SchoolID: "bad"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetExam(t.Context(), auth.AccessScope{TenantID: "tenant"}, strings.ToUpper(examTestID)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("noncanonical exam: %v", err)
	}
	// 即使旧会话里的导航 ID 都是合法 UUID，学校管理员仍只能按实际管理学校查询。
	admin := schoolAdminReadScope(t, "tenant", "actor", examTestSchool, examTestID)
	admin.SchoolIDs = append(admin.SchoolIDs, "f0000000-0000-4000-8000-000000000006")
	admin.ClassIDs = []string{examTestClass}
	if _, err := store.ListSessionExams(t.Context(), admin, examTestID); err != nil {
		t.Fatal(err)
	}
	assertExamBatch29Script(t, script, "")
}

func TestPostgresExamUpdateRejectsNoncanonicalTargetsBeforeSubjectLocks(t *testing.T) {
	name := "Rename"
	scope := auth.AccessScope{TenantID: "tenant", TenantWide: true}
	for _, kind := range []string{"session", "standalone"} {
		for _, id := range []string{"", "bad", strings.ToUpper(examTestID), strings.ReplaceAll(examTestID, "-", "")} {
			store, script := openExamBatch29Store(t, nil)
			_, err := store.UpdateManagementExam(t.Context(), scope, kind, id, ManagementUpdateInput{Name: &name, ExpectedRevision: 1})
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("update %s %q: %v", kind, id, err)
			}
			assertExamBatch29Script(t, script, "rollback")
		}
	}
}

func TestPostgresExamSessionInvalidParentsDoNotCreateSession(t *testing.T) {
	for _, id := range []string{"", "bad", strings.ToUpper(examTestGrade), strings.ReplaceAll(examTestGrade, "-", "")} {
		input := examBatch49SessionInput("")
		input.GradeID = id
		store, script := openExamBatch29Store(t, []examBatch29Step{{
			kind: "query", fragment: "INSERT INTO exam_session", columns: 17, args: map[int]any{1: examTestSchool, 2: nil},
		}})
		_, err := store.CreateExamSession(t.Context(), auth.AccessScope{TenantID: "tenant", TenantWide: true}, "actor", input)
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("grade %q: %v", id, err)
		}
		assertExamBatch29Script(t, script, "rollback")
	}
}
