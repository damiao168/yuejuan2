package paper

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

type paperImportParseInputStore interface {
	LoadPaperImportParseRunInput(context.Context, string, string) (PaperImportRunBinding, error)
}

type paperImportParseCommitter interface {
	CompletePaperImportParseTask(context.Context, string, string, string, PaperImportRunBinding, PaperImportParseResult, int) (PaperImportJob, error)
	FailPaperImportRuntime(context.Context, string, string, PaperImportRuntimeFailure) error
}

type paperImportDispatchStore interface {
	ReconcileExpiredPaperImportTask(context.Context) (bool, error)
	ClaimPendingPaperImportDispatch(context.Context, string, time.Duration) (PaperImportJob, bool, error)
	FailPendingPaperImportDispatch(context.Context, PaperImportJob, string, string) error
}

const parseFinalizationTimeout = 10 * time.Second
const parseHeartbeatInterval = 5 * time.Second

// MaxParseWorkerConcurrency 限制同一进程并行准备或解析的试卷数量。
// 每个槽位可能读取原件并发起模型请求，实例之间由数据库租约防止重复领取。
const MaxParseWorkerConcurrency = 8

type ParseTaskExecutor struct {
	service           *DocumentImportService
	inputs            paperImportParseInputStore
	committer         paperImportParseCommitter
	runtime           workerruntime.Store
	instanceID        string
	leaseSeconds      int
	executionTimeout  time.Duration
	pollInterval      time.Duration
	heartbeatInterval time.Duration
	dispatches        paperImportDispatchStore
	reportPanic       safego.Reporter
}

type parseTaskHeartbeat struct {
	runtime         workerruntime.Store
	task            workerruntime.Task
	workerInstance  string
	leaseSeconds    int
	interval        time.Duration
	cancelExecution context.CancelFunc
	reportPanic     safego.Reporter

	mu       sync.Mutex
	callMu   sync.Mutex
	progress map[string]any
	eventSeq int
	err      error
	stop     context.CancelFunc
	done     <-chan error
}

func newParseTaskHeartbeat(runtime workerruntime.Store, task workerruntime.Task, workerInstance string, leaseSeconds int, interval time.Duration, cancelExecution context.CancelFunc) *parseTaskHeartbeat {
	return &parseTaskHeartbeat{
		runtime: runtime, task: task, workerInstance: workerInstance, leaseSeconds: leaseSeconds,
		interval: interval, cancelExecution: cancelExecution,
	}
}

func (h *parseTaskHeartbeat) setProgress(ctx context.Context, phase string, completed, total int, route, message string) error {
	if completed < 0 || total < 0 || (total > 0 && completed > total) {
		return errors.New("invalid paper parse progress")
	}
	now := time.Now().UTC()
	h.mu.Lock()
	// 只有实际解析进展增加事件序号；定时续租不伪装成新的业务进展。
	h.eventSeq++
	h.progress = map[string]any{
		"stage":               "paper_parse",
		"phase":               phase,
		"completed":           completed,
		"total":               total,
		"unit":                "parse_chunk",
		"event_seq":           h.eventSeq,
		"progress_changed_at": now.Format(time.RFC3339Nano),
		"message":             message,
	}
	if route != "" {
		h.progress["parse_route"] = route
	}
	h.mu.Unlock()
	return h.beat(ctx)
}

func (h *parseTaskHeartbeat) beat(ctx context.Context) error {
	// 进度回调和定时续租共用串行入口，避免并发心跳把较旧的进度写回。
	h.callMu.Lock()
	defer h.callMu.Unlock()
	h.mu.Lock()
	if h.err != nil {
		err := h.err
		h.mu.Unlock()
		return err
	}
	progress := make(map[string]any, len(h.progress))
	for key, value := range h.progress {
		progress[key] = value
	}
	h.mu.Unlock()
	err := safego.Run(ctx, h.reportPanic, "paper_parse", func() error {
		_, err := h.runtime.Heartbeat(ctx, h.task.TenantID, h.task.ID, workerruntime.HeartbeatInput{
			LeaseToken: h.task.LeaseToken, WorkerService: "api-gateway-paper-parser", WorkerInstanceID: h.workerInstance,
			State: workerruntime.StatusRunning, Progress: progress, LeaseSeconds: h.leaseSeconds,
		})
		return err
	})
	if err != nil {
		h.recordError(err)
	}
	return err
}

