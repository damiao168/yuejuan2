import { EduGradeApi, type LegacyAppealRecord, type LegacyAppealRecommendationRequest, type LegacyAppealReviewRequest, type operations } from "@edugrade/sdk";
import { apiClient } from "./client";

const generatedApi = new EduGradeApi(apiClient);

export type AppealStatus = "submitted" | "under_review" | "need_more_info" | "accepted" | "rejected" | "score_adjusted" | "closed";

export type {
  LegacyAppealEvidence as AppealEvidence,
  LegacyAppealRecord as Appeal,
  LegacyAppealRecommendationRequest as SubmitAppealRecommendationPayload,
  LegacyAppealReviewRequest as ReviewAppealPayload,
  LegacyAppealScoreAdjustment as ScoreAdjustment,
  LegacyAppealStatistics as AppealStatistics,
} from "@edugrade/sdk";

export type AppealListFilter = NonNullable<operations["listAppeals"]["args"]["query"]>;

export async function listAppeals(filter: AppealListFilter = {}, signal?: AbortSignal) {
  const { exam_id, student_id, status, limit, cursor } = filter;
  const page = await generatedApi.listAppeals({
    query: { exam_id: exam_id || undefined, student_id: student_id || undefined, status: status || undefined, limit: limit || undefined, cursor: cursor || undefined },
    signal
  });
  // 当前契约将列表项留作扩展对象。页面仍按申诉工作台既有字段读取。
  return { ...page, appeals: page.appeals as unknown as LegacyAppealRecord[] };
}

export async function getAppeal(id: string) {
  return generatedApi.getAppeal({ path: { id } });
}

export async function assignAppeal(id: string, assignedTo: string, expectedRevision: number) {
  return generatedApi.assignAppeal({ path: { id }, body: { assigned_to: assignedTo, expected_revision: expectedRevision } });
}

export async function submitAppealRecommendation(id: string, payload: LegacyAppealRecommendationRequest) {
  // 生产网关要求幂等键，沿用普通写请求每次调用生成一个键的规则。
  return generatedApi.submitAppealRecommendation({
    path: { id }, headers: { "Idempotency-Key": crypto.randomUUID() }, body: payload,
  });
}

export async function reviewAppeal(id: string, payload: LegacyAppealReviewRequest) {
  return generatedApi.reviewAppeal({ path: { id }, body: payload });
}

export async function closeAppeal(id: string, reason: string, expectedRevision: number) {
  return generatedApi.closeAppeal({
    path: { id }, body: { reason, expected_revision: expectedRevision }
  });
}

export async function getAppealStatistics(examId?: string) {
  return generatedApi.getAppealStatistics({ query: { exam_id: examId || undefined } });
}
