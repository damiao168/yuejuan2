package auth

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type requestParameterPolicyResolver struct {
	calls            int
	allowedResources []string
}

func (resolver *requestParameterPolicyResolver) ResolveResourceBoundary(_ context.Context, scope AccessScope, resource, id string) (ResourceBoundary, error) {
	resolver.calls++
	if slices.Contains(resolver.allowedResources, resource) {
		return ResourceBoundary{TenantID: scope.TenantID, ExamID: id}, nil
	}
	return ResourceBoundary{}, ErrResourceBoundaryNotFound
}

func TestReviewedRequestParameterFamiliesRejectUndeclaredRoutes(t *testing.T) {
	// 模拟后来新增或改名的路由。即使含有通用解析器认识的 files 参数，也不能跳过其余参数的授权声明。
	patterns := []string{
		"GET /api/v1/exam-management/{kind}/{id}/files/{fileId}",
		"GET /api/v1/exam-management/{category}/{id}",
		"PUT /api/v1/exam-management/{kind}/{id}",
		"GET /api/v1/exam-management/commands/{commandID}/{version}",
		"POST /api/v1/exam-sessions/{sessionId}/restart",
		"GET /api/v1/exams/{examId}/report-exports/{exportId}/{otherId}",
		"GET /api/v1/exams/{examId}/score-release-exports/{exportId}/{otherId}",
		"GET /api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}/{otherId}",
		"GET /api/v1/files/{id}/download/{otherId}",
		"GET /api/v1/files/{fileKey}/download",
		"GET /api/v1/students/{studentId}/reports/{reportId}",
		"PUT /api/v1/students/{id}/enrollment/{classId}",
		"PATCH /api/v1/grades/{gradeId}",
		"DELETE /api/v1/classes/{id}/students/{studentId}",
		"GET /api/v1/exams/{examId}/extensions/{extensionId}",
		"GET /api/v1/exams/{renamedExam}/grading-ai-plan",
		"GET /api/v1/users/{id}/new-operation",
		"GET /api/v1/internal/exams/{examId}",
	}
	for _, pattern := range patterns {
		t.Run(pattern, func(t *testing.T) {
			resolver := &requestParameterPolicyResolver{allowedResources: parameterPolicyFixtureResources(pattern)}
			guards := map[string]func(http.Handler) http.Handler{
				"declared parameters": RequireDeclaredRequestParameters,
				"resource":            RequireRequestResourceBoundary(resolver),
				"resource nil":        RequireRequestResourceBoundary(nil),
				"managed resource":    RequireManagedRequestResourceBoundary(resolver),
			}
			for name, guard := range guards {
				t.Run(name, func(t *testing.T) {
					mux := http.NewServeMux()
					mux.Handle(pattern, guard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
						t.Error("undeclared parameters reached the handler")
					})))
					request := requestForParameterPolicy(pattern)
					recorder := httptest.NewRecorder()
					mux.ServeHTTP(recorder, request)
					if recorder.Code != http.StatusForbidden || resolver.calls != 0 {
						t.Fatalf("undeclared route must fail before lookup: status=%d calls=%d body=%s", recorder.Code, resolver.calls, recorder.Body.String())
					}
				})
			}
		})
	}
}

func TestMuxRouteParameterChecksCoverIndependentHandlers(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		method  string
		path    string
		want    int
	}{
		{"GET /api/v1/exams/{examId}/extensions/{extensionId}", http.MethodGet, "/api/v1/exams/exam/extensions/item", http.StatusForbidden},
		{"GET /api/v1/internal/exams/{examId}", http.MethodGet, "/api/v1/internal/exams/exam", http.StatusForbidden},
		{"GET /api/v1/public/schools/{code}", http.MethodHead, "/api/v1/public/schools/school", http.StatusNoContent},
		{"GET /api/v1/question-bank/versions/{versionId}", http.MethodGet, "/api/v1/question-bank/versions/version", http.StatusNoContent},
		{"POST /api/v1/internal/worker/files/{fileId}/commit", http.MethodPost, "/api/v1/internal/worker/files/upload/commit", http.StatusNoContent},
		{"POST /api/v1/internal/capture/files/{fileId}/upload-intents", http.MethodPost, "/api/v1/internal/capture/files/captured/upload-intents", http.StatusNoContent},
		{"POST /api/v1/internal/capture/files/{fileId}/upload-intents/{intentId}/commit", http.MethodPost, "/api/v1/internal/capture/files/captured/upload-intents/intent/commit", http.StatusNoContent},
		{"POST /api/v1/internal/page-registration-runs/{runId}/upload-intents", http.MethodPost, "/api/v1/internal/page-registration-runs/run/upload-intents", http.StatusNoContent},
		{"POST /api/v1/internal/page-registration-runs/{runId}/upload-intents/{intentId}/commit", http.MethodPost, "/api/v1/internal/page-registration-runs/run/upload-intents/intent/commit", http.StatusNoContent},
		{"GET /health/live", http.MethodGet, "/health/live", http.StatusNoContent},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.Handle(tc.pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for _, parameter := range requestPatternParameters(tc.pattern) {
					if r.PathValue(parameter) == "" {
						t.Errorf("missing matched value %q", parameter)
					}
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			recorder := httptest.NewRecorder()
			RequireMuxRouteParameters(mux, mux).ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, nil))
			if recorder.Code != tc.want {
				t.Fatalf("route parameter gate returned %d, want %d: %s", recorder.Code, tc.want, recorder.Body.String())
			}
		})
	}
}

