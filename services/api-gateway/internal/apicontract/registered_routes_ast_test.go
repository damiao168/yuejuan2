package apicontract

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func readRegisteredRouteCalls(t *testing.T) map[registeredSourceRoute]registeredRouteCall {
	t.Helper()
	gatewayRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(gatewayRoot, "..", "..", "..")
	calls, err := collectRegisteredRouteCalls(root, gatewayRoot)
	if err != nil {
		t.Fatal(err)
	}
	actual := make(map[registeredSourceRoute]registeredRouteCall, len(calls))
	for _, call := range calls {
		actual[call.registeredSourceRoute] = call
	}
	return actual
}

func TestRouteCoverageMatchesRegisteredSourceAST(t *testing.T) {
	actual := readRegisteredRouteCalls(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "openapi", "route-coverage.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document routeCoverageDocument
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	for _, entry := range document.Routes {
		route := registeredSourceRoute{entry.Method, entry.Path}
		call, registered := actual[route]
		if !registered {
			t.Errorf("route coverage has no source registration: %s %s", entry.Method, entry.Path)
		} else if call.source != entry.Source {
			t.Errorf("%s %s source=%s, want %s", entry.Method, entry.Path, call.source, entry.Source)
		}
		delete(actual, route)
	}
	for route, call := range actual {
		t.Errorf("registered route is missing from coverage: %s %s (%s)", route.method, route.path, call.source)
	}
}

func TestGenericPathParametersUseResourceBoundaryGuards(t *testing.T) {
	// 这些装配守卫在调用业务入口前解析通用资源边界。仅认证身份、校验权限或核验 Worker 租约的入口须声明领域校验。
	boundaryGuards := map[string]bool{
		"requireAppealManage": true, "requireAppealRead": true, "requireAppealWork": true,
		"requireArbitrationManage": true, "requireArbitrationSubmit": true, "requireArbitrationWork": true, "requireAssessmentRead": true,
		"requireAuth": true, "requireCaptureManage": true, "requireDashboardRead": true, "requireEvidenceManage": true,
		"requireExamManage": true, "requireGradingAIPlanManage": true, "requireGradingManage": true,
		"requireOCRManage": true, "requireOrchestratorManage": true, "requireOriginalReviewImage": true,
		"requirePermission": true, "requirePrivateOpinionDraft": true, "requireQuestionAppealRead": true,
		"requireRecentPermission": true, "requireReportRead": true, "requireReviewManage": true,
		"requireReviewSubmit": true, "requireReviewWork": true, "requireRosterManage": true,
		"requireScoreManage": true, "requireSegmentEvidenceRead": true, "requireSegmentManage": true,
		// 批次入队沿用 requireAuth 的资源边界，重放前还要核验试改状态。顺序由生产路由回归测试覆盖。
		"requireSubjectiveBatchEnqueue": true,
		"requireStudentGradeAccess":     true, "requireSubmissionManage": true,
	}
	routes := readRegisteredRouteCalls(t)
	moduleSources := make(map[string]string)
	for route, registration := range routes {
		pkg := filepath.Base(filepath.Dir(registration.source))
		if pkg != "server" && auth.RouteNeedsResourceBoundary(route.method+" "+route.path) {
			moduleSources[pkg] = registration.source
		}
	}
	bindings := registeredModuleResourceGuards(t, boundaryGuards, moduleSources)
	for route, registration := range routes {
		if !auth.RouteNeedsResourceBoundary(route.method + " " + route.path) {
			continue
		}
		call, ok := ast.Unparen(registration.handler).(*ast.CallExpr)
		if ok {
			pkg := filepath.Base(filepath.Dir(registration.source))
			if isResourceGuard(call.Fun, boundaryGuards) || slices.Contains(bindings[pkg], routeRegistrationSelector(ast.Unparen(call.Fun))) {
				continue
			}
		}
		t.Errorf("%s: %s %s needs a resource boundary guard or an exact delegation", registration.source, route.method, route.path)
	}
}

func registeredModuleResourceGuards(t *testing.T, boundaryGuards map[string]bool, moduleSources map[string]string) map[string][]string {
	t.Helper()
	// 领域包接收守卫参数。按生产装配的实参核对绑定，参数名本身不代表已经检查作用域。
	files, err := filepath.Glob(filepath.Join("..", "server", "routes_*.go"))
	if err != nil {
		t.Fatal(err)
	}
	bindings := make(map[string][]string)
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
			if !ok {
				return true
			}
			pkg, registrant := strings.CutSuffix(routeRegistrationSelector(ast.Unparen(call.Fun)), ".RegisterRoutes")
			if !registrant || moduleSources[pkg] == "" {
				return true
			}
			if _, duplicate := bindings[pkg]; duplicate {
				t.Fatalf("%s: resource guard bindings require one production registration", pkg)
			}
			bindings[pkg] = moduleResourceGuardArguments(t, moduleSources[pkg], call.Args, boundaryGuards)
			return false
		})
	}
	return bindings
}

