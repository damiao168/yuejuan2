package apicontract

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
)

type registeredSourceRoute struct{ method, path string }

type registeredRouteCall struct {
	registeredSourceRoute
	source  string
	handler ast.Expr
}

// WriteRouteInventory 将生产路由的 method、path 和源文件交给 OpenAPI 产物生成器。
// 生成器和 Go 契约检查共用注册枚举，避免新写法只被一端识别。
func WriteRouteInventory(w io.Writer, root, gatewayRoot string) error {
	calls, err := collectRegisteredRouteCalls(root, gatewayRoot)
	if err != nil {
		return err
	}
	type entry struct {
		Method string `json:"method"`
		Path   string `json:"path"`
		Source string `json:"source"`
	}
	routes := make([]entry, 0, len(calls))
	for _, call := range calls {
		routes = append(routes, entry{Method: call.method, Path: call.path, Source: call.source})
	}
	return json.NewEncoder(w).Encode(routes)
}

func collectRegisteredRouteCalls(root, gatewayRoot string) ([]registeredRouteCall, error) {
	var calls []registeredRouteCall
	sources := make(map[registeredSourceRoute]string)
	err := filepath.WalkDir(gatewayRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.Type().IsRegular() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		routes, err := registeredRouteCalls(file, filepath.ToSlash(relative))
		if err != nil {
			return err
		}
		for _, route := range routes {
			if source, duplicate := sources[route.registeredSourceRoute]; duplicate {
				return fmt.Errorf("duplicate registered routes: %s %s in %s and %s", route.method, route.path, source, route.source)
			}
			sources[route.registeredSourceRoute] = route.source
			calls = append(calls, route)
		}
		return nil
	})
	return calls, err
}

func registeredRouteCalls(file *ast.File, source string) ([]registeredRouteCall, error) {
	var routes []registeredRouteCall
	var inspectionErr error
	ast.Inspect(file, func(node ast.Node) bool {
		if inspectionErr != nil {
			return false
		}
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		method, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok || (method.Sel.Name != "Handle" && method.Sel.Name != "HandleFunc") {
			return true
		}
		// 扫描器按调用语法识别网关路由。遇到无法提取方法和路径的注册时中止，避免生成不完整的清单。
		if len(call.Args) != 2 {
			inspectionErr = fmt.Errorf("%s: route registration must have two arguments", source)
			return false
		}
		literal, ok := ast.Unparen(call.Args[0]).(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			inspectionErr = fmt.Errorf("%s: dynamic route pattern requires explicit collector support", source)
			return false
		}
		pattern, err := strconv.Unquote(literal.Value)
		if err != nil {
			inspectionErr = err
			return false
		}
		// 无方法的根路径只分发 NotFound。其它无方法注册必须单独明确契约。
		if pattern == "/" && source == "services/api-gateway/internal/server/server.go" && method.Sel.Name == "HandleFunc" && routeRegistrationSelector(call.Args[1]) == "ctx.system.NotFound" {
			return false
		}
		fields := strings.Fields(pattern)
		if len(fields) != 2 || !strings.HasPrefix(fields[1], "/") || !strings.Contains(" GET POST PUT PATCH DELETE HEAD OPTIONS ", " "+fields[0]+" ") {
			inspectionErr = fmt.Errorf("%s: route pattern needs an explicit supported HTTP method: %q", source, pattern)
			return false
		}
		routes = append(routes, registeredRouteCall{registeredSourceRoute{fields[0], fields[1]}, source, call.Args[1]})
		return true
	})
	return routes, inspectionErr
}

func routeRegistrationSelector(expression ast.Expr) string {
	switch value := expression.(type) {
	case *ast.Ident:
		return value.Name
	case *ast.SelectorExpr:
		if parent := routeRegistrationSelector(value.X); parent != "" {
			return parent + "." + value.Sel.Name
		}
	}
	return ""
}
