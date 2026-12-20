import { EduGradeApi } from "@edugrade/sdk";
import type {
  AIHumanDisagreement,
  AddGradingEvaluationObservationRequest,
  AddModelCalibrationEvidenceRequest,
  AIHumanDisagreementSeverity,
  AIHumanDisagreementStatus,
  ClassifyAIHumanDisagreementRequest,
  CreateGradingEvaluationRequest,
  CreateModelCalibrationRequest,
  PutAIEligibilityPolicyRequest,
  RouteAIHumanDisagreementRequest
} from "@edugrade/sdk";
import { apiClient } from "./client";

const scopedApi = new EduGradeApi(apiClient);

export type {
  AddGradingEvaluationObservationRequest,
  AddModelCalibrationEvidenceRequest,
  AIEligibilityDecision,
  AIEligibilityDecisionSummary,
  AIEligibilityPolicy,
  AIHumanDisagreement,
  AIHumanDisagreementSeverity,
  AIHumanDisagreementStatus,
  AIHumanDisagreementTaxonomy,
  ClassifyAIHumanDisagreementRequest,
  CreateGradingEvaluationRequest,
  CreateModelCalibrationRequest,
  EducationStage,
  ExamRiskTier,
  GradingEvaluationResponseDifficulty,
  GradingEvaluationQualitySummary,
  GradingEvaluationRun,
  GradingEvaluationSliceMetric,
  ModelCalibration,
  ModelCalibrationEvidence,
  PutAIEligibilityPolicyRequest,
  RouteAIHumanDisagreementRequest,
  SubjectCode
} from "@edugrade/sdk";

export type EligibilityAxis = Pick<PutAIEligibilityPolicyRequest, "subject_code" | "education_stage" | "archetype_code" | "risk_tier">;

export function getAIEligibilityDecision(runItemId: string, tenantID?: string, signal?: AbortSignal) {
  return scopedApi.getAIEligibilityDecision({ path: { runItemId }, query: { tenant_id: tenantID }, signal });
}

export function listAIEligibilityDecisions(tenantID: string, query: { q?: string; cursor?: string } = {}, signal?: AbortSignal) {
  return scopedApi.listAIEligibilityDecisions({
    query: { tenant_id: tenantID, limit: 30, q: query.q, cursor: query.cursor },
    signal,
  });
}

export function createScoringAssuranceApi(tenantID: string) {
  // 每个工作区只用自己的学校，最后合并以覆盖筛选中残留的 tenant_id。
  // SDK 跳过空值，网关沿用登录租户。选择其他学校时，网关仍会核验代管权限。
  const query = { tenant_id: tenantID };
  return {
    getAIEligibilityPolicy(axis: EligibilityAxis, signal?: AbortSignal) {
      return scopedApi.getAIEligibilityPolicy({ query: { ...axis, ...query }, signal });
    },
    putAIEligibilityPolicy(body: PutAIEligibilityPolicyRequest) {
      return scopedApi.putAIEligibilityPolicy({ query, body });
    },
    listGradingEvaluations(signal?: AbortSignal) {
      return scopedApi.listGradingEvaluations({ query: { limit: 100, ...query }, signal });
    },
    createGradingEvaluation(body: CreateGradingEvaluationRequest) {
      return scopedApi.createGradingEvaluation({ query, body });
    },
    addGradingEvaluationObservation(runId: string, body: AddGradingEvaluationObservationRequest) {
      return scopedApi.addGradingEvaluationObservation({ path: { runId }, query, body });
    },
    completeGradingEvaluation(runId: string) {
      return scopedApi.completeGradingEvaluation({ path: { runId }, query });
    },
    invalidateGradingEvaluation(runId: string, reason: string) {
      return scopedApi.invalidateGradingEvaluation({ path: { runId }, query, body: { reason } });
    },
    listGradingEvaluationSliceMetrics(runId: string, signal?: AbortSignal) {
      return scopedApi.listGradingEvaluationSliceMetrics({ path: { runId }, query, signal });
    },
    listGradingEvaluationResponseDifficulty(runId: string, signal?: AbortSignal) {
      return scopedApi.listGradingEvaluationResponseDifficulty({ path: { runId }, query, signal });
    },
    getGradingEvaluationQualitySummary(runId: string, signal?: AbortSignal) {
      return scopedApi.getGradingEvaluationQualitySummary({ path: { runId }, query, signal });
    },
    listModelCalibrations(signal?: AbortSignal) {
      return scopedApi.listModelCalibrations({ query: { limit: 100, ...query }, signal });
    },
    createModelCalibration(body: CreateModelCalibrationRequest) {
      return scopedApi.createModelCalibration({ query, body });
    },
    listModelCalibrationEvidence(calibrationId: string, signal?: AbortSignal) {
      return scopedApi.listModelCalibrationEvidence({ path: { calibrationId }, query, signal });
    },
    addModelCalibrationEvidence(calibrationId: string, body: AddModelCalibrationEvidenceRequest) {
      return scopedApi.addModelCalibrationEvidence({ path: { calibrationId }, query, body });
    },
    completeModelCalibration(calibrationId: string) {
      return scopedApi.completeModelCalibration({ path: { calibrationId }, query });
    },
    approveModelCalibration(calibrationId: string) {
      return scopedApi.approveModelCalibration({ path: { calibrationId }, query });
    },
    invalidateModelCalibration(calibrationId: string, reason: string) {
      return scopedApi.invalidateModelCalibration({ path: { calibrationId }, query, body: { reason } });
    },
    listAIHumanDisagreements(filter: {
      severity?: AIHumanDisagreementSeverity;
      status?: AIHumanDisagreementStatus;
      limit?: number;
    } = {}, signal?: AbortSignal) {
      return scopedApi.listAIHumanDisagreements({ query: { limit: 100, ...filter, ...query }, signal });
    },
    classifyAIHumanDisagreement(id: string, body: ClassifyAIHumanDisagreementRequest) {
      return scopedApi.classifyAIHumanDisagreement({ path: { id }, query, body });
    },
    routeAIHumanDisagreement(id: string, body: RouteAIHumanDisagreementRequest) {
      return scopedApi.routeAIHumanDisagreement({ path: { id }, query, body });
    }
  };
}

export async function listDisagreementReviewTasks(tenantID: string, disagreement: Pick<AIHumanDisagreement, "exam_id" | "question_id" | "submission_id" | "answer_segment_id">, cursor = "", signal?: AbortSignal) {
  // 保留旧请求的学校标记。普通阅卷列表按登录身份查询，不支持治理代管，仍要逐项核对学校。
  const query = { exam_id: disagreement.exam_id, question_id: disagreement.question_id, limit: 100, cursor: cursor || undefined, tenant_id: tenantID };
  const response = await scopedApi.listReviewTasks({ query, signal });
  if (response.tasks.some(task => task.tenant_id !== tenantID)) throw new Error("当前账号不能读取所选学校的阅卷任务，请由该校有阅卷权限的管理员处理");
  return { ...response, tasks: response.tasks.filter(task => task.exam_id === disagreement.exam_id && task.question_id === disagreement.question_id && task.submission_id === disagreement.submission_id && task.answer_segment_id === disagreement.answer_segment_id) };
}
