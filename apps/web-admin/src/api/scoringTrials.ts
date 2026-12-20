import { EduGradeApi, type BatchEnqueueResponse, type CreateScoringTrialRequest, type DecideScoringTrialRequest, type ScoringTrial } from "@edugrade/sdk";
import { apiClient } from "./client";
import { createCommandApi } from "./commandApi";

export type { ScoringTrial, ScoringTrialResult, ScoringTrialSample, ScoringTrialSampleRole } from "@edugrade/sdk";
export type ScoringTrialStatus = ScoringTrial["status"];
export type CreateScoringAITrialInput = CreateScoringTrialRequest;
export type ScoringTrialDecisionInput = DecideScoringTrialRequest;

export type ScoringTrialEnqueueResponse = Omit<BatchEnqueueResponse, "tasks"> & {
  tasks: Array<{ id: string; status: string }>;
};

const scoringTrialApi = new EduGradeApi(apiClient);

export function getScoringRunAITrials(runId: string, signal?: AbortSignal): Promise<{ trials: ScoringTrial[] }> {
  return scoringTrialApi.listScoringRunAITrials({ path: { runId }, signal });
}

export function createScoringAITrial(runId: string, input: CreateScoringAITrialInput): Promise<{ trial: ScoringTrial }> {
  // 回执丢失后由调用方复用原命令和人工基准；HTTP 层与业务资源使用同一个命令 ID。
  return createCommandApi(input.command_id).createScoringRunAITrial({
    path: { runId },
    body: input
  });
}

export function enqueueScoringAITrial(runId: string, trialId: string): Promise<ScoringTrialEnqueueResponse> {
  // 服务端按试改状态恢复其关联批次，客户端不传片段或批次白名单扩大执行范围。
  // 入队结果里的任务有 ID 和状态，生成类型暂用通用对象。保留调用方原有返回类型。
  return scoringTrialApi.enqueueScoringRunAITrial({ path: { runId, trialId } }) as Promise<ScoringTrialEnqueueResponse>;
}

export function decideScoringAITrial(runId: string, trialId: string, input: ScoringTrialDecisionInput): Promise<{ trial: ScoringTrial }> {
  // 决策绑定人工复核时的版本；扩批片段由服务端从该试改冻结范围中计算。
  return scoringTrialApi.decideScoringRunAITrial({ path: { runId, trialId }, body: input });
}
