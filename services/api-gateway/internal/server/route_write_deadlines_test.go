package server

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/middleware"
	"edugrade-enterprise/services/api-gateway/internal/observability"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type routeDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
	calls    int
	err      error
}

func (w *routeDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	w.calls++
	return w.err
}

func TestRouteWriteBudgetsFollowRegisteredMethods(t *testing.T) {
	cfg := testConfig()
	cfg.Service.WriteTimeout = time.Minute
	cfg.AIService.Timeout = 250 * time.Second
	logg := logger.New(io.Discard, "error")
	modules := NewApplicationModules(ApplicationDependencies{Config: cfg, ObjectStore: files.NewMemoryObjectStorage()}, NewMemoryApplicationStores())
	// 只检验真实路由的鉴权之前能传递写期限；这些占位处理器不能执行数据库操作。
	modules.AuditExports = &auditExportHandler{}
	modules.ReportExports = &reportExportHandler{}
	modules.FormalScoreExports = &formalScoreExportHandler{}
	modules.PrintPackages = &printPackageJobHandler{}
	router := NewRouterComplete(RouterDependencies{Config: cfg, Logger: logg, Modules: modules})
	parameters := regexp.MustCompile(`\{[^{}]+\}`)
	for pattern, budget := range routeWriteBudgets(cfg.AIService.Timeout) {
		t.Run(pattern, func(t *testing.T) {
			method, path, _ := strings.Cut(pattern, " ")
			path = parameters.ReplaceAllString(path, "cc674d54-c378-461f-8ca2-7dbd8290a50b")
			writer := &routeDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			started := time.Now()
			router.ServeHTTP(writer, httptest.NewRequest(method, path, nil))
			if writer.calls != 1 || writer.deadline.Before(started.Add(budget)) || writer.deadline.After(time.Now().Add(budget)) {
				t.Fatalf("route did not propagate the registered budget: calls=%d deadline=%v budget=%s", writer.calls, writer.deadline, budget)
			}
			if writer.Code != http.StatusUnauthorized {
				t.Fatalf("write budget changed authentication: status=%d", writer.Code)
			}
		})
	}
	for _, tc := range []struct {
		method, path string
		calls        int
	}{
		{http.MethodHead, "/api/v1/files/cc674d54-c378-461f-8ca2-7dbd8290a50b/download", 1},
		{http.MethodGet, "/api/v1/ai-chat/completions/stream", 0},
		{http.MethodPost, "/api/v1/ai-chat/completions/stream/extra", 0},
		{http.MethodPost, "/api/v1/ai-chat/completions/./stream", 0},
		{http.MethodPost, "/api/v1/school-assistant/queries/stream", 0},
		{http.MethodPut, "/api/v1/capture/uploads/id/chunks", 0},
		{http.MethodGet, "/api/v1/audit-log-exports/export-id", 0},
		{http.MethodPost, "/api/v1/exams/exam-id/score-release-exports", 0},
		{http.MethodGet, "/api/v1/exams/exam-id/score-release-exports/export-id", 0},
		{http.MethodHead, "/api/v1/exams/exam-id/score-release-exports/export-id/download", 1},
		{http.MethodGet, "/health/live", 0},
	} {
		writer := &routeDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		router.ServeHTTP(writer, httptest.NewRequest(tc.method, tc.path, nil))
		if writer.calls != tc.calls {
			t.Errorf("%s %s got %d deadline updates, want %d", tc.method, tc.path, writer.calls, tc.calls)
		}
	}
}