func (h *parseTaskHeartbeat) recordError(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err == nil {
		h.err = err
		// 续租失败后停止计算，最终提交仍由存储层校验租约和导入版本。
		h.cancelExecution()
	}
}

func (h *parseTaskHeartbeat) start(ctx context.Context) {
	loopCtx, cancel := context.WithCancel(ctx)
	h.stop = cancel
	h.done = safego.Go(loopCtx, h.reportPanic, "paper_parse", func(ctx context.Context) error {
		ticker := time.NewTicker(h.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				if h.beat(ctx) != nil {
					return nil
				}
			}
		}
	}, func(err error) {
		if err != nil {
			h.recordError(err)
		}
	})
}

func (h *parseTaskHeartbeat) close() error {
	if h.stop != nil {
		h.stop()
		<-h.done
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

// ParseExecutionError 保留运维关联数据，但不暴露租约令牌。
// Unwrap 保留重试判断与测试所用的领域错误。
type ParseExecutionError struct {
	Err             error
	ImportID        string
	RunID           string
	Generation      int64
	TaskID          string
	Attempt         int
	ErrorCode       string
	LeaseValidation string
}

func (e *ParseExecutionError) Error() string { return e.Err.Error() }
func (e *ParseExecutionError) Unwrap() error { return e.Err }

func executionError(err error, task workerruntime.Task, binding PaperImportRunBinding, errorCode string, leaseValidation string) error {
	if err == nil {
		return nil
	}
	return &ParseExecutionError{
		Err: err, ImportID: binding.ImportID, RunID: binding.RunID, Generation: binding.Generation,
		TaskID: task.ID, Attempt: task.AttemptCount, ErrorCode: errorCode, LeaseValidation: leaseValidation,
	}
}

func parseCommitErrorCode(err error) string {
	switch {
	case errors.Is(err, workerruntime.ErrLeaseExpired):
		return "paper_import_lease_expired"
	case errors.Is(err, workerruntime.ErrLeaseMismatch):
		return "paper_import_lease_mismatch"
	case errors.Is(err, ErrConflict):
		return "paper_import_version_or_result_conflict"
	default:
		return "paper_import_result_commit_failed"
	}
}

func NewParseTaskExecutor(service *DocumentImportService, runtime workerruntime.Store, timeout time.Duration) (*ParseTaskExecutor, error) {
	if service == nil || runtime == nil {
		return nil, errors.New("paper parse executor dependencies are required")
	}
	if timeout < service.parserTimeout {
		timeout = service.parserTimeout
	}
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if timeout > 59*time.Minute {
		return nil, errors.New("paper parse timeout must leave at least one minute of lease safety margin")
	}
	inputs, ok := service.store.(paperImportParseInputStore)
	if !ok {
		return nil, errors.New("paper parse input store is unavailable")
	}
	committer, ok := service.store.(paperImportParseCommitter)
	if !ok {
		return nil, errors.New("paper parse transactional committer is unavailable")
	}
	dispatches, ok := service.store.(paperImportDispatchStore)
	if !ok {
		return nil, errors.New("paper import durable dispatch reconciler is unavailable")
	}
	leaseSeconds := int((timeout + time.Minute).Seconds())
	if leaseSeconds < 300 {
		leaseSeconds = 300
	}
	if leaseSeconds > 3600 {
		leaseSeconds = 3600
	}
	executor := &ParseTaskExecutor{
		service: service, inputs: inputs, committer: committer, runtime: runtime,
		instanceID:   "api-gateway-" + uuid.NewString(),
		leaseSeconds: leaseSeconds, pollInterval: time.Second, heartbeatInterval: parseHeartbeatInterval,
		executionTimeout: timeout,
	}
	executor.dispatches = dispatches
	return executor, nil
}

func (e *ParseTaskExecutor) WithPanicReporter(report safego.Reporter) *ParseTaskExecutor {
	e.reportPanic = report
	return e
}

// RunOnce 优先处理过期修复和来源派发；本轮没有这些工作时才领取解析任务。
// 领取到任务后即返回 worked=true，解析或落库失败也不能被当成没有工作。
func (e *ParseTaskExecutor) RunOnce(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if e.dispatches != nil {
		if worked, err := e.runPendingDispatch(ctx); worked || err != nil {
			return worked, err
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	tasks, err := e.runtime.ClaimAcrossTenants(ctx, "", workerruntime.ClaimInput{
		QueueName: "paper-parse", WorkerService: "api-gateway-paper-parser", WorkerInstanceID: e.instanceID,
		Limit: 1, LeaseSeconds: e.leaseSeconds,
	})
	if err != nil || len(tasks) == 0 {
		return false, err
	}
	return true, e.executeParseTask(ctx, tasks[0])
}

// 已领取任务的心跳和解析共用执行 context，收尾仍使用独立 context 完成成功或失败落库。
func (e *ParseTaskExecutor) executeParseTask(ctx context.Context, task workerruntime.Task) error {
	// 跨租户扫描只用来领取任务。首次心跳、读取解析输入和收尾都绑定已提交租约的租户。
	ctx = db.WithTenant(ctx, task.TenantID)
	started := time.Now()
	if task.TaskType != "paper_parse" || task.SourceType != "paper_import_parse" {
		finalizeCtx, cancelFinalize := finalizationContext(ctx)
		defer cancelFinalize()
		_, failErr := e.runtime.Fail(finalizeCtx, task.TenantID, task.ID, workerruntime.FailInput{
			LeaseToken: task.LeaseToken, Retryable: false, ErrorCode: "invalid_paper_parse_task",
		})
		return failErr
	}
	executionCtx, cancelExecution := e.executionContext(ctx)
	defer cancelExecution()
	heartbeat := newParseTaskHeartbeat(e.runtime, task, e.instanceID, e.leaseSeconds, e.heartbeatInterval, cancelExecution)
	heartbeat.reportPanic = e.reportPanic
	err := heartbeat.setProgress(executionCtx, "preparing", 0, 0, "", "正在读取本次识别结果")
	if err != nil && (ctx.Err() == nil || !errors.Is(err, ctx.Err())) {
		return executionError(err, task, PaperImportRunBinding{}, parseCommitErrorCode(err), "rejected")
	}
	var binding PaperImportRunBinding
	var parsed documentParseResponse
	// 若停机恰好发生在领取提交之后，跳过解析，仍按原租约结算本次尝试。
	if err == nil {
		heartbeat.start(executionCtx)
		defer heartbeat.close()
		// 已领取任务的解析 panic 沿用失败结算，停止心跳后再提交租约结果。
		err = safego.Run(executionCtx, e.reportPanic, "paper_parse", func() error {
			var err error
			binding, err = e.inputs.LoadPaperImportParseRunInput(executionCtx, task.TenantID, task.SourceID)
			if err != nil {
				return err
			}
			parsed, err = e.service.computeParseRun(executionCtx, task.TenantID, binding, func(progress map[string]any) error {
				phase, completed, total, route := normalizedParseProgress(progress)
				return heartbeat.setProgress(executionCtx, phase, completed, total, route, parseProgressMessage(phase, completed, total, route))
			})
			if err != nil {
				return err
			}
			return heartbeat.setProgress(executionCtx, "persisting", 0, 0, "", "解析结果已校验，正在写入待核对区")
		})
	}
	if binding.ImportID == "" {
		binding.ImportID, _ = task.Payload["paper_import_id"].(string)
	}
	heartbeatErr := heartbeat.close()
	cancelExecution()
	// 续租 panic 会取消解析；保留根因，不能把模型返回的取消错误当成可自动重试。
	if errors.Is(heartbeatErr, safego.ErrPanic) {
		err = errors.Join(err, heartbeatErr)
	} else if err == nil && heartbeatErr != nil {
		err = heartbeatErr
	}
	duration := int(time.Since(started).Milliseconds())
	if err != nil {
		retryable := task.AttemptCount < task.MaxAttempts && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrInvalidInput) && !errors.Is(err, safego.ErrPanic)
		finalizeCtx, cancelFinalize := finalizationContext(ctx)
		failErr := e.committer.FailPaperImportRuntime(finalizeCtx, task.TenantID, binding.ImportID, PaperImportRuntimeFailure{TaskID: task.ID, LeaseToken: task.LeaseToken, Retryable: retryable, ErrorCode: "paper_parse_failed", ErrorDetail: map[string]any{"message": err.Error()}, DurationMS: duration})
		cancelFinalize()
		if failErr != nil {
			return executionError(failErr, task, binding, "paper_import_failure_commit_failed", "accepted")
		}
		return executionError(err, task, binding, "paper_parse_failed", "accepted")
	}
	finalizeCtx, cancelFinalize := finalizationContext(ctx)
	_, err = e.committer.CompletePaperImportParseTask(finalizeCtx, task.TenantID, task.ID, task.LeaseToken, binding, parsed, duration)
	cancelFinalize()
	leaseValidation := "accepted"
	if errors.Is(err, workerruntime.ErrLeaseExpired) || errors.Is(err, workerruntime.ErrLeaseMismatch) {
		leaseValidation = "rejected"
	}
	return executionError(err, task, binding, parseCommitErrorCode(err), leaseValidation)
}

// 调用方已确认 dispatches 可用；派发失败先保留执行错误，再合并独立收尾的持久化错误。
func (e *ParseTaskExecutor) runPendingDispatch(ctx context.Context) (bool, error) {
	if repaired, err := e.dispatches.ReconcileExpiredPaperImportTask(ctx); repaired || err != nil {
		return repaired, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	owner := e.instanceID + ":" + uuid.NewString()
	job, ok, claimErr := e.dispatches.ClaimPendingPaperImportDispatch(ctx, owner, time.Duration(e.leaseSeconds)*time.Second)
	if claimErr != nil {
		return false, claimErr
	}
	if !ok {
		return false, nil
	}
	// 领取事务已提交，按已领取作业的租户准备来源、重建输入和记录派发失败。
	ctx = db.WithTenant(ctx, job.TenantID)
	executionCtx, cancelExecution := e.executionContext(ctx)
	defer cancelExecution()
	dispatchErr := safego.Run(executionCtx, e.reportPanic, "paper_parse", func() error {
		_, err := e.service.processSources(executionCtx, job.TenantID, job.CreatedBy, job)
		return err
	})
	cancelExecution()
	if dispatchErr != nil {
		finalizeCtx, cancelFinalize := finalizationContext(ctx)
		persistenceErr := e.dispatches.FailPendingPaperImportDispatch(finalizeCtx, job, owner, dispatchErr.Error())
		cancelFinalize()
		if persistenceErr != nil {
			dispatchErr = errors.Join(dispatchErr, fmt.Errorf("persist dispatch failure: %w", persistenceErr))
		}
	}
	if dispatchErr != nil {
		return true, &ParseExecutionError{Err: dispatchErr, ImportID: job.ID, RunID: job.RunID, Generation: job.Generation, ErrorCode: "paper_import_dispatch_failed"}
	}
	return true, nil
}

func normalizedParseProgress(progress map[string]any) (phase string, completed, total int, route string) {
	phase, _ = progress["phase"].(string)
	route, _ = progress["route"].(string)
	allowedPhases := map[string]bool{"routing": true, "deterministic_structuring": true, "model_request": true, "model_response_validation": true}
	allowedRoutes := map[string]bool{"pending": true, "unrelated_guard": true, "anchored": true, "full_model": true, "compact_model": true, "visual_model": true}
	if !allowedPhases[phase] {
		phase = "structuring"
	}
	if !allowedRoutes[route] {
		route = ""
	}
	completed, completedOK := boundedJSONInteger(progress["completed"])
	total, totalOK := boundedJSONInteger(progress["total"])
	if !completedOK || !totalOK || total == 0 || completed > total {
		completed = 0
		total = 0
	}
	return phase, completed, total, route
}

func boundedJSONInteger(value any) (int, bool) {
	var number float64
	switch typed := value.(type) {
	case float64:
		number = typed
	case int:
		number = float64(typed)
	default:
		return 0, false
	}
	if number < 0 || number > 100_000 || number != float64(int(number)) {
		return 0, false
	}
	return int(number), true
}

func parseProgressMessage(phase string, completed, total int, route string) string {
	switch phase {
	case "routing":
		return "正在根据版面锚点选择解析路径"
	case "deterministic_structuring":
		if completed == total && total > 0 {
			return "确定性结构重建完成，未调用大模型"
		}
		return "正在按可靠题号和答案锚点重建结构"
	case "model_request":
		if route == "visual_model" {
			return "多模态模型正在读取原始试卷页面"
		}
		if total > 0 {
			return fmt.Sprintf("大模型已完成 %d/%d 个实际解析块", completed, total)
		}
		return "大模型正在处理需消歧的内容"
	case "model_response_validation":
		if route == "visual_model" {
			return "原图识别已返回，正在与 OCR 结果交叉校验"
		}
		return "模型解析块已返回，正在校验来源并合并"
	default:
		if route == "" {
			return "解析服务正在处理"
		}
		return "解析服务正在处理已选择的解析路径"
	}
}

func (e *ParseTaskExecutor) executionContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if e.executionTimeout > 0 {
		return context.WithTimeout(ctx, e.executionTimeout)
	}
	return context.WithCancel(ctx)
}

// finalizationContext 沿用已绑定的租户，为成功或失败落库留出独立的短时限。
func finalizationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), parseFinalizationTimeout)
}

