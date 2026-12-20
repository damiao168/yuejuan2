package idempotency

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

type reviewReceiptBoundaryStore struct{ *auth.MemoryStore }

// 保留仲裁接入前已落库的普通阅卷 v2 指纹，包括当时序列化的资源字段和顺序。
func TestReviewSubmissionKeepsDeployedV2Hash(t *testing.T) {
	user := auth.User{ID: "owner", TenantID: "tenant", Roles: []string{"grader"}, Permissions: []string{"review:work"}}
	target := auth.ResourceBoundary{ResourceType: "review_task", ResourceID: "review", TenantID: user.TenantID, AssignedTo: user.ID, ExamID: "exam", SubmissionID: "submission", TaskStatus: "submitted"}
	hash, _, err := taskSubmissionRequestHashes("request", user, nil, target, true, false)
	if err != nil || hash != "v2:25151f248e79f094c98bd34e687a5c1f4f0c8c0c238e90826cc5d6d972009086" {
		t.Fatalf("review submission v2 hash=%q err=%v", hash, err)
	}
}

func (s reviewReceiptBoundaryStore) SubmittedReviewGradeID(context.Context, string, string, string) (string, error) {
	return "official-grade", nil
}

func TestCompletedReviewSubmissionReplaysOnlyMatchingReceipt(t *testing.T) {
	const route = "POST /api/v1/review-tasks/{id}/submit"
	const path = "/api/v1/review-tasks/review/submit"
	const body = `{"score":4,"expected_revision":1}`
	const receipt = `{"task":{"id":"review","exam_id":"exam","submission_id":"submission"},"human_grade":{"id":"official-grade","review_task_id":"review","tenant_id":"tenant","reviewer_id":"owner"}}`
	user := auth.User{ID: "owner", TenantID: "tenant", Roles: []string{"grader"}, Permissions: []string{"review:work"}}
	target := auth.ResourceBoundary{ResourceType: "review_task", ResourceID: "review", TenantID: user.TenantID, AssignedTo: user.ID, ExamID: "exam", SubmissionID: "submission"}
	scope := auth.AccessScope{TenantID: user.TenantID, ActorID: user.ID, AssignedOnly: true}
	prior := scope
	prior.ReviewTaskIDs = []string{target.ResourceID}
	prior.ExamIDs = []string{target.ExamID}
	prior.SubmissionIDs = []string{target.SubmissionID}
	newRequest := func(url, raw, key string, actor auth.User) *http.Request {
		r := httptest.NewRequest(http.MethodPost, url, strings.NewReader(raw))
		r.Header.Set(Header, key)
		return r.WithContext(auth.WithUser(auth.WithAccessScope(r.Context(), scope), actor))
	}
	requestHash, _, _, err := prepareRequestHash(newRequest(path, body, "legacy", user), route, true)
	if err != nil {
		t.Fatal(err)
	}
	legacyHash, err := authorizedRequestHash(requestHash, user, &prior)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore()
	seed := func(key, response string, expiry time.Time) {
		input := BeginInput{TenantID: user.TenantID, ActorID: user.ID, Method: http.MethodPost, Route: route, Key: key, RequestHash: legacyHash, ExpiresAt: expiry}
		record, execute, err := store.Begin(t.Context(), input)
		if !execute || err != nil {
			t.Fatalf("reserve %s: execute=%v err=%v", key, execute, err)
		}
		if response != "" {
			if err := store.Complete(t.Context(), input.WithReservation(record), http.StatusCreated, nil, []byte(response)); err != nil {
				t.Fatal(err)
			}
		}
	}
	seed("legacy", receipt, time.Now().Add(time.Hour))
	seed("pending", "", time.Now().Add(-time.Hour))
	seed("expired", receipt, time.Now().Add(-time.Hour))
	seed("unmatched", strings.Replace(receipt, "official-grade", "other-grade", 1), time.Now().Add(time.Hour))
	resolver := reviewReceiptBoundaryStore{auth.NewMemoryStore()}
	resolver.AddResourceBoundary("review_task", "review", target)
	mux := http.NewServeMux()
	mux.Handle(route, auth.RequireReviewSubmissionBoundary(resolver)(auth.RequirePermission("review:work")(
		Middleware(store, Options{Enforce: true, ProcessingTimeout: time.Nanosecond})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("history-only authorization reached the submit handler")
		})),
	)))
	// 旧指纹原来包含活动任务；完成后只允许原路径、查询及正文，过期预留也不能接管。
	for _, tc := range []struct {
		name, key, url, raw string
		status              int
	}{
		{"exact legacy receipt", "legacy", path, body, 201},
		{"changed body", "legacy", path, body + " ", 409},
		{"changed query", "legacy", path + "?changed=1", body, 409},
		{"other official grade", "unmatched", path, body, 403},
		{"expired receipt", "expired", path, body, 403},
		{"stale processing", "pending", path, body, 409},
		{"unseen key", "missing", path, body, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, newRequest(tc.url, tc.raw, tc.key, user))
			if rec.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
			if tc.status == http.StatusCreated {
				if rec.Header().Get("Idempotency-Replayed") != "true" || rec.Body.String() != receipt {
					t.Fatalf("response is not the original receipt: %s", rec.Body.String())
				}
			} else if rec.Header().Get("Idempotency-Replayed") != "" || strings.Contains(rec.Body.String(), "official-grade") {
				t.Fatalf("response disclosed a stored receipt: %s", rec.Body.String())
			}
		})
	}
	user.Permissions = nil
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, newRequest(path, body, "legacy", user))
	if rec.Code != http.StatusForbidden || rec.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("revoked permission did not deny replay: %d %s", rec.Code, rec.Body.String())
	}
	if len(store.records) != 4 {
		t.Fatalf("replay-only request reserved another record: %d", len(store.records))
	}
}
