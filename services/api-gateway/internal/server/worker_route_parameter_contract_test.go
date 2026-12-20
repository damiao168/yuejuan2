package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type workerRouteParameterRule struct {
	parameters []string
	guard      string
	delegate   string
	binding    string
	reason     string
}

func TestWorkerRouteParametersKeepExplicitCapabilityChecks(t *testing.T) {
	// 这里只记录已审读的内部路由。通用对象边界跳过 internal 路径，因此每个变量必须保留具体的租约或签名校验。
	// 新增参数化路由必须补充独立规则；不能用 internal 前缀或资源名称相同代替授权依据。
	const sourceReason = "路径 ID 必须等于持久任务的 SourceID，且 SourceType 与当前来源一致"
	const taskReason = "路径 taskId 必须等于已验证的租约任务 ID"
	const payloadReason = "答题段 ID 必须来自当前租约任务 payload 的 answer_segment_id"
	const receiptReason = "签名同时绑定 tenant、runId 和 permitId，查询还核对同一许可的持久凭据"
	const fileReason = "fileId 必须来自当前租约任务的文件清单，票据签发前还需核对文件自身的数据作用域"
	const uploadReason = "图像质量运行来自当前任务，fileId 由提交事务绑定租户、任务和尝试次数"
	const decodeIntentReason = "fileId 绑定当前解码任务，处理器用同一租约和尝试读取并验证 intentId"
	const registrationIntentReason = "runId 绑定当前配准任务，处理器用同一租约和尝试读取并验证 intentId"
	rules := map[string]workerRouteParameterRule{
		"POST /api/v1/internal/subjective-grading/runs/{runId}/material-permits/{permitId}/record": {[]string{"runId", "permitId"}, "", "signed_material_permit", "", receiptReason},
		"POST /api/v1/internal/image-quality/runs/{runId}/normalized-assets":                       {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "image_quality_run", sourceReason},
		"POST /api/v1/internal/image-quality/runs/{runId}/result":                                  {[]string{"runId"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "image_quality_run", sourceReason},
		"POST /api/v1/internal/worker/files/{fileId}/download-ticket":                              {[]string{"fileId"}, "requireWorkerDownloadTicket", "worker_file", "", fileReason},
		"POST /api/v1/internal/worker/files/{fileId}/commit":                                       {[]string{"fileId"}, "requireWorkerExecute", "worker_upload", "", uploadReason},
		"GET /api/v1/internal/worker/tasks/{taskId}":                                               {[]string{"taskId"}, "requireWorkerRead", "withWorkerTaskScope", "", taskReason},
		"POST /api/v1/internal/worker/tasks/{taskId}/heartbeat":                                    {[]string{"taskId"}, "requireWorkerExecute", "withWorkerTaskScope", "", taskReason},
		workerOCRVisionRoute: {[]string{"taskId"}, "requireWorkerCallback", "withWorkerTaskScope", "", taskReason},
		"POST /api/v1/internal/worker/tasks/{taskId}/complete":                                  {[]string{"taskId"}, "requireWorkerCompletion", "withWorkerTaskCompletionScope", "", taskReason},
		"POST /api/v1/internal/worker/tasks/{taskId}/fail":                                      {[]string{"taskId"}, "requireWorkerExecute", "withWorkerTaskScope", "", taskReason},
		"POST /api/v1/internal/worker/tasks/{taskId}/failure":                                   {[]string{"taskId"}, "requireWorkerExecute", "withWorkerTaskScope", "", taskReason},
		"POST /api/v1/internal/worker/tasks/{taskId}/cancel":                                    {[]string{"taskId"}, "requireWorkerExecute", "withWorkerTaskScope", "", taskReason},
		"POST /api/v1/internal/worker/tasks/{taskId}/requeue":                                   {[]string{"taskId"}, "requireWorkerExecute", "withWorkerTaskScope", "", taskReason},
		"POST /api/v1/internal/paper-imports/{id}/decode-result":                                {[]string{"id"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "paper_import_job", sourceReason},
		"POST /api/v1/internal/paper-imports/{id}/ocr-result":                                   {[]string{"id"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "paper_import_job", sourceReason},
		"POST /api/v1/internal/paper-imports/{id}/formula-result":                               {[]string{"id"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "paper_import_job", sourceReason},
		"POST /api/v1/internal/paper-imports/{id}/failure":                                      {[]string{"id"}, "requireWorkerCallback", "withWorkerTaskSource", "paper_import_job", sourceReason},
		"POST /api/v1/internal/capture/files/{fileId}/upload-intents":                           {[]string{"fileId"}, "requireWorkerExecute", "withWorkerTaskSource", "capture_file", sourceReason},
		"POST /api/v1/internal/capture/files/{fileId}/upload-intents/{intentId}/commit":         {[]string{"fileId", "intentId"}, "requireWorkerExecute", "capture_decode_upload_commit", "capture_file", decodeIntentReason},
		"POST /api/v1/internal/capture/files/{fileId}/result":                                   {[]string{"fileId"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "capture_file", sourceReason},
		"POST /api/v1/internal/capture/files/{fileId}/fail":                                     {[]string{"fileId"}, "requireWorkerExecute", "withWorkerTaskSource", "capture_file", sourceReason},
		"POST /api/v1/internal/capture/files/{fileId}/failure":                                  {[]string{"fileId"}, "requireWorkerExecute", "withWorkerTaskSource", "capture_file", sourceReason},
		"POST /api/v1/internal/page-registration-runs/{runId}/upload-intents":                   {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "page_registration_run", sourceReason},
		"POST /api/v1/internal/page-registration-runs/{runId}/upload-intents/{intentId}/commit": {[]string{"runId", "intentId"}, "requireWorkerExecute", "registration_upload_commit", "page_registration_run", registrationIntentReason},
		"POST /api/v1/internal/page-registration-runs/{runId}/result":                           {[]string{"runId"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "page_registration_run", sourceReason},
		"POST /api/v1/internal/page-registration-runs/{runId}/fail":                             {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "page_registration_run", sourceReason},
		"POST /api/v1/internal/page-registration-runs/{runId}/failure":                          {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "page_registration_run", sourceReason},
		"POST /api/v1/internal/page-template-match-runs/{runId}/result":                         {[]string{"runId"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "page_template_match_run", sourceReason},
		"POST /api/v1/internal/page-template-match-runs/{runId}/fail":                           {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "page_template_match_run", sourceReason},
		"POST /api/v1/internal/page-template-match-runs/{runId}/failure":                        {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "page_template_match_run", sourceReason},
		"POST /api/v1/internal/page-registration-corrections/{id}/result":                       {[]string{"id"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "page_registration_correction", sourceReason},
		"POST /api/v1/internal/page-registration-corrections/{id}/failure":                      {[]string{"id"}, "requireWorkerExecute", "withWorkerTaskSource", "page_registration_correction", sourceReason},
		"GET /api/v1/internal/answer-segments/{id}/image":                                       {[]string{"id"}, "requireWorkerExecute", "withWorkerTaskPayload", "answer_segment_id", payloadReason},
		"POST /api/v1/internal/omr-runs/{runId}/result":                                         {[]string{"runId"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "omr_run", sourceReason},
		"POST /api/v1/internal/omr-runs/{runId}/failure":                                        {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "omr_run", sourceReason},
		"POST /api/v1/internal/subjective-grading/runs/{runId}/result":                          {[]string{"runId"}, "requireWorkerCompletion", "withWorkerTaskReceiptSource", "subjective_grading_run", sourceReason},
		"POST /api/v1/internal/subjective-grading/runs/{runId}/failure":                         {[]string{"runId"}, "requireWorkerExecute", "withWorkerTaskSource", "subjective_grading_run", sourceReason},
	}
	file, err := parser.ParseFile(token.NewFileSet(), "routes_worker.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var register *ast.FuncDecl
	for _, declaration := range file.Decls {
		if function, ok := declaration.(*ast.FuncDecl); ok && function.Name.Name == "registerWorkerRoutes" {
			register = function
		}
	}
	if register == nil {
		t.Fatal("registerWorkerRoutes is missing")
	}
	ast.Inspect(register.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || (workerParameterSelector(call.Fun) != "mux.Handle" && workerParameterSelector(call.Fun) != "mux.HandleFunc") {
			return true
		}
		if len(call.Args) != 2 {
			t.Error("worker route registration must have a literal pattern and one handler")
			return false
		}
		pattern, literal := workerParameterString(call.Args[0])
		if !literal {
			t.Error("worker route pattern must remain a literal for parameter review")
			return false
		}
		parameters := workerParameterNames(pattern)
		if len(parameters) == 0 {
			return false
		}
		rule, declared := rules[pattern]
		if !declared {
			t.Errorf("%s: parameter authorization is undeclared", pattern)
			return false
		}
		if seen[pattern] {
			t.Errorf("%s: duplicate route declaration", pattern)
		}
		seen[pattern] = true
		if !reflect.DeepEqual(parameters, rule.parameters) || rule.reason == "" {
			t.Errorf("%s: parameter declaration or authorization reason is incomplete", pattern)
		}
		if !workerParameterGuardMatches(call.Args[1], rule) {
			t.Errorf("%s: delegated authorization changed: %s", pattern, rule.reason)
		}
		return false
	})
	for pattern := range rules {
		if !seen[pattern] {
			t.Errorf("%s: declared parameter authorization has no registered route", pattern)
		}
	}
}

func workerParameterGuardMatches(expression ast.Expr, rule workerRouteParameterRule) bool {
	if rule.delegate == "signed_material_permit" {
		return workerParameterSelector(expression) == "ctx.modules.Grading.MaterialReceipts.Callback"
	}
	outer, ok := expression.(*ast.CallExpr)
	if !ok || workerParameterSelector(outer.Fun) != "ctx.guards."+rule.guard {
		return false
	}
	if rule.delegate == "worker_file" {
		return len(outer.Args) == 2 && len(rule.parameters) == 1 && workerParameterStringEquals(outer.Args[0], rule.parameters[0]) &&
			workerParameterSelector(outer.Args[1]) == "ctx.modules.Exam.FileHandler.IssueWorkerDownloadTicket"
	}
	if len(outer.Args) != 1 {
		return false
	}
	inner, ok := outer.Args[0].(*ast.CallExpr)
	if rule.delegate == "worker_upload" {
		return ok && workerParameterSelector(inner.Fun) == "ctx.guards.withWorkerTaskScope" &&
			len(inner.Args) == 1 && workerParameterSelector(inner.Args[0]) == "ctx.modules.Capture.ImageQualityHandler.CommitNormalizedUpload"
	}
	if rule.delegate == "capture_decode_upload_commit" || rule.delegate == "registration_upload_commit" {
		handler := "CommitDecodeUpload"
		if rule.delegate == "registration_upload_commit" {
			handler = "CommitRegistrationUpload"
		}
		return ok && workerParameterSelector(inner.Fun) == "ctx.guards.withWorkerTaskSource" &&
			len(inner.Args) == 3 && len(rule.parameters) == 2 && workerParameterStringEquals(inner.Args[0], rule.binding) &&
			workerParameterStringEquals(inner.Args[1], rule.parameters[0]) &&
			workerParameterSelector(inner.Args[2]) == "ctx.modules.Capture.CaptureHandler."+handler
	}
	if !ok || workerParameterSelector(inner.Fun) != "ctx.guards."+rule.delegate {
		return false
	}
	switch rule.delegate {
	case "withWorkerTaskScope", "withWorkerTaskCompletionScope":
		return len(inner.Args) == 1 && len(rule.parameters) == 1 && rule.parameters[0] == "taskId"
	case "withWorkerTaskSource", "withWorkerTaskCompletionSource", "withWorkerTaskReceiptSource":
		return len(inner.Args) == 3 && len(rule.parameters) == 1 && workerParameterStringEquals(inner.Args[0], rule.binding) && workerParameterStringEquals(inner.Args[1], rule.parameters[0])
	case "withWorkerTaskPayload":
		return len(inner.Args) == 3 && len(rule.parameters) == 1 && workerParameterStringEquals(inner.Args[0], rule.parameters[0]) && workerParameterStringEquals(inner.Args[1], rule.binding)
	default:
		return false
	}
}

func workerParameterSelector(expression ast.Expr) string {
	switch value := expression.(type) {
	case *ast.Ident:
		return value.Name
	case *ast.SelectorExpr:
		parent := workerParameterSelector(value.X)
		if parent != "" {
			return parent + "." + value.Sel.Name
		}
	}
	return ""
}

func workerParameterString(expression ast.Expr) (string, bool) {
	literal, ok := expression.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	value, err := strconv.Unquote(literal.Value)
	return value, err == nil
}

func workerParameterStringEquals(expression ast.Expr, expected string) bool {
	value, ok := workerParameterString(expression)
	return ok && value == expected
}

func workerParameterNames(pattern string) []string {
	var parameters []string
	for _, part := range strings.Split(pattern, "/") {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			parameters = append(parameters, strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(part, "{"), "}"), "..."))
		}
	}
	return parameters
}
