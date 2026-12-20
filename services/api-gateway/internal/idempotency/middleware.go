package idempotency

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

const Header = "Idempotency-Key"

const maxPersistedCommandBodyBytes = 2 * 1024 * 1024

var keyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

const workerFailureRoute = "POST /api/v1/internal/worker/tasks/{taskId}/failure"
const legacyWorkerFailureRoute = "POST /api/v1/internal/worker/tasks/{taskId}/fail"
const fileUploadRoute = "POST /api/v1/files"
const examReportExportRoute = "POST /api/v1/exams/{examId}/reports/export"
const prepareCaptureDecodeUploadRoute = "POST /api/v1/internal/capture/files/{fileId}/upload-intents"
const commitCaptureDecodeUploadRoute = "POST /api/v1/internal/capture/files/{fileId}/upload-intents/{intentId}/commit"
const prepareRegistrationUploadRoute = "POST /api/v1/internal/page-registration-runs/{runId}/upload-intents"
const commitRegistrationUploadRoute = "POST /api/v1/internal/page-registration-runs/{runId}/upload-intents/{intentId}/commit"

var protectedRoutes = map[string]bool{
	"POST /api/v1/exams":                                        true,
	"POST /api/v1/exam-sessions":                                true,
	"POST /api/v1/exams/{examId}/paper-imports":                 true,
	"POST /api/v1/paper-imports/{id}/sources":                   true,
	"PUT /api/v1/paper-imports/{id}/sources":                    true,
	"POST /api/v1/paper-imports/{id}/cancel":                    true,
	"POST /api/v1/exams/{examId}/capture-batches":               true,
	"POST /api/v1/capture-batches/{id}/files":                   true,
	"POST /api/v1/capture-batches/{id}/process":                 true,
	"POST /api/v1/exams/{examId}/submissions":                   true,
	"POST /api/v1/submissions/{id}/ocr-tasks":                   true,
	"POST /api/v1/exams/{examId}/scoring-runs":                  true,
	"POST /api/v1/subjective-grading-batches":                   true,
	"POST /api/v1/subjective-grading-batches/{batchId}/enqueue": true,
	"POST /api/v1/review-tasks":                                 true,
	"POST /api/v1/review-tasks/next":                            true,
	"POST /api/v1/review-tasks/{id}/submit":                     true,
	"POST /api/v1/arbitration-tasks":                            true,
	"POST /api/v1/arbitration-tasks/{id}/submit":                true,
	"POST /api/v1/exams/{examId}/confirm-grades":                true,
	"POST /api/v1/exams/{examId}/publish":                       true,
	"POST /api/v1/appeals":                                      true,
	"POST /api/v1/appeals/{id}/recommendation":                  true,
	"POST /api/v1/answer-sheet-templates/{id}/student-barcodes": true,
	"POST /api/v1/answer-sheet-print-sheets/{id}/reprint":       true,
	"POST /api/v1/internal/worker/tasks/{taskId}/complete":      true,
	legacyWorkerFailureRoute:                                    true,
	examReportExportRoute:                                       true,
	fileUploadRoute:                                             true,
}

var recoverableRoutes = map[string]bool{
	// 白名单中的每条路由都有持久业务身份、请求指纹、结果与恢复关系，以及并发重放测试；不要将白名单扩展到所有受保护路由。
	"POST /api/v1/exam-sessions":                                true,
	"POST /api/v1/exams/{examId}/capture-batches":               true,
	"POST /api/v1/exams/{examId}/scoring-runs":                  true,
	"POST /api/v1/subjective-grading-batches":                   true,
	"POST /api/v1/subjective-grading-batches/{batchId}/enqueue": true,
	"POST /api/v1/review-tasks/{id}/submit":                     true,
	"POST /api/v1/arbitration-tasks/{id}/submit":                true,
	"POST /api/v1/exams/{examId}/confirm-grades":                true,
	"POST /api/v1/exams/{examId}/publish":                       true,
	examReportExportRoute:                                       true,
}

type Options struct {
	Enforce           bool
	ResourceHashV2    bool
	TTL               time.Duration
	ProcessingTimeout time.Duration
	MaxResponseBytes  int
	// 已匹配的完成回执仍要核验当前业务授权。响应正文只供核对，拒绝时由回调写入错误。
	AuthorizeReplay func(http.ResponseWriter, *http.Request, int, []byte) bool
}

