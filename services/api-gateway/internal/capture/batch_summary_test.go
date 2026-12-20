package capture

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

type batchSummaryOnlyStore struct{ Store }

func (batchSummaryOnlyStore) GetBatch(_ context.Context, tenantID, batchID string) (Batch, error) {
	if tenantID != "authorized-tenant" || batchID != "selected-batch" {
		return Batch{}, ErrNotFound
	}
	return Batch{ID: batchID, TenantID: tenantID, ExamID: "selected-exam", Status: "draft"}, nil
}

func TestCaptureBatchSummaryReadsOnlyAuthorizedBatch(t *testing.T) {
	// 嵌入的完整仓储未配置。若摘要误读文件、采集页或处理明细，测试会失败。
	handler := &Handler{store: batchSummaryOnlyStore{}}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/capture-batches/selected-batch?view=summary", nil)
	request.SetPathValue("id", "selected-batch")
	request = request.WithContext(auth.WithUser(request.Context(), auth.User{ID: "operator", TenantID: "authorized-tenant"}))
	response := httptest.NewRecorder()
	handler.GetBatch(response, request)
	var payload map[string]json.RawMessage
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil || len(payload) != 1 {
		t.Fatalf("unexpected summary response: status=%d body=%s", response.Code, response.Body.String())
	}
	var batch Batch
	if err := json.Unmarshal(payload["batch"], &batch); err != nil || batch.ExamID != "selected-exam" || batch.ID != "selected-batch" {
		t.Fatalf("summary must retain selected exam and batch identity: %+v %v", batch, err)
	}
}
