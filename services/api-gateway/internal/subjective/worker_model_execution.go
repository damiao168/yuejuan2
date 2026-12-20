package subjective

import (
	"context"

	"edugrade-enterprise/services/api-gateway/internal/aieligibility"
)

type workerModelOperations struct {
	buildInput  func(context.Context, string, string, Context, ModelPolicy, PromptGuard, aieligibility.OutputConstraint) (AdapterInput, LLMGradingAdapter, bool, error)
	executePlan func(context.Context, string, WorkerExecutionContext, AdapterInput) (AdapterOutput, error)
	settleMath  func(context.Context, string, Context, ModelPolicy, *AdapterOutput) error
}

type workerGenerationPhase uint8

const (
	workerPreparePhase workerGenerationPhase = iota
	workerBuildInputPhase
	workerProviderPhase
	workerMathSettlementPhase
)

// WorkerGeneration 保留本次租约、结果封装及模型返回的诊断数据。
// 调用方在结算事务提交前只能把结果用作建议。
type WorkerGeneration struct {
	Prepared WorkerExecutionContext
	Result   WorkerResultInput
	phase    workerGenerationPhase
}

// Generate 用当前租约读取冻结输入并生成同一格式的评分建议。
// Prepare 会按既有规则关闭部分不可继续的任务。成功返回的建议仍需原子结算。
func (s *WorkerExecutionService) Generate(ctx context.Context, input WorkerPrepareInput) (WorkerGeneration, error) {
	generation := WorkerGeneration{Result: WorkerResultInput{
		TaskID: input.TaskID, LeaseToken: input.LeaseToken, DurationMS: input.DurationMS,
	}}
	if s.model.buildInput == nil || s.model.executePlan == nil || s.model.settleMath == nil {
		return generation, ErrInvalidInput
	}
	prepared, err := s.Prepare(ctx, input)
	if err != nil {
		return generation, err
	}
	generation.Prepared = prepared
	generation.phase = workerBuildInputPhase
	guard := InspectPromptInjection(prepared.Context.AnswerText)
	adapterInput, adapter, mathV2, err := s.model.buildInput(ctx, input.TenantID, prepared.Run.RequestID,
		prepared.Context, prepared.Policy, guard, prepared.Decision.OutputConstraint)
	if err != nil {
		return generation, err
	}

	generation.phase = workerProviderPhase
	var output AdapterOutput
	if prepared.Context.InputVersionID != "" && prepared.Context.AIPlan != nil {
		output, err = s.model.executePlan(ctx, input.TenantID, prepared, adapterInput)
	} else {
		output, err = adapter.Grade(ctx, adapterInput)
	}
	output.RequestID = prepared.Run.RequestID
	generation.Result.Output = output
	if err != nil {
		return generation, err
	}

	generation.Result.ResultSchemaVersion = "subjective-grade-v1"
	if !mathV2 {
		return generation, nil
	}
	generation.phase = workerMathSettlementPhase
	generation.Result.ResultSchemaVersion = "math-grade-v2"
	err = s.model.settleMath(ctx, input.TenantID, prepared.Context, prepared.Policy, &generation.Result.Output)
	return generation, err
}