func Middleware(store Store, options Options) func(http.Handler) http.Handler {
	if options.TTL <= 0 {
		options.TTL = 24 * time.Hour
	}
	if options.MaxResponseBytes <= 0 {
		options.MaxResponseBytes = 2 * 1024 * 1024
	}
	if options.ProcessingTimeout <= 0 {
		options.ProcessingTimeout = commandreceipt.TransportProcessingTimeout
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serveIdempotentRequest(w, r, store, options, next)
		})
	}
}

func serveIdempotentRequest(w http.ResponseWriter, r *http.Request, store Store, options Options, next http.Handler) {
	// 收据只用于命令重试；读取请求必须按当前权限与作用域重新生成结果。
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		next.ServeHTTP(w, r)
		return
	}
	route := r.Pattern
	// 上传意图按当前任务和尝试重放。通用收据位于租约校验外层，不能保存签名 URL 或绕过当前租约。
	if route == prepareCaptureDecodeUploadRoute || route == commitCaptureDecodeUploadRoute {
		next.ServeHTTP(w, r)
		return
	}
	if route == prepareRegistrationUploadRoute || route == commitRegistrationUploadRoute {
		// 配准意图由所属任务租约重放，通用键不能在任务校验前短路。
		next.ServeHTTP(w, r)
		return
	}
	if route == workerFailureRoute {
		// 通用失败命令的两个入口共享已部署的收据身份，旧请求的重试不必再次执行。
		route = legacyWorkerFailureRoute
	}
	key := strings.TrimSpace(r.Header.Get(Header))
	protected := protectedRoutes[route]
	user, ok := auth.UserFromContext(r.Context())
	target, gradeID, scopedSubmission := auth.TaskSubmissionBoundaryFromContext(r.Context(), user, r.PathValue("id"))
	if gradeID != "" && key == "" {
		writeReplayUnavailable(w, r)
		return
	}
	if key == "" && (!options.Enforce || !protected) {
		next.ServeHTTP(w, r)
		return
	}
	if !validMiddlewareKey(w, r, key) {
		return
	}
	if !ok || user.TenantID == "" || user.ID == "" {
		httpx.Error(w, r, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	hash, requestBody, cleanup, err := prepareRequestHash(r, route, recoverableRoutes[route])
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpx.Error(w, r, http.StatusRequestEntityTooLarge, "request_body_too_large", "request body is too large")
			return
		}
		httpx.Error(w, r, http.StatusBadRequest, "request_body_invalid", "request body could not be read")
		return
	}
	if cleanup != nil {
		defer cleanup()
	}
	var accessScope *auth.AccessScope
	if scope, ok := auth.AccessScopeFromContext(r.Context()); ok {
		accessScope = &scope
	}
	var authorizedHash string
	var matchesCompatibleHash func(string) (bool, error)
	if scopedSubmission {
		authorizedHash, matchesCompatibleHash, err = taskSubmissionRequestHashes(hash, user, accessScope, target, gradeID != "", options.ResourceHashV2)
	} else if kind, param := resourceCommandTarget(route); kind != "" {
		id := strings.TrimSpace(r.PathValue(param))
		if boundary, verified := auth.AuthorizedResourceBoundaryFromContext(r.Context(), user, kind, id); verified {
			authorizedHash, matchesCompatibleHash, err = resourceCommandRequestHashes(hash, user, accessScope, boundary, options.ResourceHashV2)
		} else if options.ResourceHashV2 {
			writeReplayUnavailable(w, r)
			return
		} else {
			authorizedHash, err = authorizedRequestHash(hash, user, accessScope)
		}
	} else {
		authorizedHash, err = authorizedRequestHash(hash, user, accessScope)
	}
	if err != nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "idempotency_unavailable", "safe request retry is temporarily unavailable")
		return
	}
	now := time.Now().UTC()
	input := BeginInput{
		TenantID: user.TenantID, ActorID: user.ID, Method: r.Method, Route: route, Key: key,
		RequestHash: authorizedHash, RequestBody: requestBody, ExpiresAt: now.Add(options.TTL), AllowTakeover: recoverableRoutes[route],
		StaleBefore: now.Add(-options.ProcessingTimeout),
		replayOnly:  gradeID != "", matchesCompatibleRequestHash: matchesCompatibleHash,
	}
	record, execute, err := store.Begin(r.Context(), input)
	if err != nil {
		switch err {
		case ErrKeyConflict:
			httpx.Error(w, r, http.StatusConflict, "idempotency_key_reused_with_different_request", "Idempotency-Key was already used for another request")
		case ErrInProgress:
			w.Header().Set("Retry-After", "2")
			httpx.Error(w, r, http.StatusConflict, "operation_in_progress", "the operation is still processing")
		case errReplayUnavailable:
			writeReplayUnavailable(w, r)
		default:
			httpx.Error(w, r, http.StatusServiceUnavailable, "idempotency_unavailable", "safe request retry is temporarily unavailable")
		}
		return
	}
	if input.replayOnly && execute {
		writeReplayUnavailable(w, r)
		return
	}
	if !execute {
		if input.replayOnly || (scopedSubmission && record.ResponseStatus == http.StatusCreated) {
			if gradeID == "" {
				gradeID, err = auth.CurrentTaskSubmissionGradeID(r.Context(), user, target.ResourceID)
				if err != nil {
					httpx.Error(w, r, http.StatusInternalServerError, "resource_scope_lookup_failed", "failed to resolve resource data scope")
					return
				}
			}
			if !matchesTaskSubmissionReceipt(record, target, gradeID) {
				writeReplayUnavailable(w, r)
				return
			}
		}
		if options.AuthorizeReplay != nil && !options.AuthorizeReplay(w, r, record.ResponseStatus, record.ResponseBody) {
			return
		}
		writeReplay(w, record)
		return
	}
	executeIdempotentRequest(w, r, store, options, next, input.WithReservation(record))
}

