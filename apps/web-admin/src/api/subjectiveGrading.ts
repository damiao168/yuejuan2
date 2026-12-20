import { EduGradeApi, type BatchEnqueueResponse } from "@edugrade/sdk";
import { apiClient } from "./client";

const subjectiveGradingApi = new EduGradeApi(apiClient);

export type SubjectiveGradingBatch = import("@edugrade/sdk").SubjectiveGradingBatch;

export type SubjectiveGradingSource = import("@edugrade/sdk").SubjectiveGradingSource;
export type SubjectiveGradingBatchEnqueueResult = BatchEnqueueResponse["enqueue_result"];

export function listSubjectiveGradingSources(examId: string, cursor?: string) {
  return subjectiveGradingApi.listSubjectiveGradingSources({ path: { examId }, query: { limit: 100, cursor } });
}

export async function createSubjectiveGradingBatch(idempotencyKey: string, segmentIds: string[], scoringRunId?: string) {
  // HTTP 回执与业务批次共用同一键；结果不明时必须保留它，才能查询或重试原批次。
  return subjectiveGradingApi.createSubjectiveGradingBatch({
    headers: { "Idempotency-Key": idempotencyKey },
    body: { idempotency_key: idempotencyKey, segment_ids: segmentIds, scoring_run_id: scoringRunId }
  });
}

export async function enqueueSubjectiveGradingBatch(batchId: string) {
  return subjectiveGradingApi.enqueueSubjectiveGradingBatch({ path: { batchId } });
}

export async function getSubjectiveGradingBatch(batchId: string, signal?: AbortSignal) {
  return subjectiveGradingApi.getSubjectiveGradingBatch({ path: { batchId }, signal });
}

export async function getScoringRunAIBatches(runId: string) {
  return subjectiveGradingApi.listScoringRunAIBatches({ path: { runId } });
}

export async function getFailedSubjectiveBatchSegments(batchId: string) {
  return subjectiveGradingApi.getFailedSubjectiveBatchSegments({ path: { batchId } });
}

export async function recoverSubjectiveBatchCommand(commandId: string) {
  return subjectiveGradingApi.recoverSubjectiveBatchCommand({ path: { commandId } });
}

export async function recoverSubjectiveEnqueueCommand(batchId: string) {
  return subjectiveGradingApi.recoverSubjectiveEnqueueCommand({ path: { batchId } });
}