func TestRouteWriteBudgetPreservesOperatorTimeoutAndSaturates(t *testing.T) {
	const aiGrade = "POST /api/v1/answer-segments/{id}/subjective-ai-grade"
	if got := routeWriteBudgets(250 * time.Second)[aiGrade]; got != 280*time.Second {
		t.Fatalf("write budget %s must outlive configured AI request", got)
	}
	if got := routeWriteBudgets(maxWriteDuration)[aiGrade]; got != maxWriteDuration {
		t.Fatalf("large AI timeout overflowed: %s", got)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(aiGrade, func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != "segment-1" || r.Pattern != aiGrade {
			t.Error("write budget wrapper bypassed ServeMux path values")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	writer := &routeDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	withRouteWriteBudgets(mux, time.Hour, routeWriteBudgets(250*time.Second)).ServeHTTP(writer,
		httptest.NewRequest(http.MethodPost, "/api/v1/answer-segments/segment-1/subjective-ai-grade", nil))
	if writer.calls != 0 || writer.Code != http.StatusNoContent {
		t.Fatalf("lower route budget overrode the operator's deadline: calls=%d status=%d", writer.calls, writer.Code)
	}
}

func TestRetiredSubjectiveExecutionRouteReturnsNotFoundWithActiveLease(t *testing.T) {
	// 用有效的业务身份和活动租约检查路由退役，避免将授权失败误认为入口已删除。
	const tenant, runID, instance = "tenant-1", "subjective-run-1", "old-worker-1"
	password, err := auth.HashPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	identities := auth.NewMemoryStore()
	identities.AddUser(auth.UserWithPassword{User: auth.User{
		ID: "user-1", TenantID: tenant, TenantCode: "demo", Username: "teacher", Status: "active",
		Roles: []string{auth.RoleSubjectiveGradingWorker}, Permissions: []string{auth.PermissionWorkerExecute, "orchestrator:manage"},
		DataScope: map[string]any{"scope": "service"},
	}, PasswordHash: password})
	runtime := workerruntime.NewMemoryStore()
	task, err := runtime.CreateTask(t.Context(), tenant, "user-1", workerruntime.CreateTaskInput{
		TaskType: "ai_grade", QueueName: "subjective-grading", SourceType: "subjective_grading_run", SourceID: runID,
		IdempotencyKey: runID, PayloadSchemaVersion: "subjective-grade-v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := runtime.Claim(t.Context(), tenant, workerruntime.ClaimInput{
		QueueName: "subjective-grading", WorkerService: "subjective-grading-worker", WorkerInstanceID: instance, LeaseSeconds: 300,
	})
	if err != nil || len(claimed) != 1 || claimed[0].ID != task.ID {
		t.Fatalf("claim subject task: %v, %d", err, len(claimed))
	}
	router := NewMemoryRouter(testConfig(), logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), func(stores *ApplicationStores) {
		stores.Identity.Auth = identities
		stores.Capture.WorkerRuntime = runtime
	})
	token := serverWorkerLogin(t, router)
	lease := claimed[0]
	post := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set(workerruntime.TaskIDHeader, lease.ID)
		request.Header.Set(workerruntime.TaskLeaseHeader, lease.LeaseToken)
		request.Header.Set(workerruntime.WorkerServiceHeader, lease.WorkerService)
		request.Header.Set(workerruntime.WorkerInstanceIDHeader, lease.WorkerInstanceID)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}
	retired := post("/api/v1/internal/subjective-grading/runs/"+runID+"/execute", "{}")
	if retired.Code != http.StatusNotFound || retired.Header().Get(httpx.ErrorCodeHeader) != "route_not_found" {
		t.Fatalf("retired route returned %d: %s", retired.Code, retired.Body)
	}
	// 正在排空的旧 Worker 仍能用同一租约进入回调守卫。
	active := post("/api/v1/internal/subjective-grading/runs/"+runID+"/failure", `{"unexpected":true}`)
	if active.Code != http.StatusBadRequest {
		t.Fatalf("legacy failure callback did not reach input validation: %d %s", active.Code, active.Body)
	}
	stored, err := runtime.Get(t.Context(), tenant, task.ID)
	if err != nil || stored.Status != workerruntime.StatusLeased || stored.LeaseToken != lease.LeaseToken {
		t.Fatalf("retired execution request consumed the lease: %s, %v", stored.Status, err)
	}
}

func TestRouteWriteBudgetRejectsFailedDeadlineWithoutStartingWork(t *testing.T) {
	mux := http.NewServeMux()
	pattern := "POST /api/v1/files"
	mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {
		t.Error("file upload ran after the transport could not arm its deadline")
	})
	writer := &routeDeadlineRecorder{ResponseRecorder: httptest.NewRecorder(), err: errors.New("synthetic connection error")}
	withRouteWriteBudgets(mux, time.Minute, routeWriteBudgets(0)).ServeHTTP(writer, httptest.NewRequest(http.MethodPost, "/api/v1/files", nil))
	if writer.calls != 1 || writer.Code != http.StatusServiceUnavailable || writer.Header().Get(httpx.ErrorCodeHeader) != "write_deadline_unavailable" {
		t.Fatalf("failed write deadline response: calls=%d status=%d body=%s", writer.calls, writer.Code, writer.Body)
	}
}

