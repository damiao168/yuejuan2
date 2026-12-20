import {
  EduGradeApi,
  type AddModelEvaluationCandidateInput as AddEvaluationCandidateInput,
  type CreateModelApprovalInput as ApprovalInput,
  type CreateModelEvaluationRunInput as RunInput,
  type operations,
  type UpdateTenantModelPolicyInput as UpdatePolicyInput,
} from "@edugrade/sdk";
import { apiClient } from "./client";

export type { AddEvaluationCandidateInput, UpdatePolicyInput };
export type {
  GradingEvaluationRunStatus as EvaluationRunStatus,
  ModelApproval,
  ModelEvaluationCandidate as EvaluationCandidate,
  ModelEvaluationEvidenceClass as EvaluationEvidenceClass,
  ModelEvaluationMetrics as EvaluationMetrics,
  ModelEvaluationRun as EvaluationRun,
  ModelPolicyMode as PolicyMode,
  RuntimePrompt,
  RuntimePromptComponent,
  TenantModelPolicy,
} from "@edugrade/sdk";

// 网关未收到租户时会使用登录租户。管理端代校操作必须明确传入所选学校，分页参数也不能覆盖它。
export type CreateEvaluationRunInput = RunInput & Required<Pick<RunInput, "tenant_id">>;
export type CreateModelApprovalInput = ApprovalInput & Required<Pick<ApprovalInput, "tenant_id">>;
type EvaluationFilter = Omit<NonNullable<operations["listModelEvaluationRuns"]["args"]["query"]>, "tenant_id">;

const governanceApi = new EduGradeApi(apiClient);

export function getModelPolicy(tenantID: string) {
  return governanceApi.getModelPolicy({ query: { tenant_id: tenantID } });
}

export function updateModelPolicy(tenantID: string, input: UpdatePolicyInput) {
  // 以表单打开时的 expected_version 检查并发更新，不替用户刷新版本后重试。
  return governanceApi.updateModelPolicy({ query: { tenant_id: tenantID }, body: input });
}

export function getCurrentRuntimePrompt() {
  return governanceApi.getCurrentRuntimePrompt();
}

export function listModelEvaluationRuns(tenantID: string, filter: EvaluationFilter = {}) {
  // 保留原有省略规则，limit 为 0 时由网关采用默认页大小。
  return governanceApi.listModelEvaluationRuns({
    query: { limit: filter.limit || undefined, cursor: filter.cursor, tenant_id: tenantID },
  });
}

export function createModelEvaluationRun(input: CreateEvaluationRunInput) {
  return governanceApi.createModelEvaluationRun({ body: input });
}

export function addModelEvaluationCandidate(tenantID: string, runID: string, input: AddEvaluationCandidateInput) {
  return governanceApi.addModelEvaluationCandidate({
    path: { id: runID }, query: { tenant_id: tenantID }, body: input,
  });
}

export function completeModelEvaluationRun(tenantID: string, runID: string, reason: string) {
  return governanceApi.completeModelEvaluationRun({
    path: { id: runID }, query: { tenant_id: tenantID }, body: { reason },
  });
}

export function invalidateModelEvaluationRun(tenantID: string, runID: string, reason: string) {
  return governanceApi.invalidateModelEvaluationRun({
    path: { id: runID }, query: { tenant_id: tenantID }, body: { reason },
  });
}

export function listModelApprovals(tenantID: string) {
  return governanceApi.listModelApprovals({ query: { tenant_id: tenantID } });
}

export function createModelApproval(input: CreateModelApprovalInput) {
  return governanceApi.createModelApproval({ body: input });
}

export function revokeModelApproval(tenantID: string, approvalID: string, reason: string, expectedRevision: number) {
  return governanceApi.revokeModelApproval({
    path: { id: approvalID }, query: { tenant_id: tenantID }, body: { reason, expected_revision: expectedRevision },
  });
}
