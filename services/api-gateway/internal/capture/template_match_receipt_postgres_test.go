package capture

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestCapturePostgresTemplateMatchReplaysOriginalEvidenceAndProjection(t *testing.T) {
	f := newCaptureRegistrationFixture(t)
	// 真实租约授权会检查任务所属租户仍启用，测试租户只写入独立 schema。
	f.exec(t, `CREATE TABLE tenant (LIKE public.tenant INCLUDING ALL)`)
	f.exec(t, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES ($1,$1,'Synthetic template match','synthetic-template-match','active')`, f.tenant)
	path, task := f.queueTemplateMatch(t)
	result := TemplateMatchResultInput{
		TaskID: task.ID, LeaseToken: task.LeaseToken, ResultVersion: "fixture-v1", DurationMS: 20,
		Decision: "matched", SelectedTemplateID: f.template, SelectedTemplateContentHash: f.templateHash, Score: .95, Margin: .16,
		Candidates: []map[string]any{{
			"template_id": f.template, "template_content_hash": f.templateHash, "template_page_index": 1,
			"geometry_passed": true, "score": .95, "evidence": map[string]any{"inliers": 28},
		}},
	}
	audit := &templateMatchAuditRecorder{}
	handler := NewHandler(NewPostgresStore(f.db), nil, nil, f.runtime, audit)
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/internal/page-template-match-runs/{runId}/result",
		workerruntime.TaskCompletionScope(f.runtime)(workerruntime.RequireTaskSource("page_template_match_run", "runId")(http.HandlerFunc(handler.CompleteTemplateMatch))))
	submit := func(body, leaseToken, workerInstance string) *httptest.ResponseRecorder {
		user := auth.User{TenantID: f.tenant, ID: f.actor, Roles: []string{auth.RolePageProcessingWorker}}
		request := httptest.NewRequestWithContext(auth.WithUser(f.ctx, user), "POST", path+"/result", strings.NewReader(body))
		request.Header.Set(workerruntime.TaskIDHeader, task.ID)
		request.Header.Set(workerruntime.TaskLeaseHeader, leaseToken)
		request.Header.Set(workerruntime.WorkerServiceHeader, task.WorkerService)
		request.Header.Set(workerruntime.WorkerInstanceIDHeader, workerInstance)
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}

	// 同时阻塞两次提交，保证两边均已通过初次租约读取才释放运行行锁。
	lock, err := f.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err = lockTemplateMatchRun(f.ctx, lock, f.tenant, task.SourceID); err != nil {
		t.Fatal(err)
	}
	body := captureWorkflowBody(t, result)
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- submit(body, task.LeaseToken, task.WorkerInstanceID) }()
	}
	wait, stop := context.WithTimeout(f.ctx, 10*time.Second)
	defer stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting int
		if err = f.db.QueryRowContext(wait, `SELECT count(*) FROM pg_stat_activity
WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE '%FROM page_template_match_run%FOR UPDATE'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		select {
		case response := <-responses:
			t.Fatalf("submit returned before releasing run lock: %d %s", response.Code, response.Body.String())
		case <-wait.Done():
			t.Fatal("both submissions did not reach the run lock")
		case <-ticker.C:
		}
	}
	if err = lock.Commit(); err != nil {
		t.Fatal(err)
	}
	first, second := <-responses, <-responses
	accepted := first.Body.String()
	if first.Code != http.StatusOK || second.Code != http.StatusOK || accepted != second.Body.String() {
		t.Fatalf("concurrent results differ: %d %s / %d %s", first.Code, accepted, second.Code, second.Body.String())
	}
	response := captureWorkflowJSON[templateMatchResultResponse](t, first, http.StatusOK)
	if response.Run.Decision != "matched" || len(response.RegistrationRuns) != 1 {
		t.Fatalf("receipt lost its queued registration: %+v", response)
	}

	f.exec(t, `UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE tenant_id=$1 AND id=$2`, f.tenant, task.ID)
	result.DurationMS++
	replayBody := captureWorkflowBody(t, result)
	replayed := submit(replayBody, task.LeaseToken, task.WorkerInstanceID)
	if replayed.Code != http.StatusOK || replayed.Body.String() != accepted {
		t.Fatalf("original expired lease did not replay receipt: %d %s", replayed.Code, replayed.Body.String())
	}
	requireCaptureWorkflowError(t, submit(replayBody, task.LeaseToken, "other-instance"), http.StatusForbidden, "worker_scope_forbidden")
	wrongBody := result
	wrongBody.LeaseToken = "other-lease"
	requireCaptureWorkflowError(t, submit(captureWorkflowBody(t, wrongBody), task.LeaseToken, task.WorkerInstanceID), http.StatusForbidden, "worker_scope_forbidden")
	wrongHash := result
	wrongHash.SelectedTemplateContentHash = "other-template-hash"
	requireCaptureWorkflowError(t, submit(captureWorkflowBody(t, wrongHash), task.LeaseToken, task.WorkerInstanceID), http.StatusConflict, "capture_worker_result_conflict")
	result.Candidates[0]["evidence"].(map[string]any)["inliers"] = 29
	requireCaptureWorkflowError(t, submit(captureWorkflowBody(t, result), task.LeaseToken, task.WorkerInstanceID), http.StatusConflict, "capture_worker_result_conflict")

	var bindings, registrations, registrationTasks int
	if err = f.db.QueryRowContext(f.ctx, `SELECT (SELECT count(*) FROM exam_answer_sheet_template_binding),
 (SELECT count(*) FROM page_registration_run), (SELECT count(*) FROM agent_worker_task WHERE source_type='page_registration_run')`).Scan(&bindings, &registrations, &registrationTasks); err != nil ||
		bindings != 1 || registrations != 1 || registrationTasks != 1 || len(audit.events) != 1 || audit.events[0].Action != "page.template_matched" {
		t.Fatalf("replay repeated writes: bindings=%d registrations=%d tasks=%d audit=%+v err=%v", bindings, registrations, registrationTasks, audit.events, err)
	}
	saved, err := f.runtime.Get(f.ctx, f.tenant, task.ID)
	if err != nil || saved.Status != workerruntime.StatusSucceeded || saved.ResultSchemaVersion != templateMatchResultReceiptVersion ||
		saved.DurationMS != 20 || saved.Revision != task.Revision+1 {
		t.Fatalf("replay updated accepted receipt: %+v err=%v", saved, err)
	}
}