func TestRouteWriteBudgetsOverHTTPAndTLS(t *testing.T) {
	// 真实监听器采用缩短的默认期限。让业务稳定跨过期限，检查首帧前失败和发送进度的下载。
	const ordinaryBudget = 80 * time.Millisecond
	const simulatedWork = 2 * ordinaryBudget
	for _, protocol := range []struct {
		name string
		tls  bool
		h2   bool
	}{{"HTTP", false, false}, {"TLS", true, false}, {"TLS-H2", true, true}} {
		t.Run(protocol.name, func(t *testing.T) {
			mux := http.NewServeMux()
			ordinaryStarted := make(chan struct{}, 1)
			mux.HandleFunc("GET /api/v1/slow", func(w http.ResponseWriter, r *http.Request) {
				select {
				case ordinaryStarted <- struct{}{}:
				default:
				}
				time.Sleep(simulatedWork)
				_, _ = io.WriteString(w, "ordinary route completed after its deadline")
			})
			streamHandler := func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(simulatedWork)
				if r.URL.Query().Has("reject") {
					httpx.Error(w, r, http.StatusUnprocessableEntity, "synthetic_preflight_rejection", "合成校验失败")
					return
				}
				stream, err := httpx.StartSSE(r.Context(), w, "no-store", nil)
				if err != nil {
					return
				}
				defer stream.Close()
				_ = stream.WriteJSON("done", map[string]bool{"completed": true}, true)
			}
			mux.HandleFunc("POST /api/v1/school-assistant/conversations/stream", streamHandler)
			mux.HandleFunc("POST /api/v1/ai-chat/completions/stream", streamHandler)
			mux.HandleFunc("GET /api/v1/answer-sheet-print-batches/{id}/package-jobs/{exportId}/download", func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "part one\n")
				if err := http.NewResponseController(w).Flush(); err != nil {
					return
				}
				time.Sleep(simulatedWork)
				_, _ = io.WriteString(w, "part two\n")
			})
			records := observability.NewRegistry()
			logg := logger.New(io.Discard, "error")
			handler := middleware.Chain(withRouteWriteBudgets(mux, ordinaryBudget, routeWriteBudgets(250*time.Second)), middleware.AccessLog(logg), records.Middleware())
			listener := httptest.NewUnstartedServer(handler)
			listener.Config.WriteTimeout = ordinaryBudget
			listener.EnableHTTP2 = protocol.h2
			if protocol.tls {
				listener.StartTLS()
			} else {
				listener.Start()
			}
			defer listener.Close()
			client := listener.Client()
			client.Timeout = 4 * time.Second
			if response, err := client.Get(listener.URL + "/api/v1/slow"); err == nil {
				body, readErr := io.ReadAll(response.Body)
				response.Body.Close()
				if readErr == nil || strings.Contains(string(body), "completed") {
					t.Fatalf("ordinary request escaped the listener timeout: status=%d body=%q", response.StatusCode, body)
				}
			}
			select {
			case <-ordinaryStarted:
			default:
				t.Fatal("ordinary request did not reach its handler")
			}
			assertRouteWriteResponse(t, client, http.MethodPost, listener.URL+"/api/v1/school-assistant/conversations/stream?reject=true",
				http.StatusUnprocessableEntity, "synthetic_preflight_rejection", protocol.h2)
			assertRouteWriteResponse(t, client, http.MethodPost, listener.URL+"/api/v1/school-assistant/conversations/stream",
				http.StatusOK, "event: done\n", protocol.h2)
			assertRouteWriteResponse(t, client, http.MethodPost, listener.URL+"/api/v1/ai-chat/completions/stream",
				http.StatusOK, "event: done\n", protocol.h2)
			assertRouteWriteResponse(t, client, http.MethodGet, listener.URL+"/api/v1/answer-sheet-print-batches/batch/package-jobs/job/download",
				http.StatusOK, "part one\npart two\n", protocol.h2)
		})
	}
}

func assertRouteWriteResponse(t *testing.T, client *http.Client, method, target string, status int, bodyContains string, h2 bool) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != status || !strings.Contains(string(body), bodyContains) || (response.ProtoMajor == 2) != h2 {
		t.Fatalf("%s %s: protocol=%s status=%d body=%q error=%v", method, request.URL.Path, response.Proto, response.StatusCode, body, err)
	}
}