// 权限或组织范围变化后，旧命令键应冲突，不能重放旧数据或以新范围再次执行同一命令。
// 不绑定会话令牌，因此相同授权下重新登录仍可恢复已经完成的命令。
func authorizedRequestHash(requestHash string, user auth.User, accessScope *auth.AccessScope) (string, error) {
	roles := slices.Clone(user.Roles)
	permissions := slices.Clone(user.Permissions)
	slices.Sort(roles)
	slices.Sort(permissions)
	mode := ""
	if accessScope != nil {
		mode = accessScope.QueryMode()
		accessScope = canonicalAccessScope(*accessScope)
	}
	grant, err := json.Marshal(struct {
		Roles             []string
		Permissions       []string
		DataScope         map[string]any
		OrganizationScope *auth.OrganizationScope
		// 分派关系可在 RBAC 声明不变时改变；派生的考试、提交边界也参与收据失效。
		AccessScope *auth.AccessScope
		// schoolWide 是私有字段，JSON 不包含它；集合模式必须单独绑定，避免学校投影相同而授权不同。
		AccessScopeQueryMode string
	}{roles, permissions, user.DataScope, user.OrganizationScope, accessScope, mode})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(append([]byte("authorized-command-v1\n"+requestHash+"\n"), grant...))
	return hex.EncodeToString(digest[:]), nil
}

// 派生 ID 表示集合，数据库返回顺序变化不应使同一授权的收据失效；只整理副本，不改请求上下文。
func canonicalAccessScope(scope auth.AccessScope) *auth.AccessScope {
	scope.SchoolIDs = canonicalScopeIDs(scope.SchoolIDs)
	scope.GradeIDs = canonicalScopeIDs(scope.GradeIDs)
	scope.ClassIDs = canonicalScopeIDs(scope.ClassIDs)
	scope.ExamIDs = canonicalScopeIDs(scope.ExamIDs)
	scope.SubmissionIDs = canonicalScopeIDs(scope.SubmissionIDs)
	scope.FileIDs = canonicalScopeIDs(scope.FileIDs)
	scope.ReviewTaskIDs = canonicalScopeIDs(scope.ReviewTaskIDs)
	scope.ArbitrationTaskIDs = canonicalScopeIDs(scope.ArbitrationTaskIDs)
	return &scope
}

func canonicalScopeIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	copy := slices.Clone(ids)
	slices.Sort(copy)
	return slices.Compact(copy)
}

