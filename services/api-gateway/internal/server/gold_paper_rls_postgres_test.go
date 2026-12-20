package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/goldpaper"
)

func TestGoldPaperTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin, _, _, exam, answers, objects := repairFixture(t)
	e2eActivatePostgresDemoUsers(t, admin, []string{"school_admin"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	e2eBindPostgresSchoolAdmin(t, admin, "school_admin", exam.SchoolID)
	ctx := t.Context()
	questionID := exam.QuestionIDs["single_choice"]
	// 夹具只准备真实配准、裁图和来源评分；两张金卷表的写入都走低权限网关。
	image := e2eMaterializeSeedReferenceImage(t, ctx, reviewRepairRecoveryFixture{DB: admin, Acceptance: exam, Objects: objects},
		answers[0], questionID, goldpaper.PoolCalibration)
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouterWithObjects(runtime, objects)
	manager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	approver := e2eLoginWithTenant(t, router, "demo", "school_admin", "ChangeMe123!")
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")

	questionPath := "/api/v1/exams/" + exam.ExamID + "/questions/" + questionID
	body := story056JSON(t, goldpaper.NominateInput{SubmissionID: answers[0].submission,
		ReferenceScore: 0, Explanation: "Synthetic frozen reference", SourceGradeIDs: []string{answers[0].grade}})
	e2eExpectStatus(t, router, http.MethodPost, questionPath+"/gold-papers", grader, body, http.StatusForbidden)
	nominated := e2ePostJSON(t, router, http.MethodPost, questionPath+"/gold-papers", manager, body, http.StatusCreated)["gold_paper"].(map[string]any)
	id := e2eString(t, nominated, "id")
	firstVersion := nominated["versions"].([]any)
	if nominated["status"] != string(goldpaper.StatusPendingApproval) || len(firstVersion) != 1 {
		t.Fatalf("gold nomination did not create one pending version: %+v", nominated)
	}
	versionID := e2eString(t, firstVersion[0].(map[string]any), "id")
	path := "/api/v1/gold-papers/" + id
	// 资源归属只在已认证租户内查询，跨租户请求返回 404，避免确认金卷是否存在。
	e2eExpectStatus(t, router, http.MethodGet, path, platform, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPost, path+"/versions/1/approve", platform, "{}", http.StatusNotFound)
	approved := e2ePostJSON(t, router, http.MethodPost, path+"/versions/1/approve", approver, "{}", http.StatusOK)["gold_paper"].(map[string]any)
	if approved["status"] != string(goldpaper.StatusActive) || approved["active_version"] != float64(1) {
		t.Fatalf("approval did not activate the frozen version: %+v", approved)
	}
	imagePath := goldpaper.VersionImageURL(id, 1)
	e2eAssertSeedReferenceImageResponse(t, router, imagePath, manager, http.StatusOK, image)
	e2eAssertSeedReferenceImageResponse(t, router, imagePath, grader, http.StatusForbidden, nil)
	e2eAssertSeedReferenceImageResponse(t, router, imagePath, platform, http.StatusNotFound, nil)

	newVersion := story056JSON(t, goldpaper.CreateVersionInput{ReferenceScore: 0, Explanation: "Synthetic second reference",
		SourceGradeIDs: []string{answers[0].grade}})
	appended := e2ePostJSON(t, router, http.MethodPost, path+"/versions", manager, newVersion, http.StatusCreated)["gold_paper"].(map[string]any)
	if len(appended["versions"].([]any)) != 2 || appended["active_version"] != float64(1) {
		t.Fatalf("second nomination displaced the active version: %+v", appended)
	}
	list := e2eGetJSON(t, router, "/api/v1/gold-papers?exam_id="+exam.ExamID, manager, http.StatusOK)["gold_papers"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != id {
		t.Fatalf("same-tenant gold list missed the nominated item: %+v", list)
	}
	coverage := e2eGetJSON(t, router, questionPath+"/gold-coverage", manager, http.StatusOK)["coverage"].(map[string]any)
	if coverage["active_approved_count"] != float64(1) {
		t.Fatalf("coverage did not use the approved version: %+v", coverage)
	}
	retired := e2ePostJSON(t, router, http.MethodPost, path+"/retire", manager, `{"reason":"synthetic retirement"}`, http.StatusOK)["gold_paper"].(map[string]any)
	if retired["status"] != string(goldpaper.StatusRetired) || len(retired["versions"].([]any)) != 2 {
		t.Fatalf("retirement lost frozen history: %+v", retired)
	}

	// 按主键直接读取两表，确认连接复用后平台和无作用域连接均看不到该租户的数据。
	for _, visibility := range []struct {
		tenant string
		count  int
	}{{exam.TenantID, 2}, {auth.PlatformTenantID, 0}, {"", 0}} {
		var count int
		err := runtime.QueryRowContext(db.WithTenant(ctx, visibility.tenant), `
SELECT (SELECT count(*) FROM grading_gold_paper WHERE id=$1)
     + (SELECT count(*) FROM grading_gold_paper_version WHERE id=$2)`, id, versionID).Scan(&count)
		if err != nil || count != visibility.count {
			t.Fatalf("unexpected gold visibility for scope %q: count=%d err=%v", visibility.tenant, count, err)
		}
	}
	var audited int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM audit_log a
JOIN audit_log_scope s ON s.tenant_id=a.tenant_id AND s.audit_id=a.id
WHERE a.tenant_id=$1 AND a.target_id=$2 AND s.exam_id=$3 AND s.school_id=$4
  AND a.action IN ('gold_paper.nominated','gold_paper.approved','gold_paper.version_nominated','gold_paper.retired')`,
		exam.TenantID, id, exam.ExamID, exam.SchoolID).Scan(&audited); err != nil || audited != 4 {
		t.Fatalf("gold write audit did not retain the exam and school: count=%d err=%v", audited, err)
	}
}
