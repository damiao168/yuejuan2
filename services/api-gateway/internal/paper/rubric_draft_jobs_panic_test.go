package paper

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/safego"
)

func TestRubricDraftJobsPanicSettlesOwnedLeaseAndPreservesCancellation(t *testing.T) {
	for _, cancelling := range []bool{false, true} {
		name := "failed"
		if cancelling {
			name = "cancelled"
		}
		t.Run(name, func(t *testing.T) {
			server := questionDraftServer(t, nil)
			defer server.Close()
			store, question, jobs, scope := newRubricDraftJobsFixture(t, server)
			job := createRubricDraftJobForQuestion(t, jobs, scope, question)
			record, err := store.claimRubricDraftJob(t.Context(), time.Minute, job.ID)
			if err != nil || record == nil {
				t.Fatalf("claim: %#v %v", record, err)
			}
			if cancelling {
				if _, err := store.cancelRubricDraftJob(t.Context(), scope.TenantID, scope.ActorID, question.ExamID, job.ID); err != nil {
					t.Fatal(err)
				}
			}
			var reports int
			jobs.WithPanicReporter(func(_ context.Context, name, stack string) {
				reports++
				if name != "rubric_draft" || stack == "" || strings.Contains(stack, "synthetic-private-model-key") {
					t.Errorf("unexpected panic report: %s %s", name, stack)
				}
			})
			jobs.service.modelResolver = func(context.Context, string) (*DocumentModelConfig, error) {
				panic("synthetic-private-model-key")
			}
			var failures []error
			jobs.execute(t.Context(), *record, func(err error) { failures = append(failures, err) })
			current, err := store.getRubricDraftJob(t.Context(), scope.TenantID, scope.ActorID, question.ExamID, job.ID)
			if err != nil || current.Job.Status != name || current.Job.Result != nil || current.LeaseToken != "" || !current.LeaseUntil.IsZero() || current.Job.Attempt != 1 {
				t.Fatalf("panic did not settle owned work: %#v err=%v", current, err)
			}
			if !cancelling && (!strings.Contains(current.Job.Error, "可能已计费") || strings.Contains(current.Job.Error, "synthetic-private-model-key")) {
				t.Fatalf("unsafe panic error: %s", current.Job.Error)
			}
			if reports != 1 || len(failures) != 1 || !errors.Is(failures[0], safego.ErrPanic) {
				t.Fatalf("panic lost reporting: reports=%d errors=%v", reports, failures)
			}
			if next, err := store.claimRubricDraftJob(t.Context(), time.Minute, job.ID); err != nil || next != nil {
				t.Fatalf("paid call was automatically replayed: %#v err=%v", next, err)
			}
			if err := store.finishRubricDraftJob(t.Context(), *record, "succeeded", &MathRubricDraftResponse{}, "", time.Time{}); !errors.Is(err, ErrConflict) {
				t.Fatalf("old lease overwrote panic result: %v", err)
			}
		})
	}
}

type rubricDraftPanicStore struct {
	rubricDraftJobStore
	claimPanic  atomic.Bool
	finishPanic atomic.Bool
}

func (s *rubricDraftPanicStore) claimRubricDraftJob(ctx context.Context, lease time.Duration, id string) (*rubricDraftJobRecord, error) {
	if s.claimPanic.CompareAndSwap(true, false) {
		panic("synthetic claim failure")
	}
	return s.rubricDraftJobStore.claimRubricDraftJob(ctx, lease, id)
}

func (s *rubricDraftPanicStore) finishRubricDraftJob(ctx context.Context, record rubricDraftJobRecord, status string, result *MathRubricDraftResponse, message string, retryAt time.Time) error {
	if s.finishPanic.CompareAndSwap(true, false) {
		panic("synthetic finish failure")
	}
	return s.rubricDraftJobStore.finishRubricDraftJob(ctx, record, status, result, message, retryAt)
}

