package auth

import (
	"context"
	"database/sql/driver"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type submittedTaskBoundaryStore struct {
	*MemoryStore
	allowed bool
	err     error
	calls   int
}

func (s *submittedTaskBoundaryStore) CanReadSubmittedReviewTask(_ context.Context, tenantID, taskID, reviewerID string) (bool, error) {
	s.calls++
	return s.allowed && tenantID == "tenant-1" && taskID == "history-1" && reviewerID == "grader-1", s.err
}

func (s *submittedTaskBoundaryStore) SubmittedReviewGradeID(ctx context.Context, tenantID, taskID, reviewerID string) (string, error) {
	allowed, err := s.CanReadSubmittedReviewTask(ctx, tenantID, taskID, reviewerID)
	if allowed {
		return "grade-1", err
	}
	return "", err
}

func (s *submittedTaskBoundaryStore) SubmittedArbitrationGradeID(ctx context.Context, tenantID, taskID, actorID string) (string, error) {
	return s.SubmittedReviewGradeID(ctx, tenantID, taskID, actorID)
}

func TestSubmittedReviewTaskReadBoundaryDoesNotExpandWriteOrSiblingAccess(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, owner, tenant string
		proof, permitted                  bool
		lookupError                       error
		want, calls                       int
	}{
		{"own context", "GET", "/review-tasks/history-1/context", "grader-1", "tenant-1", true, true, nil, 200, 1},
		{"own workspace", "GET", "/review-tasks/history-1/workspace", "grader-1", "tenant-1", true, true, nil, 200, 1},
		{"own image", "GET", "/review-tasks/history-1/segment-image", "grader-1", "tenant-1", true, true, nil, 200, 1},
		{"head image", "HEAD", "/review-tasks/history-1/segment-image", "grader-1", "tenant-1", true, true, nil, 200, 1},
		{"renew remains denied", "POST", "/review-tasks/history-1/renew", "grader-1", "tenant-1", true, true, nil, 403, 0},
		{"draft remains denied", "PUT", "/review-tasks/history-1/draft", "grader-1", "tenant-1", true, true, nil, 403, 0},
		{"submit remains denied", "POST", "/review-tasks/history-1/submit", "grader-1", "tenant-1", true, true, nil, 403, 0},
		{"annotation creation remains denied", "POST", "/review-tasks/history-1/annotations", "grader-1", "tenant-1", true, true, nil, 403, 0},
		{"another owner", "GET", "/review-tasks/history-1/context", "grader-2", "tenant-1", true, true, nil, 403, 0},
		{"another tenant", "GET", "/review-tasks/history-1/context", "grader-1", "tenant-2", true, true, nil, 403, 0},
		{"missing formal grade", "GET", "/review-tasks/history-1/context", "grader-1", "tenant-1", false, true, nil, 403, 1},
		{"role permission revoked", "GET", "/review-tasks/history-1/context", "grader-1", "tenant-1", true, false, nil, 403, 1},
		{"proof unavailable", "GET", "/review-tasks/history-1/context", "grader-1", "tenant-1", false, true, errors.New("unavailable"), 500, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &submittedTaskBoundaryStore{MemoryStore: NewMemoryStore(), allowed: tc.proof, err: tc.lookupError}
			store.AddResourceBoundary("review_task", "history-1", ResourceBoundary{TenantID: tc.tenant, AssignedTo: tc.owner})
			mux := http.NewServeMux()
			pattern := strings.Replace(tc.path, "/history-1/", "/{id}/", 1)
			mux.Handle(tc.method+" "+pattern, RequireRequestResourceBoundary(store)(RequirePermission("review:work")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))))
			user := User{ID: "grader-1", TenantID: "tenant-1"}
			if tc.permitted {
				user.Permissions = []string{"review:work"}
			}
			// 提交后活动任务集合为空；只读核验不能把整场考试或提交扩进普通作用域。
			scope := AccessScope{TenantID: user.TenantID, ActorID: user.ID, AssignedOnly: true}
			request := httptest.NewRequest(tc.method, tc.path, nil)
			request = request.WithContext(WithAccessScope(WithUser(request.Context(), user), scope))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != tc.want || store.calls != tc.calls {
				t.Fatalf("status=%d calls=%d, want %d/%d: %s", response.Code, store.calls, tc.want, tc.calls, response.Body.String())
			}
		})
	}
}

