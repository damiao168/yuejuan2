package idempotency

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

type resourceCommandBoundaryStore struct {
	*auth.MemoryStore
	resolutions int
	archived    bool
}

func (s *resourceCommandBoundaryStore) ResolveResourceBoundary(ctx context.Context, scope auth.AccessScope, kind, id string) (auth.ResourceBoundary, error) {
	s.resolutions++
	return s.MemoryStore.ResolveResourceBoundary(ctx, scope, kind, id)
}

func (s *resourceCommandBoundaryStore) IsExamArchived(context.Context, string, string) (bool, error) {
	return s.archived, nil
}

type resourceCommandReceiptStore struct {
	*MemoryStore
	begins int
	hash   string
}

func (s *resourceCommandReceiptStore) Begin(ctx context.Context, input BeginInput) (Record, bool, error) {
	s.begins++
	s.hash = input.RequestHash
	return s.MemoryStore.Begin(ctx, input)
}

func TestResourceCommandFingerprintRolloutAndCurrentAuthorization(t *testing.T) {
	for _, tc := range []struct{ route, path, otherPath, kind, permission, changedQueryPath string }{
		{"POST /api/v1/exams/{examId}/capture-batches", "/api/v1/exams/first/capture-batches", "/api/v1/exams/other/capture-batches", "exam", "capture:manage", ""},
		{"POST /api/v1/exams/{examId}/complete-collection", "/api/v1/exams/first/complete-collection", "/api/v1/exams/other/complete-collection", "exam", "capture:manage", ""},
		{"POST /api/v1/capture-batches/{id}/process", "/api/v1/capture-batches/first/process", "/api/v1/capture-batches/other/process", "capture_batch", "capture:manage", ""},
		{"POST /api/v1/exams/{examId}/scoring-runs", "/api/v1/exams/first/scoring-runs", "/api/v1/exams/other/scoring-runs", "exam", "grading:manage", ""},
		{
			route:            "POST /api/v1/paper-imports/{id}/cancel",
			path:             "/api/v1/paper-imports/first/cancel?expected_generation=1",
			otherPath:        "/api/v1/paper-imports/other/cancel?expected_generation=1",
			kind:             "paper_import",
			permission:       "exam:manage",
			changedQueryPath: "/api/v1/paper-imports/first/cancel?expected_generation=2",
		},
		{"POST /api/v1/submissions/{id}/ocr-tasks", "/api/v1/submissions/first/ocr-tasks", "/api/v1/submissions/other/ocr-tasks", "submission", "ocr:manage", ""},
		{"POST /api/v1/exams/{examId}/confirm-grades", "/api/v1/exams/first/confirm-grades", "/api/v1/exams/other/confirm-grades", "exam", "score:manage", ""},
		{"POST /api/v1/exams/{examId}/publish", "/api/v1/exams/first/publish", "/api/v1/exams/other/publish", "exam", "score:manage", ""},
		{"POST /api/v1/score-releases/{id}/publish", "/api/v1/score-releases/first/publish", "/api/v1/score-releases/other/publish", "score_release", "score:manage", ""},
		{"POST /api/v1/answer-sheet-print-sheets/{id}/reprint", "/api/v1/answer-sheet-print-sheets/first/reprint", "/api/v1/answer-sheet-print-sheets/other/reprint", "answer_sheet_print_sheet", "exam:manage", ""},
	} {
		t.Run(tc.route, func(t *testing.T) {
			user := auth.User{ID: "operator", TenantID: "tenant", Roles: []string{"school_admin"}, Permissions: []string{tc.permission},
				DataScope: map[string]any{"scope": "school", "school_id": "school-a"}}
			scope, err := auth.ResolveDeclaredAccessScope(user)
			if err != nil {
				t.Fatal(err)
			}
			boundaries := &resourceCommandBoundaryStore{MemoryStore: auth.NewMemoryStore()}
			target := auth.ResourceBoundary{TenantID: user.TenantID, SchoolID: "school-a", ExamID: "exam", ClassIDs: []string{"class-b", "class-a"}}
			boundaries.AddResourceBoundary(tc.kind, "first", target)
			boundaries.AddResourceBoundary(tc.kind, "other", target)
			store := &resourceCommandReceiptStore{MemoryStore: NewMemoryStore()}
			const receipt = "protected receipt"
			executions := 0
			endpoint := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				executions++
				w.WriteHeader(http.StatusCreated)
				if _, err := w.Write([]byte(receipt)); err != nil {
					t.Fatal(err)
				}
			})
			router := func(writeV2, guard bool) *http.ServeMux {
				handler := auth.RequirePermission(tc.permission)(Middleware(store, Options{Enforce: true, ResourceHashV2: writeV2})(endpoint))
				if guard {
					if tc.route == "POST /api/v1/exams/{examId}/confirm-grades" {
						// 成绩确认的管理门禁应复用外层已经解析的考试归属。
						handler = auth.RequireManagedRequestResourceBoundary(boundaries)(handler)
					}
					handler = auth.RequireRequestResourceBoundary(boundaries)(handler)
				}
				mux := http.NewServeMux()
				mux.Handle(tc.route, handler)
				return mux
			}
			v1, v2 := router(false, true), router(true, true)
			assert := func(entry http.Handler, key, path, body string, status int, replay bool, begins, resolutions int) {
				t.Helper()
				beforeBegin, beforeResolution := store.begins, boundaries.resolutions
				r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				r.Header.Set(Header, key)
				ctx := auth.WithAccessScope(auth.WithUser(r.Context(), user), scope)
				w := httptest.NewRecorder()
				entry.ServeHTTP(w, r.WithContext(ctx))
				gotReplay := w.Header().Get("Idempotency-Replayed") == "true"
				if w.Code != status || gotReplay != replay || (w.Body.String() == receipt) != (status == http.StatusCreated) {
					t.Fatalf("%s %s: status %d, replay %t, body %q; want status %d, replay %t", key, path, w.Code, gotReplay, w.Body.String(), status, replay)
				}
				if gotBegin, gotResolution := store.begins-beforeBegin, boundaries.resolutions-beforeResolution; gotBegin != begins || gotResolution != resolutions {
					t.Fatalf("%s %s: Begin called %d times and boundary resolved %d times; want %d, %d", key, path, gotBegin, gotResolution, begins, resolutions)
				}
			}

			// 升级读取旧收据时仍核对完整授权。新指纹只忽略与目标无关的派生分派变化。
			assert(v1, "old", tc.path, `{}`, http.StatusCreated, false, 1, 1)
			if len(store.hash) != 64 || strings.HasPrefix(store.hash, "v2:") {
				t.Fatalf("default writes must use v1, got %q", store.hash)
			}
			assert(v2, "old", tc.path, `{}`, http.StatusCreated, true, 1, 1)
			assert(v2, "new", tc.path, `{}`, http.StatusCreated, false, 1, 1)
			if !strings.HasPrefix(store.hash, "v2:") {
				t.Fatalf("enabled writes must use v2, got %q", store.hash)
			}
			expectedExecutions := 2
			switch tc.route {
			case "POST /api/v1/exams/{examId}/complete-collection":
				// 收卷正文的命令键由领域处理。开启强制幂等和 v2 后，请求头仍可省略。
				assert(v2, "", tc.path, `{"revision":4,"idempotency_key":"collection-body-command"}`, http.StatusCreated, false, 0, 1)
				expectedExecutions++
			case "POST /api/v1/score-releases/{id}/publish":
				// 正式版本由路径确认，仍允许没有传输层键的发布请求。
				assert(v2, "", tc.path, `{}`, http.StatusCreated, false, 0, 1)
				expectedExecutions++
			}
			scope.ReviewTaskIDs = []string{"unrelated-review-task"}
			target.ClassIDs = []string{"class-a", "class-b", "class-a"}
			boundaries.AddResourceBoundary(tc.kind, "first", target)
			assert(v2, "old", tc.path, `{}`, http.StatusConflict, false, 1, 1)
			assert(v2, "new", tc.path, `{}`, http.StatusCreated, true, 1, 1)
			assert(v1, "new", tc.path, `{}`, http.StatusCreated, true, 1, 1)
			assert(v2, "new", tc.path, `{"changed":true}`, http.StatusConflict, false, 1, 1)
			assert(v2, "new", tc.otherPath, `{}`, http.StatusConflict, false, 1, 1)
			if tc.changedQueryPath != "" {
				assert(v2, "new", tc.changedQueryPath, `{}`, http.StatusConflict, false, 1, 1)
			}

			// 归档、撤销权限或变更学校都先于收据查询，不能借旧键拿到业务响应。
			boundaries.archived = true
			assert(v2, "new", tc.path, `{}`, http.StatusConflict, false, 0, 1)
			boundaries.archived = false
			user.Permissions = nil
			assert(v1, "old", tc.path, `{}`, http.StatusForbidden, false, 0, 1)
			assert(v2, "new", tc.path, `{}`, http.StatusForbidden, false, 0, 1)
			user.Permissions = []string{tc.permission}
			target.SchoolID = "school-b"
			boundaries.AddResourceBoundary(tc.kind, "first", target)
			assert(v2, "new", tc.path, `{}`, http.StatusForbidden, false, 0, 1)
			assert(router(true, false), "new", tc.path, `{}`, http.StatusForbidden, false, 0, 0)
			if executions != expectedExecutions {
				t.Fatalf("handler executed %d times, want %d", executions, expectedExecutions)
			}
		})
	}
}
