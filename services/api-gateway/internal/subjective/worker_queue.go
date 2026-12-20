package subjective

import (
	"context"
	"errors"
	"fmt"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const (
	subjectiveQueueName         = "subjective-grading"
	subjectiveQueueService      = "subjective-grading-worker"
	subjectiveQueueRunner       = "subjective_worker_queue"
	subjectiveQueueLeaseSeconds = 300
	subjectiveQueuePollInterval = 2 * time.Second
	subjectiveHeartbeatTimeout  = 3 * time.Second
	subjectiveSettlementTimeout = 30 * time.Second
)

// WorkerQueue 消费持久主观题任务，复用 HTTP worker 的领域执行和原子结算服务。
// 每个实例同时只执行一个任务。租约保护最终成绩，进程中断时由队列恢复未结算的尝试。
type WorkerQueue struct {
	runtime           workerruntime.Store
	execution         *WorkerExecutionService
	result            *WorkerResultService
	availability      func() RuntimeStatus
	instanceID        string
	timeout           time.Duration
	heartbeatInterval time.Duration
	reportPanic       safego.Reporter
}

// NewWorkerQueue 从已配置的评分入口复用模型、门禁和冻结材料依赖，无需 worker HTTP 凭据。
func (h *Handler) NewWorkerQueue(timeout time.Duration) (*WorkerQueue, error) {
	if h == nil || h.store == nil || h.runtime == nil || h.adapter == nil {
		return nil, ErrInvalidInput
	}
	if timeout <= 0 {
		timeout = 750 * time.Second
	}
	return &WorkerQueue{
		runtime: h.runtime, execution: h.workerExecutionService(), result: h.workerResultService(),
		availability: h.runtimeStatus, instanceID: "go-subjective-" + uuid.NewString(), timeout: timeout,
		heartbeatInterval: 10 * time.Second, reportPanic: h.reportPanic,
	}, nil
}

// WithPanicReporter 配置后台任务异常上报，由调用方在开始轮询前设置。
func (w *WorkerQueue) WithPanicReporter(report safego.Reporter) *WorkerQueue {
	w.reportPanic = report
	return w
}

// Run 在进程生命周期内消费队列，调用方通过取消 ctx 停止轮询和模型调用。
func (w *WorkerQueue) Run(ctx context.Context, onError func(error)) {
	ticker := time.NewTicker(subjectiveQueuePollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		err := safego.Run(ctx, w.reportPanic, subjectiveQueueRunner, func() error {
			_, err := w.RunOnce(ctx)
			return err
		})
		if err != nil && ctx.Err() == nil && onError != nil {
			_ = safego.Run(ctx, w.reportPanic, subjectiveQueueRunner, func() error {
				onError(err)
				return nil
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce 至多领取并处理一个任务，返回值表示本轮是否领取。已提交的业务拒绝属于正常处理结果。
func (w *WorkerQueue) RunOnce(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// 跨租户权限仅在领取时使用。评分、续租和结算均使用已领取任务的租户和能力凭证。
	claimCtx, cancel := context.WithTimeout(db.WithTenantMaintenance(ctx), subjectiveSettlementTimeout)
	tasks, err := w.runtime.ClaimAcrossTenants(claimCtx, "", workerruntime.ClaimInput{
		QueueName: subjectiveQueueName, WorkerService: subjectiveQueueService, WorkerInstanceID: w.instanceID,
		Limit: 1, LeaseSeconds: subjectiveQueueLeaseSeconds,
	})
	cancel()
	if err != nil || len(tasks) == 0 {
		return false, err
	}
	return true, w.process(ctx, tasks[0])
}

func (w *WorkerQueue) process(ctx context.Context, task workerruntime.Task) error {
	ctx = workerruntime.WithTaskCapability(db.WithTenant(ctx, task.TenantID), task)
	if task.TaskType != "ai_grade" || task.SourceType != "subjective_grading_run" || task.SourceID == "" {
		// 非主观题来源没有可更新的评分运行，仅关闭队列记录。
		failCtx, cancel := context.WithTimeout(ctx, subjectiveSettlementTimeout)
		defer cancel()
		_, err := w.runtime.Fail(failCtx, task.TenantID, task.ID, workerruntime.FailInput{
			LeaseToken: task.LeaseToken, ErrorCode: "invalid_subjective_runtime_payload",
		})
		return err
	}
	started := time.Now()
	status := w.availability()
	if !status.Available {
		failCtx, cancel := context.WithTimeout(ctx, subjectiveSettlementTimeout)
		defer cancel()
		code := status.ErrorCode
		if code == "" {
			code = "ai_service_unavailable"
		}
		return w.fail(failCtx, task, 0, code, true, nil)
	}
	generation, generationErr, heartbeatErr := w.generate(ctx, task)
	// 已失去租约时，即使模型给出了结果也不结算。停机时保留租约，交给原有恢复流程接管。
	if err := ctx.Err(); err != nil {
		return err
	}
	if heartbeatErr != nil {
		return fmt.Errorf("subjective task %s: renew lease: %w", task.ID, heartbeatErr)
	}

	// 先退出续租，再开启短时结算。提交时仍须在数据库事务内重新验证有效租约。
	settlementCtx, cancel := context.WithTimeout(ctx, subjectiveSettlementTimeout)
	defer cancel()
	generation.Result.DurationMS = int(time.Since(started).Milliseconds())
	if generationErr != nil {
		return w.failGeneration(settlementCtx, task, generation, generationErr)
	}
	generation.Result.nativeAudit = true
	_, err := w.result.Apply(settlementCtx, task.TenantID, "", task.SourceID, generation.Result)
	if err != nil {
		var rejection *recordedWorkerRejection
		if errors.As(err, &rejection) {
			return nil
		}
		// 结果已产生，提交状态不明时先核对任务。若仍持有租约，记录失败供人工处置，避免自动重发模型请求。
		return w.failIfCurrent(settlementCtx, task, generation.Result.DurationMS, "subjective_result_settlement_failed", false)
	}
	return nil
}

func (w *WorkerQueue) generate(ctx context.Context, task workerruntime.Task) (generation WorkerGeneration, generationErr, heartbeatErr error) {
	executionCtx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	heartbeatCtx, stopHeartbeat := context.WithCancel(executionCtx)
	done := safego.Go(heartbeatCtx, w.reportPanic, subjectiveQueueRunner, func(ctx context.Context) error {
		return w.renewLease(ctx, task)
	}, func(err error) {
		if err != nil {
			cancel()
		}
	})
	generationErr = safego.Run(executionCtx, w.reportPanic, subjectiveQueueRunner, func() error {
		var err error
		generation, err = w.execution.Generate(executionCtx, WorkerPrepareInput{
			TenantID: task.TenantID, RunID: task.SourceID, TaskID: task.ID, LeaseToken: task.LeaseToken,
		})
		return err
	})
	// 有些适配器可能先返回成功再观察到取消；仍按本轮超时丢弃该迟到结果。
	if generationErr == nil {
		generationErr = executionCtx.Err()
	}
	stopHeartbeat()
	return generation, generationErr, <-done
}

func (w *WorkerQueue) renewLease(ctx context.Context, task workerruntime.Task) error {
	ticker := time.NewTicker(w.heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		if ctx.Err() != nil {
			return nil
		}
		requestCtx, cancel := context.WithTimeout(ctx, subjectiveHeartbeatTimeout)
		_, err := w.runtime.Heartbeat(requestCtx, task.TenantID, task.ID, workerruntime.HeartbeatInput{
			LeaseToken: task.LeaseToken, WorkerService: task.WorkerService, WorkerInstanceID: task.WorkerInstanceID,
			State: workerruntime.StatusRunning, LeaseSeconds: subjectiveQueueLeaseSeconds,
		})
		cancel()
		if err != nil {
			// 正常退出可能取消正在进行的续租。独立超时或租约拒绝仍中止本轮模型调用。
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return nil
			}
			return err
		}
	}
}

func (w *WorkerQueue) failGeneration(ctx context.Context, task workerruntime.Task, generation WorkerGeneration, cause error) error {
	input := generation.Result
	if errors.Is(cause, safego.ErrPanic) || cause == context.DeadlineExceeded {
		// 无法确认供应商是否已处理取消或崩溃的请求，不能用队列重试再次发起推理。
		return w.failIfCurrent(ctx, task, input.DurationMS, "subjective_execution_interrupted", false)
	}
	switch generation.phase {
	case workerBuildInputPhase:
		if isMathRevisionConflict(cause) {
			return w.result.completion.Reject(ctx, task.TenantID, generation.Prepared, input, RunConflict, "math_evidence_version_conflict", cause)
		}
		return w.result.completion.Reject(ctx, task.TenantID, generation.Prepared, input, RunFailed, "math_evidence_unavailable", cause)
	case workerProviderPhase:
		agentErr := &GradingAgentError{Code: "adapter_error", ExecutionDiagnostics: diagnosticsFromOutput(input.Output, "")}
		_ = errors.As(cause, &agentErr)
		code, _ := agentFailureHTTP(agentErr)
		detail := executionFailureDetail(agentErr.ExecutionDiagnostics)
		if panelExecution := input.Output.RawOutput["panel_execution"]; panelExecution != nil {
			if detail == nil {
				detail = map[string]any{}
			}
			detail["panel_execution"] = panelExecution
		}
		return w.fail(ctx, task, input.DurationMS, code, agentErrorRetryable(cause), detail)
	case workerMathSettlementPhase:
		code, status := classifyWorkerMathFailure(cause)
		return w.result.completion.Reject(ctx, task.TenantID, generation.Prepared, input, status, code, cause)
	default:
		// Prepare 可能已经原子关闭租约，重读后只补记仍持有执行权的未归档错误。
		retryable := !errors.Is(cause, ErrNotFound) && !errors.Is(cause, ErrInvalidInput) && !errors.Is(cause, ErrWorkerTaskMismatch)
		return w.failIfCurrent(ctx, task, input.DurationMS, "subjective_preparation_failed", retryable)
	}
}

func (w *WorkerQueue) failIfCurrent(ctx context.Context, task workerruntime.Task, durationMS int, code string, retryable bool) error {
	current, err := w.runtime.Get(ctx, task.TenantID, task.ID)
	if err != nil {
		return err
	}
	if current.LeaseToken != task.LeaseToken || (current.Status != workerruntime.StatusLeased && current.Status != workerruntime.StatusRunning) {
		return nil
	}
	// 重读只是提前识别已关闭尝试；并发换租仍由失败结算事务中的校验处理。
	return w.fail(ctx, task, durationMS, code, retryable, nil)
}

func (w *WorkerQueue) fail(ctx context.Context, task workerruntime.Task, durationMS int, code string, retryable bool, detail map[string]any) error {
	_, err := w.result.completion.Fail(ctx, task.TenantID, task.SourceID, WorkerFailureInput{
		TaskID: task.ID, LeaseToken: task.LeaseToken, DurationMS: durationMS, ErrorCode: code, ErrorDetail: detail, Retryable: retryable,
	})
	return err
}
