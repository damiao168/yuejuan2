package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type countedResourceBoundaries struct {
	*MemoryStore
	lookups map[requestBoundaryTarget]int
}

func (r *countedResourceBoundaries) ResolveResourceBoundary(ctx context.Context, scope AccessScope, kind, id string) (ResourceBoundary, error) {
	r.lookups[requestBoundaryTarget{resourceType: kind, resourceID: id}]++
	return r.MemoryStore.ResolveResourceBoundary(ctx, scope, kind, id)
}

func TestNestedResourceGuardsReuseLookupsOnlyWithinTheRequest(t *testing.T) {
	resolver := &countedResourceBoundaries{MemoryStore: NewMemoryStore(), lookups: make(map[requestBoundaryTarget]int)}
	const tenant = "tenant-a"
	resolver.AddResourceBoundary("exam", "exam-a", ResourceBoundary{TenantID: tenant, SchoolID: "school-a", ExamID: "exam-a"})
	resolver.AddResourceBoundary("review_task", "task-a", ResourceBoundary{TenantID: tenant, SchoolID: "school-a", ExamID: "exam-a", AssignedTo: "actor-a"})
	mux := http.NewServeMux()
	mux.Handle("GET /exams/{examId}/review-tasks/{id}", RequireRequestResourceBoundary(resolver)(
		RequireManagedRequestResourceBoundary(resolver)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))))

	// 教师可以读取本人任务，但普通读取通过仍不能代替学校管理授权。
	cases := []struct {
		scope AccessScope
		want  int
	}{
		{AccessScope{TenantID: tenant, ActorID: "actor-a", SchoolIDs: []string{"school-a"}, schoolWide: true, schoolManagementIDs: []string{"school-a"}}, http.StatusNoContent},
		{AccessScope{TenantID: tenant, ActorID: "actor-a", ExamIDs: []string{"exam-a"}, ReviewTaskIDs: []string{"task-a"}}, http.StatusForbidden},
	}
	for _, tc := range cases {
		request := httptest.NewRequest(http.MethodGet, "/exams/exam-a/review-tasks/task-a", nil)
		request = request.WithContext(WithAccessScope(request.Context(), tc.scope))
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code != tc.want {
			t.Fatalf("request status = %d, want %d: %s", recorder.Code, tc.want, recorder.Body.String())
		}
	}
	for _, target := range []requestBoundaryTarget{{"exam", "exam-a"}, {"review_task", "task-a"}} {
		if count := resolver.lookups[target]; count != 2 {
			t.Fatalf("each request must resolve %v exactly once, got %d total lookups", target, count)
		}
	}
}

func TestNestedResourceGuardsReusePreviouslyManagedLookup(t *testing.T) {
	resolver := &countedResourceBoundaries{MemoryStore: NewMemoryStore(), lookups: make(map[requestBoundaryTarget]int)}
	scope := AccessScope{TenantID: "tenant-a", ActorID: "actor-a", TenantWide: true}
	resolver.AddResourceBoundary("exam", "exam-a", ResourceBoundary{TenantID: scope.TenantID, ExamID: "exam-a", SchoolID: "school-a"})
	// 管理守卫在外层时，普通守卫重新核对授权，但消费同一个考试归属。
	mux := http.NewServeMux()
	mux.Handle("GET /exams/{examId}", RequireManagedRequestResourceBoundary(resolver)(
		RequireRequestResourceBoundary(resolver)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))))
	r := httptest.NewRequest(http.MethodGet, "/exams/exam-a", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(WithAccessScope(r.Context(), scope)))
	if count := resolver.lookups[requestBoundaryTarget{"exam", "exam-a"}]; w.Code != http.StatusNoContent || count != 1 {
		t.Fatalf("status=%d, resource lookups=%d, want %d and 1", w.Code, count, http.StatusNoContent)
	}
}

func TestNestedResourceGuardsResolveAgainAfterScopeIdentityChanges(t *testing.T) {
	resolver := &countedResourceBoundaries{MemoryStore: NewMemoryStore(), lookups: make(map[requestBoundaryTarget]int)}
	before := AccessScope{TenantID: "tenant-a", ActorID: "actor-a", ExamIDs: []string{"exam-a"}}
	after := AccessScope{TenantID: "tenant-b", ActorID: "actor-b", TenantWide: true}
	resolver.AddResourceBoundary("exam", "exam-a", ResourceBoundary{TenantID: before.TenantID, ExamID: "exam-a"})
	managed := RequireManagedRequestResourceBoundary(resolver)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("management guard allowed different tenant")
		w.WriteHeader(http.StatusNoContent)
	}))
	mux := http.NewServeMux()
	mux.Handle("GET /exams/{examId}", RequireRequestResourceBoundary(resolver)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		managed.ServeHTTP(w, r.WithContext(WithAccessScope(r.Context(), after)))
	})))
	request := httptest.NewRequest(http.MethodGet, "/exams/exam-a", nil)
	request = request.WithContext(WithAccessScope(request.Context(), before))
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || resolver.lookups[requestBoundaryTarget{"exam", "exam-a"}] != 2 {
		t.Fatalf("new scope must resolve again and fail authorization: status=%d lookups=%v", recorder.Code, resolver.lookups)
	}
}

func TestNestedResourceGuardsDoNotShareLookupsAcrossResolvers(t *testing.T) {
	readStore := NewMemoryStore()
	manageStore := NewMemoryStore()
	scope := AccessScope{TenantID: "tenant-a", ActorID: "actor-a", SchoolIDs: []string{"school-a"}, schoolWide: true, schoolManagementIDs: []string{"school-a"}}
	readStore.AddResourceBoundary("exam", "exam-a", ResourceBoundary{TenantID: scope.TenantID, SchoolID: "school-a", ExamID: "exam-a"})
	// 管理守卫使用独立的归属来源，不能沿用读取守卫看到的学校。
	manageStore.AddResourceBoundary("exam", "exam-a", ResourceBoundary{TenantID: scope.TenantID, SchoolID: "school-b", ExamID: "exam-a"})
	mux := http.NewServeMux()
	mux.Handle("GET /exams/{examId}", RequireRequestResourceBoundary(readStore)(
		RequireManagedRequestResourceBoundary(manageStore)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))))
	request := httptest.NewRequest(http.MethodGet, "/exams/exam-a", nil)
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request.WithContext(WithAccessScope(request.Context(), scope)))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("different resolver must enforce its own school boundary: status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
