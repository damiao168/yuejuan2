package subjective

import (
	"context"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

var (
	ErrWorkerCompletionRejected = errors.New("subjective worker completion rejected")
	ErrWorkerFailureRejected    = errors.New("subjective worker failure rejected")
)

type workerCompletionRuntime interface {
	Get(context.Context, string, string) (workerruntime.Task, error)
	Fail(context.Context, string, string, workerruntime.FailInput) (workerruntime.Task, error)
}

type WorkerCompletionService struct {
	store   Store
	runtime workerCompletionRuntime
}

type WorkerCompletionResult struct {
	Run   GradingRun
	Grade Grade
	Task  workerruntime.Task
	// Applied 仅在首次提交时为真，供请求入口只记录一次完成审计。
	Applied bool `json:"-"`
}

type atomicWorkerCompletionStore interface {
	CompleteWorkerAtomic(context.Context, string, string, WorkerExecutionContext, WorkerResultInput, Grade, workerCompletionRuntime) (WorkerCompletionResult, error)
}

type WorkerFailureResult struct {
	Run  GradingRun
	Task workerruntime.Task
}

func NewWorkerCompletionService(store Store, runtime workerCompletionRuntime) *WorkerCompletionService {
	return &WorkerCompletionService{store: store, runtime: runtime}
}

// Complete 把当前租约、成绩和运行终态作为一次提交；任一步失败都不能留下旧 worker 的成绩。
func (s *WorkerCompletionService) Complete(ctx context.Context, tenantID, actorID string, prepared WorkerExecutionContext, input WorkerResultInput, output AdapterOutput) (WorkerCompletionResult, error) {
	store, ok := s.store.(atomicWorkerCompletionStore)
	if !ok {
		return WorkerCompletionResult{}, errors.Join(ErrWorkerCompletionRejected, ErrInvalidInput)
	}
	return store.CompleteWorkerAtomic(ctx, tenantID, actorID, prepared, input, successfulGrade(prepared.Context, prepared.Policy, prepared.Run.ID, output), s.runtime)
}

// Replay 让已完成的回调直接读取原响应，无需重新解析当前评分材料。
// 预读仅决定是否尝试回放，领域事务会在运行锁和任务锁内再次验证身份和指纹。
func (s *WorkerCompletionService) Replay(ctx context.Context, tenantID, actorID, runID string, input WorkerResultInput) (WorkerCompletionResult, bool, error) {
	if err := validateCompletionCapability(ctx, tenantID, input); err != nil {
		return WorkerCompletionResult{}, false, err
	}
	task, err := s.runtime.Get(ctx, tenantID, input.TaskID)
	if err != nil {
		return WorkerCompletionResult{}, false, err
	}
	if task.Status != workerruntime.StatusSucceeded {
		return WorkerCompletionResult{}, false, nil
	}
	store, ok := s.store.(atomicWorkerCompletionStore)
	if !ok {
		return WorkerCompletionResult{}, true, ErrInvalidInput
	}
	prepared := WorkerExecutionContext{Run: GradingRun{ID: runID}}
	result, err := store.CompleteWorkerAtomic(ctx, tenantID, actorID, prepared, input, Grade{}, s.runtime)
	return result, true, err
}

// Reject 原子记录不可重试的结算失败；调用方只有在返回 nil 后才能宣称已记录任务失败。
func (s *WorkerCompletionService) Reject(ctx context.Context, tenantID string, prepared WorkerExecutionContext, input WorkerResultInput, runStatus, code string, cause error) error {
	detail := map[string]any{}
	kind := "schema_invalid"
	if errors.Is(cause, ErrMathHumanReviewRequired) || isMathRevisionConflict(cause) {
		kind = "evidence_invalid"
	}
	if diagnostics := diagnosticsFromOutput(input.Output, kind); diagnostics != nil {
		detail["execution_diagnostics"] = diagnostics
	}
	if cause != nil {
		detail["reason"] = cause.Error()
	}
	if store, ok := s.store.(atomicWorkerFailureStore); ok {
		_, err := store.FailWorkerAtomic(ctx, tenantID, prepared.Run.ID, WorkerFailureInput{TaskID: input.TaskID,
			LeaseToken: input.LeaseToken, ErrorCode: code, ErrorDetail: detail, DurationMS: input.DurationMS}, runStatus, s.runtime)
		return err
	}
	return ErrInvalidInput
}

func (s *WorkerCompletionService) Fail(ctx context.Context, tenantID, runID string, input WorkerFailureInput) (WorkerFailureResult, error) {
	store, ok := s.store.(atomicWorkerFailureStore)
	if !ok {
		return WorkerFailureResult{}, ErrInvalidInput
	}
	return store.FailWorkerAtomic(ctx, tenantID, runID, input, "", s.runtime)
}
