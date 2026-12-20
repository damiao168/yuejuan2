package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const (
	workerOCRVisionRoute = "POST /api/v1/internal/worker/tasks/{taskId}/ocr-vision"
	maxOCRVisionBody     = 17 << 20
	maxOCRVisionImage    = 12 << 20
	maxOCRVisionResult   = 1 << 20
)

type workerOCRVision struct {
	baseURL string
	token   string
	client  *http.Client
	store   modelgovernance.ManagedAPIConfigStore
}

type workerOCRVisionInput struct {
	Operation     string `json:"operation"`
	Image         string `json:"image_base64"`
	ModelRevision string `json:"expected_model_revision,omitempty"`
}

func newWorkerOCRVision(cfg config.AIServiceConfig, store modelgovernance.Store) *workerOCRVision {
	managed, _ := store.(modelgovernance.ManagedAPIConfigStore)
	return &workerOCRVision{
		baseURL: strings.TrimRight(strings.TrimSpace(cfg.DocumentServiceURL()), "/"),
		token:   cfg.Token,
		store:   managed,
		client:  httpx.NewInternalServiceClient(110 * time.Second),
	}
}

func (h *workerOCRVision) serve(w http.ResponseWriter, r *http.Request) {
	task, ok := workerruntime.TaskCapabilityFromContext(r.Context())
	if !ok || task.TenantID == "" || task.SourceID == "" {
		httpx.Error(w, r, http.StatusForbidden, "worker_scope_forbidden", "a current OCR task capability is required")
		return
	}
	var input workerOCRVisionInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOCRVisionBody))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		input.Image == "" || len(input.Image) > base64.StdEncoding.EncodedLen(maxOCRVisionImage) || len(input.ModelRevision) > 256 {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_ocr_vision_input", "invalid OCR vision request")
		return
	}
	resolver := ocrVisionResolver(task, input.Operation)
	if resolver == nil {
		httpx.Error(w, r, http.StatusForbidden, "worker_scope_forbidden", "this task cannot run the requested OCR operation")
		return
	}
	if h == nil || h.store == nil || h.baseURL == "" || len(h.token) < 32 {
		httpx.Error(w, r, http.StatusServiceUnavailable, "ocr_vision_unavailable", "OCR vision is unavailable")
		return
	}
	connection, err := resolver(r.Context(), h.store, task.TenantID)
	if err != nil || connection == nil || connection.APIKey == "" {
		httpx.Error(w, r, http.StatusServiceUnavailable, "ocr_vision_model_required", "configure an authorized vision model for this school")
		return
	}
	model := connection.Config
	// 任务多次识别时比对配置版本，避免学校切换模型后把不同版本的结果写进同一份证据。
	revisionBytes := sha256.Sum256([]byte(model.ID + "\n" + model.UpdatedAt.UTC().Format(time.RFC3339Nano)))
	revision := hex.EncodeToString(revisionBytes[:])
	if input.ModelRevision != "" && input.ModelRevision != revision {
		httpx.Error(w, r, http.StatusConflict, "ocr_vision_model_changed", "OCR vision model changed during the task")
		return
	}
	version := model.ModelVersion
	if version == "" {
		version = model.ModelName
	}
	result := h.recognize(r.Context(), task.ID, input, &paper.DocumentModelConfig{
		ProviderKey: model.ProviderKey, AdapterType: model.AdapterType, BaseURL: model.BaseURL,
		APIKey: connection.APIKey, ModelName: model.ModelName, ModelVersion: version,
	})
	if result == nil {
		httpx.Error(w, r, http.StatusBadGateway, "ocr_vision_failed", "OCR vision could not recognize the image")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"model_version": version, "model_revision": revision, "result": result})
}

type resolveOCRVisionModel func(context.Context, modelgovernance.ManagedAPIConfigStore, string) (*modelgovernance.ManagedAPIConnection, error)

func ocrVisionResolver(task workerruntime.Task, operation string) resolveOCRVisionModel {
	// 试卷与学生答卷使用各自的学校模型分配。其他 Worker 队列不能借此调用外部 API。
	switch {
	case task.SourceType == "ocr_task" && task.TaskType == "ocr" && task.QueueName == "ocr" && operation == "text":
		return modelgovernance.ResolveAnswerSheetManagedAPI
	case task.SourceType == "answer_segment" && task.TaskType == "evidence_verify" && task.QueueName == "math-understanding" && (operation == "formula" || operation == "formula_layout" || operation == "text"):
		return modelgovernance.ResolveAnswerSheetManagedAPI
	case task.SourceType == "paper_import_job" && task.TaskType == "ocr" && task.QueueName == "ocr" && operation == "text":
		return modelgovernance.ResolveDocumentManagedAPI
	case task.SourceType == "paper_import_job" && task.TaskType == "paper_formula" && task.QueueName == "paper-formula" && (operation == "formula" || operation == "formula_layout"):
		return modelgovernance.ResolveDocumentManagedAPI
	default:
		return nil
	}
}

func (h *workerOCRVision) recognize(ctx context.Context, taskID string, input workerOCRVisionInput, model *paper.DocumentModelConfig) map[string]json.RawMessage {
	// 只向受信任的内部服务传递供应商凭据。Worker 和日志都只接收结果或稳定的错误码。
	body, err := json.Marshal(struct {
		RequestID    string                     `json:"request_id"`
		Operation    string                     `json:"operation"`
		Image        string                     `json:"image_base64"`
		ManagedModel *paper.DocumentModelConfig `json:"managed_model"`
	}{taskID, input.Operation, input.Image, model})
	if err != nil {
		return nil
	}
	req, err := httpx.NewInternalRequest(ctx, http.MethodPost, h.baseURL+"/internal/ocr-vision", bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxOCRVisionResult+1))
	if err != nil || len(data) > maxOCRVisionResult {
		return nil
	}
	var out struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	if json.Unmarshal(data, &out) != nil {
		return nil
	}
	return out.Result
}
