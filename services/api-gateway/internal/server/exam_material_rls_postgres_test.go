package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/questionbank"
)

func TestExamMaterialTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	// 正式路由在低权单连接上上传试卷、锁定答题卡并确认准备，触发生成两类快照。
	fixture := e2eCreateStory056AcceptanceFixture(t, admin, router, token, "exam-material-rls")
	ctx := db.WithTenant(t.Context(), fixture.TenantID)
	var readinessID, snapshotID string
	const readSource = `SELECT r.id::text,q.id::text FROM exam_readiness_snapshot r
JOIN exam_question_snapshot q ON q.tenant_id=r.tenant_id AND q.exam_id=r.exam_id
WHERE r.exam_id=$1 AND r.status='passed' AND q.question_id=$2`
	questionID := fixture.QuestionIDs["true_false"]
	if err := runtime.QueryRowContext(ctx, readSource, fixture.ExamID, questionID).Scan(&readinessID, &snapshotID); err != nil {
		t.Fatalf("scoped readiness confirmation lost frozen material: %v", err)
	}
	scope := auth.AccessScope{TenantID: fixture.TenantID, ActorID: fixture.AdminID, TenantWide: true}
	bank, err := questionbank.NewPostgresStore(runtime).CreateBank(commandreceipt.WithID(ctx, "exam-material-rls-bank"), scope,
		questionbank.CreateBankInput{SchoolID: fixture.SchoolID, Name: "Synthetic exam material library"})
	if err != nil {
		t.Fatal(err)
	}
	assertScopedExamMaterialPreview(t, router, token, questionID, bank.ID, readinessID, snapshotID)
	assertScopedExamMaterialPrintPackage(t, router, token, fixture)

	// 交替租户和无租户上下文复用同一物理连接；查询故意只用考试 ID。
	const counts = `SELECT (SELECT count(*) FROM exam_paper WHERE exam_id=$1),
 (SELECT count(*) FROM answer_sheet_template WHERE exam_id=$1),
 (SELECT count(*) FROM exam_question_snapshot WHERE exam_id=$1),
 (SELECT count(*) FROM exam_readiness_snapshot WHERE exam_id=$1)`
	for _, tenant := range []string{fixture.TenantID, auth.PlatformTenantID, "", fixture.TenantID, ""} {
		var got, want [4]int
		if tenant == fixture.TenantID {
			want = [4]int{1, 1, 3, 1}
		}
		err := runtime.QueryRowContext(db.WithTenant(t.Context(), tenant), counts, fixture.ExamID).Scan(&got[0], &got[1], &got[2], &got[3])
		if err != nil || got != want {
			t.Fatalf("scope %q material counts=%v, want %v: %v", tenant, got, want, err)
		}
	}
}

func assertScopedExamMaterialPreview(t *testing.T, router http.Handler, token, questionID, bankID, readinessID, snapshotID string) {
	t.Helper()
	input := questionbank.ImportPreviewInput{Selections: []questionbank.ImportPreviewSelection{{
		QuestionID: questionID, TargetBankID: bankID, SourceSnapshotID: readinessID, Mapping: questionbank.ImportMapping{ItemCode: "RLS-1"},
	}}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/question-bank/imports/preview", strings.NewReader(story056JSON(t, input)))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	var batch questionbank.ImportPreviewBatch
	if err := json.Unmarshal(response.Body.Bytes(), &batch); err != nil || response.Code != http.StatusOK || len(batch.Items) != 1 {
		t.Fatalf("scoped import preview failed: status=%d body=%s err=%v", response.Code, response.Body, err)
	}
	preview := batch.Items[0].Preview
	if preview == nil || !preview.Available || preview.Source.ReadinessSnapshotID != readinessID || preview.Source.AssessmentSnapshotID != snapshotID {
		t.Fatalf("scoped import preview selected the wrong source: %+v", preview)
	}
}

func assertScopedExamMaterialPrintPackage(t *testing.T, router http.Handler, token string, fixture story056AcceptanceFixture) {
	t.Helper()
	template := "/api/v1/answer-sheet-templates/" + fixture.TemplateID
	layout := e2eStory060ConfirmedPrintLayout(t, router, token, fixture.TemplateID)
	issued := e2ePostJSON(t, router, http.MethodPost, template+"/student-barcodes", token,
		story056JSON(t, map[string]any{"student_ids": fixture.StudentIDs, "idempotency_key": "exam-material-rls-print", "qr_layout": layout}),
		http.StatusOK)["barcodes"].(map[string]any)
	batchID := e2eString(t, issued, "print_batch_id")
	for _, path := range []string{template + "/print-source", "/api/v1/answer-sheet-print-batches/" + batchID + "/package.pdf"} {
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusOK || !bytes.HasPrefix(response.Body.Bytes(), []byte("%PDF-")) {
			t.Fatalf("scoped PDF route %s returned status=%d content-type=%q", path, response.Code, response.Header().Get("Content-Type"))
		}
	}
}