func moduleResourceGuardArguments(t *testing.T, source string, args []ast.Expr, boundaryGuards map[string]bool) []string {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", source)
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range file.Decls {
		registration, ok := entry.(*ast.FuncDecl)
		if !ok || registration.Name.Name != "RegisterRoutes" {
			continue
		}
		var names []string
		for _, parameter := range registration.Type.Params.List {
			for _, name := range parameter.Names {
				names = append(names, name.Name)
			}
		}
		if len(names) != len(args) {
			t.Fatalf("%s: route guard argument count changed", source)
		}
		var guards []string
		for i, argument := range args {
			if isResourceGuard(argument, boundaryGuards) {
				guards = append(guards, names[i])
			}
			if fields, ok := ast.Unparen(argument).(*ast.CompositeLit); ok {
				for _, element := range fields.Elts {
					if field, ok := element.(*ast.KeyValueExpr); ok && isResourceGuard(field.Value, boundaryGuards) {
						guards = append(guards, names[i]+"."+routeRegistrationSelector(field.Key))
					}
				}
			}
		}
		return guards
	}
	t.Fatalf("%s: RegisterRoutes not found", path)
	return nil
}

func isResourceGuard(expression ast.Expr, boundaryGuards map[string]bool) bool {
	switch value := ast.Unparen(expression).(type) {
	case *ast.SelectorExpr:
		guard, direct := strings.CutPrefix(routeRegistrationSelector(value), "ctx.guards.")
		return direct && boundaryGuards[guard]
	case *ast.Ident:
		if value.Obj != nil {
			// 当前装配只用局部变量保存守卫函数。遇到其他写法时由测试报告未核实的绑定。
			if assign, ok := value.Obj.Decl.(*ast.AssignStmt); ok && len(assign.Rhs) == 1 {
				if guard, ok := ast.Unparen(assign.Rhs[0]).(*ast.FuncLit); ok {
					return isResourceGuard(guard, boundaryGuards)
				}
			}
		}
	case *ast.FuncLit:
		if len(value.Body.List) == 1 {
			if result, ok := value.Body.List[0].(*ast.ReturnStmt); ok && len(result.Results) == 1 {
				if call, ok := ast.Unparen(result.Results[0]).(*ast.CallExpr); ok {
					return isResourceGuard(call.Fun, boundaryGuards)
				}
			}
		}
	}
	return false
}

func TestRegisteredRouteASTReadsCallsAndIgnoresCommentText(t *testing.T) {
	source := "package sample\nfunc register() {\n" +
		"// mux.HandleFunc(\"GET /comment\", handler)\n" +
		"_ = \"mux.Handle(\\\"GET /string\\\", handler)\"\n" +
		"arbitraryReceiver.HandleFunc(\n\"GET /live\", handler)\n" +
		"(metricsMux.Handle)((`POST /callback`), handler)\n}"
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", source, 0)
	if err != nil {
		t.Fatal(err)
	}
	routes, err := registeredRouteCalls(file, "fixture.go")
	if err != nil || len(routes) != 2 || routes[0].registeredSourceRoute != (registeredSourceRoute{"GET", "/live"}) || routes[1].registeredSourceRoute != (registeredSourceRoute{"POST", "/callback"}) {
		t.Fatalf("AST route inventory=%v, error=%v", routes, err)
	}
}

func TestRegisteredRouteASTRejectsUnresolvedPatternsAndLimitsFallback(t *testing.T) {
	for _, input := range []string{"routePattern", `"/business"`, `"/"`} {
		file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", "package sample; func register() { mux.HandleFunc("+input+", handler) }", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := registeredRouteCalls(file, "fixture.go"); err == nil {
			t.Fatalf("unresolved route pattern accepted: %s", input)
		}
	}
	file, err := parser.ParseFile(token.NewFileSet(), "server.go", `package server; func register() { mux.HandleFunc("/", ctx.system.NotFound) }`, 0)
	if err != nil {
		t.Fatal(err)
	}
	routes, err := registeredRouteCalls(file, "services/api-gateway/internal/server/server.go")
	if err != nil || len(routes) != 0 {
		t.Fatalf("NotFound fallback must be excluded exactly: routes=%v error=%v", routes, err)
	}
}