func TestReviewedRequestParametersKeepDomainDelegation(t *testing.T) {
	for pattern := range delegatedRequestParameterPolicies {
		t.Run(pattern, func(t *testing.T) {
			resolver := &requestParameterPolicyResolver{allowedResources: parameterPolicyFixtureResources(pattern)}
			mux := http.NewServeMux()
			mux.Handle(pattern, RequireRequestResourceBoundary(resolver)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				scope, ok := AccessScopeFromContext(r.Context())
				if !ok || scope.TenantID != "policy-tenant" || scope.ActorID != "policy-actor" {
					t.Error("delegation changed authenticated scope")
				}
				w.WriteHeader(http.StatusNoContent)
			})))
			request := requestForParameterPolicy(pattern)
			recorder := httptest.NewRecorder()
			mux.ServeHTTP(recorder, request)
			wantLookups := len(resolver.allowedResources)
			if recorder.Code != http.StatusNoContent || resolver.calls != wantLookups {
				t.Fatalf("domain IDs must retain their exact handler checks: status=%d calls=%d body=%s", recorder.Code, resolver.calls, recorder.Body.String())
			}
			if request.Method == http.MethodGet {
				request = requestForParameterPolicy(pattern)
				request.Method = http.MethodHead
				recorder = httptest.NewRecorder()
				mux.ServeHTTP(recorder, request)
				if recorder.Code != http.StatusNoContent {
					t.Fatalf("HEAD must use the matched GET declaration: status=%d body=%s", recorder.Code, recorder.Body.String())
				}
			}
		})
	}
}

func parameterPolicyFixtureResources(pattern string) []string {
	switch {
	case strings.Contains(pattern, "/api/v1/files/"):
		return []string{"file_asset"}
	case strings.Contains(pattern, "/api/v1/students/") && strings.Contains(pattern, "/exams/"):
		return []string{"student", "exam"}
	case strings.Contains(pattern, "/api/v1/students/"):
		return []string{"student"}
	case strings.Contains(pattern, "/api/v1/grades/"):
		return []string{"grade"}
	case strings.Contains(pattern, "/api/v1/classes/"):
		return []string{"school_class"}
	case strings.Contains(pattern, "/report-exports") || strings.Contains(pattern, "/score-release-exports"):
		return []string{"exam"}
	case strings.Contains(pattern, "/package-jobs"):
		return []string{"answer_sheet_print_batch"}
	default:
		return nil
	}
}

func requestForParameterPolicy(pattern string) *http.Request {
	fields := strings.Fields(pattern)
	path := fields[len(fields)-1]
	for _, parameter := range requestPatternParameters(pattern) {
		path = strings.ReplaceAll(path, "{"+parameter+"}", "fixture-"+parameter)
	}
	request := httptest.NewRequest(fields[0], path, nil)
	return request.WithContext(WithAccessScope(request.Context(), AccessScope{TenantID: "policy-tenant", ActorID: "policy-actor", TenantWide: true}))
}