func validMiddlewareKey(w http.ResponseWriter, r *http.Request, key string) bool {
	if key == "" {
		httpx.Error(w, r, http.StatusBadRequest, "idempotency_key_required", "this operation requires an Idempotency-Key")
		return false
	}
	if !keyPattern.MatchString(key) {
		httpx.Error(w, r, http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key format is invalid")
		return false
	}
	return true
}

func executeIdempotentRequest(w http.ResponseWriter, r *http.Request, store Store, options Options, next http.Handler, input BeginInput) {
	captured := newBufferedResponse(w, options.MaxResponseBytes)
	next.ServeHTTP(captured, r)
	if retryableStatus(captured.status) {
		// 暂时失败和补充认证不消耗命令键，让客户端完成前置条件后仍能原样重试。
		_ = store.Abort(r.Context(), input)
		if captured.err != nil {
			// 超限的错误内容不能落盘。保留重试状态和等待提示，让客户端仍按原条件重试。
			if retryAfter := captured.Header().Get("Retry-After"); retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			httpx.Error(w, r, captured.status, "idempotency_response_unavailable", "operation response exceeded the safe buffer limit")
			return
		}
		captured.send()
		return
	}
	if captured.err != nil {
		// 业务已可能提交。保留预留记录，避免客户端立即用同一键执行第二次。
		httpx.Error(w, r, http.StatusInternalServerError, "idempotency_response_too_large", "operation response exceeded the safe replay limit")
		return
	}
	headers := replayHeaders(input.Route, captured.Header())
	// 业务已完成不等于重试记录已落盘；保存失败时保留原 503，不能返回确认成功的标记。
	if err := store.Complete(r.Context(), input, captured.status, headers, captured.body.Bytes()); err != nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "idempotency_persist_failed", "operation completed but its safe retry record could not be confirmed")
		return
	}
	captured.send()
}

// 强制幂等的 JSON 命令超限时直接拒绝，可恢复命令保存原始字节。
// 旧上传和自带大体积限制的可选幂等入口继续回读临时文件，保留现有请求大小。
func prepareRequestHash(r *http.Request, route string, persistBody bool) (string, []byte, func(), error) {
	hasher := sha256.New()
	path := r.URL.Path
	if r.Pattern == workerFailureRoute && route == legacyWorkerFailureRoute {
		// 指纹仍区分具体 taskId 和查询参数，只折叠同一命令的路径后缀。
		path = strings.TrimSuffix(path, "/failure") + "/fail"
	}
	_, _ = io.WriteString(hasher, r.Method+"\n"+route+"\n"+path+"?"+r.URL.RawQuery+"\n")
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(r.Body, maxPersistedCommandBodyBytes+1))
		if err != nil {
			return "", nil, nil, err
		}
	}
	if len(body) > maxPersistedCommandBodyBytes {
		if persistBody || (protectedRoutes[route] && route != fileUploadRoute) {
			return "", nil, nil, &http.MaxBytesError{Limit: maxPersistedCommandBodyBytes}
		}
		return spoolRequestBody(r, body, hasher)
	}
	_, _ = hasher.Write(body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	var requestBody []byte
	if persistBody {
		requestBody = body
		// 无请求体的命令仍需显式不可变载荷，使恢复无需猜测载荷是否丢失。
		if len(requestBody) == 0 {
			requestBody = []byte("null")
		}
		if !json.Valid(requestBody) {
			return "", nil, nil, errors.New("recoverable command body is not valid JSON")
		}
	}
	return hex.EncodeToString(hasher.Sum(nil)), requestBody, nil, nil
}

func spoolRequestBody(r *http.Request, prefix []byte, hasher hash.Hash) (string, []byte, func(), error) {
	temp, err := os.CreateTemp("", "edugrade-idempotency-*")
	if err != nil {
		return "", nil, nil, err
	}
	cleanup := func() { _ = temp.Close(); _ = os.Remove(temp.Name()) }
	if _, err := io.Copy(io.MultiWriter(temp, hasher), io.MultiReader(bytes.NewReader(prefix), r.Body)); err != nil {
		cleanup()
		return "", nil, nil, err
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return "", nil, nil, err
	}
	r.Body = temp
	// 请求体文件覆盖执行和重放路径，调用方在处理结束后释放。
	return hex.EncodeToString(hasher.Sum(nil)), nil, cleanup, nil
}

func retryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusConflict || status == http.StatusTooEarly || status == http.StatusPreconditionRequired || status == http.StatusTooManyRequests || status >= 500
}

func replayHeaders(route string, header http.Header) map[string]string {
	names := []string{"Content-Type", "ETag", "Location", "X-EduGrade-Watermark"}
	if route == examReportExportRoute {
		// 同步 CSV 的文件名和报表 ID 随新回执保存。旧记录没有这些值，重放只使用已保存的响应头。
		names = append(names, "Content-Disposition", "X-EduGrade-Report-ID")
	}
	out := map[string]string{}
	for _, name := range names {
		if value := header.Get(name); value != "" {
			out[name] = value
		}
	}
	return out
}

func writeReplay(w http.ResponseWriter, record Record) {
	for key, value := range record.ResponseHeaders {
		w.Header().Set(key, value)
	}
	w.Header().Set("Idempotency-Replayed", "true")
	w.WriteHeader(record.ResponseStatus)
	_, _ = w.Write(record.ResponseBody)
}