// 结算仓储抛错时不能假装释放租约；下一次领取按原有超时规则结算，模型不会自动重放。
func TestRubricDraftJobsWorkersSurviveClaimAndFinishPanics(t *testing.T) {
	for _, stage := range []string{"claim", "finish"} {
		t.Run(stage, func(t *testing.T) {
			server := questionDraftServer(t, nil)
			defer server.Close()
			store, question, jobs, scope := newRubricDraftJobsFixture(t, server)
			job := createRubricDraftJobForQuestion(t, jobs, scope, question)
			wrapped := &rubricDraftPanicStore{rubricDraftJobStore: store}
			wrapped.claimPanic.Store(stage == "claim")
			wrapped.finishPanic.Store(stage == "finish")
			jobs.store = wrapped
			reports := make(chan string, 5)
			jobs.WithPanicReporter(func(_ context.Context, name, _ string) { reports <- name })
			workerCtx, stop := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				// 回调也可能出错，不能让恢复链路再次击穿工作池。
				jobs.Run(workerCtx, func(error) { panic("synthetic error callback failure") })
			}()
			t.Cleanup(func() {
				stop()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("panic orphaned worker shutdown waiter")
				}
			})
			select {
			case report := <-reports:
				if report != "rubric_draft" {
					t.Fatalf("panic reported as %s, want rubric_draft", report)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not report panic")
			}
			if stage == "finish" {
				store.mu.Lock()
				expired := store.rubricDraftJobs[job.ID]
				expired.LeaseUntil = time.Now().Add(-time.Second)
				store.rubricDraftJobs[job.ID] = expired
				store.mu.Unlock()
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				current, err := store.getRubricDraftJob(t.Context(), scope.TenantID, scope.ActorID, question.ExamID, job.ID)
				if err != nil {
					t.Fatal(err)
				}
				wantStatus := "succeeded"
				if stage == "finish" {
					wantStatus = "failed"
				}
				if current.Job.Status == wantStatus {
					if current.Job.Attempt != 1 {
						t.Fatalf("panic replayed an upstream call: %#v", current.Job)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("pool stopped processing after panic: %#v", current.Job)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

type rubricDraftPollingStore struct {
	rubricDraftJobStore
	created chan RubricDraftJob
	claims  atomic.Int32
}

func (s *rubricDraftPollingStore) createRubricDraftJob(ctx context.Context, record rubricDraftJobRecord, regenerate bool) (RubricDraftJob, error) {
	job, err := s.rubricDraftJobStore.createRubricDraftJob(ctx, record, regenerate)
	if err == nil {
		s.created <- job
	}
	return job, err
}

func (s *rubricDraftPollingStore) claimRubricDraftJob(ctx context.Context, lease time.Duration, id string) (*rubricDraftJobRecord, error) {
	s.claims.Add(1)
	return s.rubricDraftJobStore.claimRubricDraftJob(ctx, lease, id)
}

func TestRubricDraftJobsLegacyWaitLeavesPersistentClaimsToWorker(t *testing.T) {
	server := questionDraftServer(t, nil)
	defer server.Close()
	store, question, jobs, scope := newRubricDraftJobsFixture(t, server)
	wrapped := &rubricDraftPollingStore{rubricDraftJobStore: store, created: make(chan RubricDraftJob, 1)}
	jobs.store = wrapped
	handler := &Handler{rubricDraftJobs: jobs}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, "/rubric-draft", nil).WithContext(ctx)
	request.SetPathValue("examId", question.ExamID)
	request.SetPathValue("questionId", question.ID)
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.waitQuestionRubricDraftJob(httptest.NewRecorder(), request, scope, QuestionMathRubricDraftInput{ExpectedQuestion: &question})
	}()
	select {
	case <-wrapped.created:
	case <-time.After(5 * time.Second):
		t.Fatal("legacy request did not enqueue task")
	}
	select {
	case <-done:
		t.Fatal("legacy request completed without a background worker")
	case <-time.After(150 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled request orphaned result waiter")
	}
	if wrapped.claims.Load() != 0 {
		t.Fatalf("HTTP request claimed persistent work %d times", wrapped.claims.Load())
	}
}

func TestRubricDraftJobsLegacyMemoryWaitReturnsAfterTaskPanic(t *testing.T) {
	server := questionDraftServer(t, nil)
	defer server.Close()
	_, question, jobs, scope := newRubricDraftJobsFixture(t, server)
	resolver := jobs.service.modelResolver
	var calls int
	jobs.service.modelResolver = func(ctx context.Context, tenantID string) (*DocumentModelConfig, error) {
		calls++
		if calls > 1 {
			panic("synthetic model panic")
		}
		return resolver(ctx, tenantID)
	}
	jobs.WithPanicReporter(func(context.Context, string, string) {})
	handler := &Handler{rubricDraftJobs: jobs}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, "/rubric-draft", nil).WithContext(ctx)
	request.SetPathValue("examId", question.ExamID)
	request.SetPathValue("questionId", question.ID)
	response := httptest.NewRecorder()
	handler.waitQuestionRubricDraftJob(response, request, scope, QuestionMathRubricDraftInput{ExpectedQuestion: &question})
	if response.Code != http.StatusConflict || ctx.Err() != nil {
		t.Fatalf("panic left synchronous waiter active: %d %s context=%v", response.Code, response.Body.String(), ctx.Err())
	}
}
