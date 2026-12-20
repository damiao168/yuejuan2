package apicontract

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

type legacyFileBinding struct{ permission, handler string }

var legacyFileWrites = map[registeredSourceRoute]legacyFileBinding{
	{http.MethodPost, "/api/v1/audit-logs/export"}:             {"audit:export", "ctx.modules.Identity.AuthHandler.ExportAudits"},
	{http.MethodPost, "/api/v1/exams/{examId}/reports/export"}: {"report:export", "ctx.modules.Release.ReportHandler.Export"},
}

func TestBinaryResponseRouteRegistrations(t *testing.T) {
	actual := readRegisteredRouteCalls(t)
	fileRoutes := openAPIFileResponseRoutes(readOpenAPIDocument(t))
	if !fileRoutes[registeredSourceRoute{http.MethodGet, "/api/v1/exams/{examId}/score-release-exports/{exportId}/download"}] {
		t.Error("formal score workbook must be covered by the binary response route gate")
	}
	// 两个历史 GET 的文件类型在契约中没有完整登记。已知的下载实现也不能借 JSON 声明重新挂到写入口。
	for _, route := range []registeredSourceRoute{
		{http.MethodGet, "/api/v1/files/{id}/download"},
		{http.MethodGet, "/api/v1/exams/{examId}/grades/export"},
	} {
		fileRoutes[route] = true
	}
	for _, err := range fileResponseRegistrationErrors(actual, fileRoutes, legacyFileWrites) {
		t.Error(err)
	}
}

func openAPIFileResponseRoutes(document map[string]any) map[registeredSourceRoute]bool {
	components, _ := document["components"].(map[string]any)
	componentResponses, _ := components["responses"].(map[string]any)
	paths := document["paths"].(map[string]any)
	files := make(map[registeredSourceRoute]bool)
	for path, value := range paths {
		operations := value.(map[string]any)
		for method, value := range operations {
			operation, _ := value.(map[string]any)
			responses, _ := operation["responses"].(map[string]any)
			for _, value := range responses {
				response, _ := value.(map[string]any)
				if ref, ok := response["$ref"].(string); ok {
					response, _ = componentResponses[strings.TrimPrefix(ref, "#/components/responses/")].(map[string]any)
				}
				content, _ := response["content"].(map[string]any)
				for media := range content {
					mimeType, _, _ := strings.Cut(media, ";")
					switch strings.ToLower(strings.TrimSpace(mimeType)) {
					case "text/csv", "application/pdf", "application/octet-stream", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
						files[registeredSourceRoute{strings.ToUpper(method), path}] = true
					}
				}
			}
		}
	}
	return files
}

func fileResponseRegistrationErrors(actual map[registeredSourceRoute]registeredRouteCall, fileRoutes map[registeredSourceRoute]bool, legacy map[registeredSourceRoute]legacyFileBinding) []error {
	var errs []error
	fileHandlers := make(map[string]bool)
	for route := range fileRoutes {
		registration, found := actual[route]
		if !found {
			errs = append(errs, fmt.Errorf("file response has no Go registration: %s %s", route.method, route.path))
			continue
		}
		if leaf := registeredHandlerLeaf(registration.handler); leaf != "" {
			fileHandlers[leaf] = true
		}
	}
	for route, registration := range actual {
		if !fileRoutes[route] && !fileHandlers[registeredHandlerLeaf(registration.handler)] {
			continue
		}
		// 通用中间件在读方法直接调用 handler。写方法可进入响应体缓冲，即使没有强制要求命令键。
		switch route.method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			continue
		}
		if _, ok := legacy[route]; !ok {
			errs = append(errs, fmt.Errorf("%s %s (%s) registers a direct file write; use a JSON command receipt and a separate binary read", route.method, route.path, registration.source))
		}
	}
	for route, binding := range legacy {
		// 兼容接口的现有回放契约只适用于原方法、路径、权限和处理器。
		if !fileRoutes[route] || !matchesLegacyFileBinding(actual[route].handler, binding) {
			errs = append(errs, fmt.Errorf("legacy file binding changed for %s %s; review replay compatibility before removing its exception", route.method, route.path))
		}
	}
	return errs
}

func registeredHandlerLeaf(handler ast.Expr) string {
	switch expr := handler.(type) {
	case *ast.CallExpr:
		if len(expr.Args) > 0 {
			return registeredHandlerLeaf(expr.Args[len(expr.Args)-1])
		}
	case *ast.ParenExpr:
		return registeredHandlerLeaf(expr.X)
	default:
		return routeRegistrationSelector(expr)
	}
	return ""
}

func matchesLegacyFileBinding(handler ast.Expr, binding legacyFileBinding) bool {
	call, ok := handler.(*ast.CallExpr)
	if !ok || routeRegistrationSelector(call.Fun) != "ctx.guards.requirePermission" || len(call.Args) != 2 {
		return false
	}
	permission, ok := call.Args[0].(*ast.BasicLit)
	if !ok || permission.Kind != token.STRING {
		return false
	}
	literal, err := strconv.Unquote(permission.Value)
	return err == nil && literal == binding.permission && routeRegistrationSelector(call.Args[1]) == binding.handler
}

func TestBinaryResponseRouteRegistrationRejectsWrappedWriteAliases(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			// 不给写入口登记二进制契约，验证复用下载处理器仍会触发门禁。普通 JSON 命令继续使用原幂等包装。
			source := "package sample; func register() {\n" +
				"mux.Handle(\"GET /export\", ctx.guards.requirePermission(\"export:read\", ctx.module.Download))\n" +
				"mux.Handle(\"HEAD /export\", idempotent(http.HandlerFunc(ctx.module.Download)))\n" +
				"mux.Handle(\"" + method + " /alias\", ctx.guards.requirePermission(\"export:write\", ctx.module.Download))\n" +
				"mux.Handle(\"" + method + " /receipt\", idempotent(http.HandlerFunc(ctx.module.Submit)))\n}"
			file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", source, 0)
			if err != nil {
				t.Fatal(err)
			}
			calls, err := registeredRouteCalls(file, "fixture.go")
			if err != nil {
				t.Fatal(err)
			}
			routes := make(map[registeredSourceRoute]registeredRouteCall)
			for _, call := range calls {
				routes[call.registeredSourceRoute] = call
			}
			errs := fileResponseRegistrationErrors(routes, map[registeredSourceRoute]bool{{http.MethodGet, "/export"}: true}, nil)
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), method+" /alias") {
				t.Fatalf("expected one error for wrapped write alias, got %v", errs)
			}
		})
	}
}
