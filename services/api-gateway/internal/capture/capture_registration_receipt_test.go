package capture

import (
	"errors"
	"net/http"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestCaptureRegistrationHTTPRollsBackInvalidReceiptAndKeepsOriginalEvidence(t *testing.T) {
	store, assets, runtime := NewMemoryStore(), files.NewMemoryStore(), workerruntime.NewMemoryStore()
	source := createCaptureWorkflowAsset(t, assets, "exam", "source")
	registered := createCaptureWorkflowAsset(t, assets, "exam", "registered")
	crop := createCaptureWorkflowAsset(t, assets, "exam", "crop")
	task := remediationMemoryRuntimeTask(t, runtime, "page_registration_run", "run")
	store.registrations["run"] = RegistrationRun{ID: "run", RuntimeTaskID: task.ID, SourceFileAssetID: source.ID, ProcessingStatus: "processing"}
	handler := NewHandler(store, assets, nil, runtime, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/internal/page-registration-runs/{runId}/result", handler.CompleteRegistration)
	const path = "/api/v1/internal/page-registration-runs/run/result"
	input := RegistrationResultInput{
		TaskID: task.ID, LeaseToken: task.LeaseToken, ResultVersion: "v1", DurationMS: 35,
		RegisteredFileAssetID: registered.ID, RegisteredSHA256: registered.HashSHA256, Confidence: .99,
		GuardReport: map[string]any{"alignment": "verified"},
		Segments:    []SegmentCropInput{{QuestionID: "question", FileAssetID: crop.ID, SHA256: crop.HashSHA256}},
	}

	// 回执在领域更新后校验耗时。回执失败必须恢复运行状态和租约，允许同一 worker 修正并提交。
	invalid := input
	invalid.DurationMS = -1
	if _, applied, err := store.SubmitRegistrationResultCommand(t.Context(), "tenant", "run", invalid, runtime); applied || !errors.Is(err, workerruntime.ErrInvalidInput) {
		t.Fatalf("invalid runtime receipt returned applied=%v, %v", applied, err)
	}
	run, err := store.GetRegistrationRun(t.Context(), "tenant", "run")
	if err != nil || run.ProcessingStatus != "processing" || run.RegisteredFileAssetID != "" {
		t.Fatalf("invalid receipt left a projected registration result: %+v, %v", run, err)
	}
	leased, err := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || leased.Status != workerruntime.StatusLeased || leased.LeaseToken != task.LeaseToken {
		t.Fatalf("invalid receipt consumed the worker lease: %+v, %v", leased, err)
	}

	type registrationResponse struct{ Run RegistrationRun }
	accepted := captureWorkflowJSON[registrationResponse](t, captureWorkflowRequest(t, mux, "POST", path, captureWorkflowBody(t, input), nil, nil), http.StatusOK).Run
	if accepted.ProcessingStatus != "completed" || accepted.RegisteredFileAssetID != registered.ID || accepted.GuardReport["alignment"] != "verified" {
		t.Fatalf("corrected receipt did not project its evidence: %+v", accepted)
	}
	receipt, err := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || receipt.Status != workerruntime.StatusSucceeded || receipt.ResultPayloadHash == "" || receipt.DurationMS != input.DurationMS {
		t.Fatalf("corrected result has no accepted receipt: %+v, %v", receipt, err)
	}

	// 网络重发可带另一个耗时，但同一张产物的校验报告被改写时，必须拒绝重放。
	replay := input
	replay.DurationMS = 50
	replayed := captureWorkflowJSON[registrationResponse](t, captureWorkflowRequest(t, mux, "POST", path, captureWorkflowBody(t, replay), nil, nil), http.StatusOK).Run
	if replayed.ID != accepted.ID || replayed.RegisteredFileAssetID != accepted.RegisteredFileAssetID || replayed.GuardReport["alignment"] != "verified" {
		t.Fatalf("retry did not return the existing result: %+v", replayed)
	}
	replay.GuardReport = map[string]any{"alignment": "different"}
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "POST", path, captureWorkflowBody(t, replay), nil, nil), http.StatusConflict, "capture_worker_result_conflict")
	run, err = store.GetRegistrationRun(t.Context(), "tenant", "run")
	if err != nil || run.GuardReport["alignment"] != "verified" {
		t.Fatalf("conflicting replay changed accepted evidence: %+v, %v", run, err)
	}
	saved, err := runtime.Get(t.Context(), "tenant", task.ID)
	if err != nil || saved.Revision != receipt.Revision || saved.DurationMS != receipt.DurationMS || saved.ResultPayloadHash != receipt.ResultPayloadHash {
		t.Fatalf("replays changed the original receipt: %+v, %v", saved, err)
	}
}