func TestSubmittedReviewTaskProofIsBoundToCurrentOwnerAndFormalGrade(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		var rows [][]driver.Value
		if allowed {
			rows = [][]driver.Value{{"grade-1"}}
		}
		store, script := openAuthBatch49Store(t, []authBatch49Step{{
			kind: "query", fragment: "AND t.status IN ('submitted','completed') AND t.deleted_at IS NULL\n  AND g.reviewer_id=$3::uuid AND g.deleted_at IS NULL",
			args: []any{"tenant-1", "task-1", "reviewer-1"}, columns: 1, rows: rows,
		}})
		got, err := store.CanReadSubmittedReviewTask(t.Context(), "tenant-1", "task-1", "reviewer-1")
		if err != nil || got != allowed {
			t.Fatalf("proof=%v err=%v want=%v", got, err, allowed)
		}
		assertAuthBatch49Script(t, script, "")
	}
}

func TestTenantWideReviewSubmitChecksTaskStateAndFormalGrade(t *testing.T) {
	for _, tc := range []struct {
		status, receiptGrade string
		hasGrade             bool
		wantStatus, calls    int
	}{
		{"assigned", "", false, 200, 0},
		{"completed", "grade-1", true, 200, 1},
		{"submitted", "", false, 403, 1},
		{"cancelled", "", false, 403, 0},
	} {
		t.Run(tc.status, func(t *testing.T) {
			store := &submittedTaskBoundaryStore{MemoryStore: NewMemoryStore(), allowed: tc.hasGrade}
			user := User{ID: "grader-1", TenantID: "tenant-1", Permissions: []string{"review:manage"}}
			store.AddResourceBoundary("review_task", "history-1", ResourceBoundary{TenantID: user.TenantID, AssignedTo: user.ID, TaskStatus: tc.status})
			scope := AccessScope{TenantID: user.TenantID, ActorID: user.ID, TenantWide: true}
			mux := http.NewServeMux()
			mux.Handle("POST /review-tasks/{id}/submit", RequireReviewSubmissionBoundary(store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, gradeID, ok := TaskSubmissionBoundaryFromContext(r.Context(), user, "history-1"); !ok || gradeID != tc.receiptGrade {
					t.Fatalf("receipt grade = %q, scoped = %v", gradeID, ok)
				}
				w.WriteHeader(http.StatusOK)
			})))
			request := httptest.NewRequest(http.MethodPost, "/review-tasks/history-1/submit", nil)
			request = request.WithContext(WithAccessScope(WithUser(request.Context(), user), scope))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != tc.wantStatus || store.calls != tc.calls {
				t.Fatalf("status=%d calls=%d, want %d/%d", response.Code, store.calls, tc.wantStatus, tc.calls)
			}
		})
	}
}

func TestTenantWideArbitrationSubmitRequiresActiveTaskOrCurrentFinalGrade(t *testing.T) {
	for _, tc := range []struct {
		status, owner, gradeID string
		proof, allowed         bool
		wantLookups            int
	}{
		{"assigned", "grader-1", "", false, true, 0},
		{"assigned", "grader-2", "", true, false, 0},
		{"submitted", "grader-1", "grade-1", true, true, 1},
		{"submitted", "grader-1", "", false, false, 1},
		{"pending", "grader-1", "", true, false, 0},
		{"cancelled", "grader-1", "", true, false, 0},
		{"completed", "grader-1", "", true, false, 0},
	} {
		t.Run(tc.status+"/"+tc.owner+"/"+tc.gradeID, func(t *testing.T) {
			store := &submittedTaskBoundaryStore{MemoryStore: NewMemoryStore(), allowed: tc.proof}
			scope := AccessScope{TenantID: "tenant-1", ActorID: "grader-1", TenantWide: true}
			boundary := ResourceBoundary{TenantID: scope.TenantID, AssignedTo: tc.owner, ResourceType: "arbitration_task", ResourceID: "history-1", TaskStatus: tc.status}
			submission, allowed, err := authorizeTaskSubmission(store, httptest.NewRequest(http.MethodPost, "/arbitration-tasks/history-1/submit", nil), scope, boundary, true)
			if err != nil || allowed != tc.allowed || submission.gradeID != tc.gradeID || store.calls != tc.wantLookups {
				t.Fatalf("allowed=%v grade=%s lookups=%d err=%v", allowed, submission.gradeID, store.calls, err)
			}
		})
	}
}
