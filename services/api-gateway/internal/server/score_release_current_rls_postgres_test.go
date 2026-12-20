package server

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
	"edugrade-enterprise/services/api-gateway/internal/studentportal"
	"github.com/google/uuid"
)

func TestScoreReleaseCurrentTenantRLSWithPostgresTestDatabase(t *testing.T) {
	admin, _, _, f, students, objects := repairFixture(t)
	runtime := panelRoleRLSPostgresDB(t, admin, strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL")))
	router := e2ePostgresRouterWithObjects(runtime, objects)
	ctx := t.Context()
	tenantCtx := db.WithTenant(ctx, f.TenantID)
	const listPath = "/api/v1/student/exams"
	list := func(path, token string) []studentportal.PublishedExam {
		t.Helper()
		response := e2eExpectStatus(t, router, http.MethodGet, path, token, "", http.StatusOK)
		var body struct {
			Exams []studentportal.PublishedExam `json:"exams"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Exams
	}
	login := func(studentID string) string {
		t.Helper()
		var school, number string
		if err := admin.QueryRowContext(ctx, `SELECT sc.code,st.student_no
FROM student st JOIN school sc ON sc.tenant_id=st.tenant_id AND sc.id=st.school_id
WHERE st.tenant_id=$1 AND st.id=$2`, f.TenantID, studentID).Scan(&school, &number); err != nil {
			t.Fatal(err)
		}
		return e2eLoginProvisionedStudent(t, router, school, number, "SyntheticStudent123!")
	}
	student := login(students[0].student)
	peer := login(students[1].student)
	if exams := list(listPath, student); len(exams) != 0 {
		t.Fatalf("an unpublished exam appeared in discovery: %+v", exams)
	}

	// 用正式低权限连接发布。首版插入指针，第二版进入相同发布路径的行锁和冲突更新分支。
	releases := scorerelease.NewService(scorerelease.NewPostgresStore(runtime, nil))
	publish := func() scorerelease.Release {
		t.Helper()
		draft, err := releases.Create(tenantCtx, f.TenantID, f.ExamID, f.AdminID, scorerelease.CreateInput{
			Reason: "Synthetic scoped publication", IdempotencyKey: uuid.NewString(),
			VisibilityPolicy: scorerelease.VisibilityPolicy{ShowQuestionScores: true},
		})
		if err != nil {
			t.Fatalf("create scoped draft: %v", err)
		}
		release, err := releases.Publish(tenantCtx, f.TenantID, draft.ID, f.AdminID)
		if err != nil {
			t.Fatalf("publish through scoped runtime connection: %v", err)
		}
		return release
	}
	first := publish()
	assertOwnExam := func(path string, version int) {
		t.Helper()
		exams := list(path, student)
		if len(exams) != 1 || exams[0].ExamID != f.ExamID || exams[0].ReleaseVersion != version {
			t.Fatalf("student discovery should return only the current own exam at version %d: %+v", version, exams)
		}
	}
	assertOwnExam(listPath, 1)

	// 同一租户的另一名学生有单独的历史发布。该行对租户 SQL 可见，只有学生路由负责按本人过滤。
	peerExam, peerSubmission, peerRelease := uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
SELECT $3::uuid,tenant_id,school_id,'Synthetic peer-only exam',subject,exam_type,10,'grading',grading_mode,publish_policy,created_by
FROM exam WHERE tenant_id=$1 AND id=$2`, f.TenantID, f.ExamID, peerExam)
	bookmarkExec(t, admin, `INSERT INTO submission(id,tenant_id,exam_id,student_id,source_type,status,collected_by)
VALUES($1,$2,$3,$4,'manual_import','created',$5)`, peerSubmission, f.TenantID, peerExam, students[1].student, f.AdminID)
	bookmarkExec(t, admin, `INSERT INTO score_release(id,tenant_id,exam_id,version,source,reason,idempotency_key,created_by)
VALUES($1,$2,$3,1,'initial','Synthetic peer-only release','peer-only-fixture',$4)`, peerRelease, f.TenantID, peerExam, f.AdminID)
	bookmarkExec(t, admin, `INSERT INTO score_release_item(tenant_id,release_id,student_id,submission_id,total_score,max_score,status,snapshot_hash)
VALUES($1,$2,$3,$4,9,10,'published',repeat('a',64))`, f.TenantID, peerRelease, students[1].student, peerSubmission)
	bookmarkExec(t, admin, `UPDATE score_release SET status='published',published_by=$3,published_at=now() WHERE tenant_id=$1 AND id=$2`,
		f.TenantID, peerRelease, f.AdminID)
	bookmarkExec(t, admin, `INSERT INTO score_release_current(tenant_id,exam_id,release_id) VALUES($1,$2,$3)`, f.TenantID, peerExam, peerRelease)
	var peerRows int
	if err := runtime.QueryRowContext(tenantCtx, `SELECT count(*) FROM student_published_exam WHERE exam_id=$1`, peerExam).Scan(&peerRows); err != nil || peerRows != 1 {
		t.Fatalf("peer fixture must be visible to scoped SQL: count=%d err=%v", peerRows, err)
	}
	peerExams := list(listPath, peer)
	if len(peerExams) != 2 || !slices.ContainsFunc(peerExams, func(exam studentportal.PublishedExam) bool {
		return exam.ExamID == peerExam && exam.TotalScore == 9
	}) {
		t.Fatalf("peer is missing their own published score: %+v", peerExams)
	}
	assertOwnExam(listPath+"?student_id="+students[1].student, 1)

	second := publish()
	if second.SupersedesReleaseID != first.ID {
		t.Fatalf("second publication did not lock and replace the first pointer: %+v", second)
	}
	assertOwnExam(listPath, 2)
	var current string
	if err := runtime.QueryRowContext(tenantCtx, `SELECT release_id::text FROM score_release_current WHERE exam_id=$1`, f.ExamID).Scan(&current); err != nil || current != second.ID {
		t.Fatalf("current pointer=%q want=%q err=%v", current, second.ID, err)
	}
	var visible int
	if err := runtime.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM student_published_exam)
+ (SELECT count(*) FROM score_release_current)`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("reused unscoped connection sees %d publication rows: %v", visible, err)
	}
}
