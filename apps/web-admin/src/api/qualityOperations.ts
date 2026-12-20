import { EduGradeApi, type PutSeedSamplingPolicyRequest } from "@edugrade/sdk";
import { apiClient } from "./client";
import { listBackmarkBatches as listGeneratedBackmarkBatches } from "./backmark";

const generatedApi = new EduGradeApi(apiClient);

export type { SeedSamplingPolicy as SeedPolicy } from "@edugrade/sdk";
export type { BackmarkBatch } from "./backmark";

export function getSeedPolicy(examId: string, questionId: string, signal?: AbortSignal) {
  return generatedApi.getSeedSamplingPolicy({ path: { examId, questionId }, signal });
}

export function putSeedPolicy(examId: string, questionId: string, body: PutSeedSamplingPolicyRequest) {
  return generatedApi.putSeedSamplingPolicy({ path: { examId, questionId }, body });
}

export function listBackmarkBatches(examId: string, cursor?: string, signal?: AbortSignal) {
  return listGeneratedBackmarkBatches(examId, undefined, { limit: 50, cursor }, signal);
}
