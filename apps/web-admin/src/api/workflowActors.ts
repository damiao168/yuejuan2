import { apiClient } from "./client";
import { EduGradeApi } from "@edugrade/sdk";
export type { WorkflowActor } from "@edugrade/sdk";
const workflowApi = new EduGradeApi(apiClient);
export async function listReviewActors(examId: string, signal?: AbortSignal) {
  return (await workflowApi.listExamReviewActors({ path: { examId }, signal })).actors;
}
export async function listProcessingActors(examId: string, signal?: AbortSignal) { return (await workflowApi.listExamProcessingActors({ path: { examId }, ...(signal ? { signal } : {}) })).actors; }