func TestReviewedRequestParameterPoliciesMatchRegisteredHandlers(t *testing.T) {
	// 只对已审读资源族建立精确契约。其它路由文件被枚举用于发现同族的新入口，不计作审读完成。
	files, err := filepath.Glob("../server/routes_*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("find route registrations: %v", err)
	}
	seen := make(map[string]bool)
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || (requestPolicySelector(call.Fun) != "mux.Handle" && requestPolicySelector(call.Fun) != "mux.HandleFunc") || len(call.Args) != 2 {
				return true
			}
			pattern, literal := requestPolicyString(call.Args[0])
			if !literal || !reviewedRequestParameterFamily(pattern) || len(requestPatternParameters(pattern)) == 0 {
				return true
			}
			policy, declared := delegatedRequestParameterPolicies[pattern]
			if !declared || !requestParameterPolicyAllows(&http.Request{Pattern: pattern}) {
				t.Errorf("%s: every path parameter needs an exact authorization disposition", pattern)
				return false
			}
			if seen[pattern] {
				t.Errorf("%s: duplicate registration", pattern)
			}
			seen[pattern] = true
			guard, ok := call.Args[1].(*ast.CallExpr)
			guardName := "ctx.guards.requireExamManage"
			handlerArgument := 0
			firstArgument, handlerWrapper := "", ""
			if strings.Contains(pattern, "/api/v1/students/") {
				guardName = "ctx.guards.requireOrgManage"
				switch pattern {
				case "GET /api/v1/students/{studentId}/exams/{examId}/grade":
					guardName = "ctx.guards.requireStudentGradeAccess"
				case studentReportRoute:
					guardName = "ctx.guards.requireAuth"
					handlerWrapper = "http.HandlerFunc"
				case "DELETE /api/v1/students/{id}":
					guardName = "ctx.guards.requireRecentPermission"
					firstArgument, handlerArgument = "org:manage", 1
				}
			} else if strings.Contains(pattern, "/api/v1/grades/") || strings.Contains(pattern, "/api/v1/classes/") {
				guardName = "ctx.guards.requireOrgManage"
			} else if strings.Contains(pattern, "/api/v1/files/") {
				guardName = "ctx.guards.requireFileManage"
				if pattern == "GET /api/v1/files/{id}/download" {
					guardName = "ctx.guards.requireTaskScopedFileManage"
					firstArgument, handlerArgument = "id", 1
				}
			} else if strings.HasPrefix(pattern, "GET /api/v1/audit-log-exports/") {
				guardName = "ctx.guards.requireAuditExportAccess"
			} else if strings.Contains(pattern, "/report-exports") {
				guardName = "ctx.guards.requireReportExportRead"
				if strings.HasPrefix(pattern, "POST ") {
					guardName = "ctx.guards.requireReportExportSubmit"
				}
			} else if strings.Contains(pattern, "/score-release-exports") {
				guardName = "ctx.guards.requireFormalScoreExport"
				handlerWrapper = "http.HandlerFunc"
				if strings.HasPrefix(pattern, "POST ") {
					guardName = "ctx.guards.requireFormalScoreExportSubmit"
					handlerWrapper = ""
				}
			} else if strings.Contains(pattern, "/package-jobs") {
				guardName = "ctx.guards.requirePrintPackageJobRead"
				if strings.HasPrefix(pattern, "POST ") {
					guardName = "ctx.guards.requirePrintPackageJobSubmit"
				}
			}
			if !ok || requestPolicySelector(guard.Fun) != guardName || len(guard.Args) != handlerArgument+1 {
				t.Errorf("%s: parameter delegation must retain %s", pattern, guardName)
				return false
			}
			handler := guard.Args[handlerArgument]
			if handlerWrapper != "" {
				wrapper, ok := handler.(*ast.CallExpr)
				if !ok || requestPolicySelector(wrapper.Fun) != handlerWrapper || len(wrapper.Args) != 1 {
					t.Errorf("%s: expected handler wrapped by %s", pattern, handlerWrapper)
					return false
				}
				handler = wrapper.Args[0]
			}
			if requestPolicySelector(handler) != policy.handler {
				t.Errorf("%s: parameter delegation must retain %s", pattern, policy.handler)
			}
			if firstArgument != "" {
				if argument, literal := requestPolicyString(guard.Args[0]); !literal || argument != firstArgument {
					t.Errorf("%s: guard must use %s", pattern, firstArgument)
				}
			}
			return false
		})
	}
	for pattern := range delegatedRequestParameterPolicies {
		if !seen[pattern] {
			t.Errorf("%s: parameter disposition has no registered route", pattern)
		}
	}
}

func requestPolicySelector(expression ast.Expr) string {
	switch value := expression.(type) {
	case *ast.Ident:
		return value.Name
	case *ast.SelectorExpr:
		parent := requestPolicySelector(value.X)
		if parent != "" {
			return parent + "." + value.Sel.Name
		}
	}
	return ""
}

func requestPolicyString(expression ast.Expr) (string, bool) {
	literal, ok := expression.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	value, err := strconv.Unquote(literal.Value)
	return value, err == nil
}