// Run 启动固定数量的消费循环。每个循环结算当前租约后才继续领取，不预领任务。
// 停机先取消领取和解析，再等现有任务用独立的短时上下文完成收尾。onError 可并发调用。
func (e *ParseTaskExecutor) Run(ctx context.Context, concurrency int, onError func(error)) error {
	if concurrency < 1 || concurrency > MaxParseWorkerConcurrency {
		return fmt.Errorf("paper parse concurrency must be between 1 and %d", MaxParseWorkerConcurrency)
	}
	workers := safego.NewGroup(ctx, e.reportPanic, concurrency)
	defer workers.Cancel()
	for range concurrency {
		if !workers.TryGo("paper_parse", func(ctx context.Context) error {
			e.run(ctx, onError)
			return nil
		}) {
			break
		}
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-workers.Failure():
		workers.Cancel()
	}
	// 调用者负责全进程停机期限。这里等待写入结束，避免连接池先被释放。
	return errors.Join(err, workers.Wait(context.WithoutCancel(ctx)))
}

func (e *ParseTaskExecutor) run(ctx context.Context, onError func(error)) {
	for ctx.Err() == nil {
		worked, err := e.RunOnce(ctx)
		if err != nil && onError != nil && !errors.Is(err, context.Canceled) {
			onError(err)
		}
		if ctx.Err() != nil {
			return
		}
		if worked {
			continue
		}
		timer := time.NewTimer(e.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