func TestCapturePostgresTemplateMatchRejectsLegacySummaryReplay(t *testing.T) {
	f := newCaptureRegistrationFixture(t)
	path, task := f.queueTemplateMatch(t)
	input := TemplateMatchResultInput{TaskID: task.ID, LeaseToken: task.LeaseToken, ResultVersion: "fixture-v1", Decision: "unknown"}
	// 旧回执只保存摘要。即使请求与摘要相符，也无法确认输入证据和首次响应。
	store := NewPostgresStore(f.db)
	out, _, err := store.ApplyTemplateMatchResult(f.ctx, f.tenant, task.SourceID, input)
	if err != nil {
		t.Fatal(err)
	}
	summary := map[string]any{"template_match_run_id": out.ID, "result_version": input.ResultVersion,
		"decision": out.Decision, "selected_template_id": out.SelectedTemplateID, "score": out.Score, "margin": out.Margin}
	receipt, err := f.runtime.Complete(f.ctx, f.tenant, task.ID, workerruntime.CompleteInput{
		LeaseToken: task.LeaseToken, ResultSchemaVersion: "page-template-match-result-v1", Result: summary,
	})
	if err != nil {
		t.Fatal(err)
	}
	requireCaptureWorkflowError(t, f.request(t, "POST", path+"/result", captureWorkflowBody(t, input)), http.StatusConflict, "capture_worker_result_conflict")
	saved, err := f.runtime.Get(f.ctx, f.tenant, task.ID)
	if err != nil || saved.ResultPayloadHash != receipt.ResultPayloadHash || saved.Revision != receipt.Revision || len(f.audit.events) != 1 {
		t.Fatalf("legacy replay mutated receipt or wrote new audit: %+v audits=%+v err=%v", saved, f.audit.events, err)
	}
}

type templateMatchAuditRecorder struct {
	auth.Store
	mu     sync.Mutex
	events []auth.AuditEvent
}

func (a *templateMatchAuditRecorder) Audit(_ context.Context, event auth.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, event)
	return nil
}
