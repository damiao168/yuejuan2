package subjective

import (
	"context"
	"errors"
	"maps"
	"slices"
)

type WorkerResultService struct {
	prepare    *WorkerExecutionService
	completion *WorkerCompletionService
	pipeline   *GradeSettlementPipeline
	bindImage  func(context.Context, string, *Context, ModelPolicy) error
}

// recordedWorkerRejection 表示任务与运行已在同一事务中记录失败。
// 落库失败时返回原存储错误，调用方不能确认本次尝试已经关闭。
type recordedWorkerRejection struct {
	prepared WorkerExecutionContext
	input    WorkerResultInput
	code     string
	cause    error
}

func (e *recordedWorkerRejection) Error() string { return e.cause.Error() }
func (e *recordedWorkerRejection) Unwrap() error { return e.cause }

type workerResultPrepareError struct{ cause error }

func (e *workerResultPrepareError) Error() string { return e.cause.Error() }
func (e *workerResultPrepareError) Unwrap() error { return e.cause }

// Apply 复验当前租约和冻结评分输入，再按已记录的规则结算。
// 请求指纹覆盖结算前的原结果，重复回执直接返回首次结算响应。
func (s *WorkerResultService) Apply(ctx context.Context, tenantID, actorID, runID string, input WorkerResultInput) (WorkerCompletionResult, error) {
	hash, err := workerResultHash(input)
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	input.resultHash = hash
	completed, replay, err := s.completion.Replay(ctx, tenantID, actorID, runID, input)
	if replay || err != nil {
		return completed, err
	}

	prepared, err := s.prepare.Prepare(ctx, WorkerPrepareInput{
		TenantID: tenantID, RunID: runID, TaskID: input.TaskID,
		LeaseToken: input.LeaseToken, DurationMS: input.DurationMS, Result: &input,
	})
	if err == nil {
		err = s.bindImage(ctx, tenantID, &prepared.Context, prepared.Policy)
	}
	if err != nil {
		// 并发回调可能已经提交，准备阶段看到关闭的租约时再检查一次回执。
		if completed, replay, replayErr := s.completion.Replay(ctx, tenantID, actorID, runID, input); replay || replayErr != nil {
			return completed, replayErr
		}
		return WorkerCompletionResult{}, &workerResultPrepareError{cause: err}
	}

	output := workerOutputForSettlement(input.Output)
	settlement := GradeSettlementInput{
		TenantID: tenantID, RunID: prepared.Run.ID, Context: prepared.Context,
		Policy: prepared.Policy, Decision: prepared.Decision, MathRun: prepared.MathRun,
	}
	settleErr := s.pipeline.Settle(ctx, settlement, &output)
	if settleErr == nil {
		return s.completion.Complete(ctx, tenantID, actorID, prepared, input, output)
	}
	if completed, replay, replayErr := s.completion.Replay(ctx, tenantID, actorID, runID, input); replay || replayErr != nil {
		return completed, replayErr
	}
	if !prepared.MathRun && errors.Is(settleErr, ErrGradeCalibration) {
		return WorkerCompletionResult{}, settleErr
	}
	code, status := "invalid_model_output", RunFailed
	if prepared.MathRun {
		code, status = classifyWorkerMathFailure(settleErr)
	}
	return WorkerCompletionResult{}, s.reject(ctx, tenantID, prepared, input, status, code, settleErr)
}

// 结算会写入风控摘要、风险标签和各图像角色的结果。
// 原始结果仍归提交方持有。进程内重试必须能以原结果回放相同回执。
func workerOutputForSettlement(output AdapterOutput) AdapterOutput {
	output.RawOutput = maps.Clone(output.RawOutput)
	output.RiskFlags = slices.Clone(output.RiskFlags)
	if output.PanelExecution != nil {
		panel := *output.PanelExecution
		panel.RoleResults = slices.Clone(panel.RoleResults)
		for i := range panel.RoleResults {
			role := &panel.RoleResults[i]
			if role.Output != nil {
				copy := *role.Output
				copy.RawOutput = maps.Clone(copy.RawOutput)
				copy.RiskFlags = slices.Clone(copy.RiskFlags)
				role.Output = &copy
			}
		}
		output.PanelExecution = &panel
	}
	return output
}

func (s *WorkerResultService) reject(ctx context.Context, tenantID string, prepared WorkerExecutionContext, input WorkerResultInput, status, code string, cause error) error {
	if err := s.completion.Reject(ctx, tenantID, prepared, input, status, code, cause); err != nil {
		return err
	}
	return &recordedWorkerRejection{prepared: prepared, input: input, code: code, cause: cause}
}

func classifyWorkerMathFailure(err error) (string, string) {
	if isMathRevisionConflict(err) {
		return "math_evidence_version_conflict", RunConflict
	}
	if errors.Is(err, ErrMathHumanReviewRequired) {
		return "math_human_review_required", RunFailed
	}
	return "invalid_model_output", RunFailed
}
