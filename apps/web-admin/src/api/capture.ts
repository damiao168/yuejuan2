import {
  EduGradeApi,
  type CaptureBatchCreateRequest,
  type CaptureBatchDetailItem,
  type CaptureBatchDetailResponse,
  type CaptureBatchSubmissionListResponse,
  type CaptureFile as ApiCaptureFile,
  type CaptureSubmissionProcessingSummary,
  type CaptureBatchPage,
  type CaptureBatchQualityCounts,
  type CaptureBatchUploadGroup,
  type CaptureImageQualityRun,
  type CaptureMatchingQueue,
  type CaptureMatchingSubmission,
  type CaptureMatchingSubmissionSummary,
  type CapturePageUpdateRequest,
  type CaptureRegistrationCorrection,
  type CaptureRegistrationCorrectionCreateRequest,
  type CaptureRegistrationRun,
  type CaptureSubmissionSplitChanges,
  type CaptureSubmissionsMergeChanges,
} from "@edugrade/sdk";
import { apiClient } from "./client";

const captureApi = new EduGradeApi(apiClient);

// 旧批次可能不带用途，当前列表和详情都提供实际页数及文件数。
export type CaptureBatch = Omit<CaptureBatchDetailItem, "purpose"> & { purpose?: string };
export type CaptureFile = Omit<ApiCaptureFile, "tenant_id" | "uploaded_by" | "idempotency_key"> & Required<Pick<ApiCaptureFile, "created_at">>;
export type CapturePage = Pick<CaptureBatchPage,
  "id" | "capture_batch_id" | "capture_file_id" | "source_index" | "submission_id" | "submission_page_id" |
  "assigned_page_no" | "sequence_no" | "rotation_degrees" | "decoded_file_asset_id" | "status" | "revision" | "page_identity"
> & { match_candidates: Array<Record<string, unknown>> };

export type QualityPageFilter = keyof CaptureBatchQualityCounts;
export type QualityPageCounts = CaptureBatchQualityCounts;

// 工作台和答卷列表在下方读取时校验这些字段，缺失时不推断可处理状态。
export type CaptureBatchWorkbench = Required<Pick<CaptureBatchDetailResponse, "has_processable_files" | "quality_counts">>
  & { batch: CaptureBatch };
export type CaptureBatchSubmission = Required<CaptureBatchSubmissionListResponse["submissions"][number]>;

export type CaptureUploadGroupStatus = CaptureBatchUploadGroup;

interface CaptureListQuery { limit: number; cursor?: string }

export type { CaptureImageQualityIssue as ImageQualityIssue } from "@edugrade/sdk";

// 界面只依赖历史记录和新任务共有的字段，旧记录可以缺少任务诊断信息。
export type ImageQualityRun = Pick<CaptureImageQualityRun,
  "id" | "submission_id" | "submission_page_id" | "page_no" | "source_file_asset_id" | "normalized_file_asset_id" |
  "processing_status" | "quality_status" | "profile_name" | "profile_version" | "metric_schema_version" |
  "report_schema_version" | "quality_report" | "quality_issues" | "normalization_transform" | "worker_service" |
  "worker_instance_id" | "attempt_no" | "duration_ms" | "error_code" | "created_at" | "started_at" | "completed_at">;

export type RegistrationRun = Pick<CaptureRegistrationRun,
  "id" | "capture_page_id" | "submission_page_id" | "template_id" | "page_no" | "processing_status" |
  "match_status" | "confidence" | "method" | "registered_file_asset_id" | "error_code">;

export type { CaptureStudentCandidate as StudentCandidate } from "@edugrade/sdk";

// 分页视图带冻结姓名和页数，完整队列和拆合卷结果则带实际页面。
export type MatchingSubmission = Omit<CaptureMatchingSubmission, "pages">
  & Partial<Pick<CaptureMatchingSubmissionSummary, "student_name" | "student_no" | "student_class_name" | "page_count">>
  & { pages: CapturePage[] };

export type MatchingQueue = Omit<CaptureMatchingQueue, "submissions"> & {
  submissions: MatchingSubmission[];
  pagination?: { nextCursor: string; revision: number };
};

export type MatchingOrganizationResult = MatchingQueue & Partial<Pick<CaptureSubmissionsMergeChanges, "view" | "removed_submission_id">>;

export function findCaptureTargets(examId: string, submissionId: string, studentId: string) {
  return captureApi.findExamCaptureTargets({
    path: { examId },
    query: { submission_id: submissionId, student_id: studentId },
  });
}
export type ProcessingSummary = CaptureSubmissionProcessingSummary;
export type ProcessingBlocker = ProcessingSummary["blockers"][number];
export type {
  CaptureNormalizedPoint as NormalizedPoint,
  CaptureRegistrationCorrectionContext as RegistrationCorrectionContext,
} from "@edugrade/sdk";
export type RegistrationCorrection = Pick<CaptureRegistrationCorrection,
  "id" | "capture_page_id" | "base_registration_run_id" | "applied_registration_run_id" | "source_page_revision" |
  "template_id" | "template_content_hash" | "page_no" | "source_points" | "template_points" | "advanced_anchor_mode" |
  "status" | "revision" | "attempt_count" | "preview_registered_file_asset_id" | "coverage" | "reprojection_error" |
  "validation_report" | "error_code">;

export interface CreateCaptureBatchInput extends CaptureBatchCreateRequest {
  purpose?: "supplement";
}

export async function createCaptureBatch(examId: string, payload: CreateCaptureBatchInput) {
  // 传输层按请求原文校验重试，直接序列化持久化载荷并复用幂等键。
  // 网关以 capture.Batch 返回原批次，保留界面使用的计数和用途。
  return captureApi.createCaptureBatch({
    path: { examId },
    headers: { "Idempotency-Key": payload.idempotency_key },
    body: payload,
  }) as Promise<{ batch: CaptureBatch }>;
}

export function recoverCaptureBatchCommand(examId: string, commandId: string) {
  // 回执由原考试及命令键定位。若网关返回批次，capture.Batch 会带上用途及全部计数。
  return captureApi.recoverCaptureBatchCommand({ path: { examId, commandId } }) as Promise<{
    command: { command_id: string; status: "not_accepted" | "succeeded"; batch?: CaptureBatch };
  }>;
}

export async function listCaptureBatches(examId: string, filter: { limit?: number; cursor?: string } = {}, signal?: AbortSignal) {
  // 旧查询省略零值以使用网关默认页大小。
  return captureApi.listExamCaptureBatches({ path: { examId }, query: { limit: filter.limit || undefined, cursor: filter.cursor }, signal });
}

export function getCaptureBatchSummary(batchId: string) {
  // 旧网关会返回完整详情，仍可读取其中的批次摘要。
  return captureApi.getCaptureBatchDetail({ path: { id: batchId }, query: { view: "summary" } });
}

export async function getCaptureBatchWorkbench(batchId: string): Promise<CaptureBatchWorkbench> {
  const { batch, has_processable_files, quality_counts } = await captureApi.getCaptureBatchDetail({ path: { id: batchId }, query: { view: "workbench" } });
  // 详情契约覆盖多种视图；工作台所需字段缺失时，不能用空数值推断文件和页面状态。
  if (typeof has_processable_files !== "boolean" || !quality_counts) throw new Error("批次工作台信息不完整，请重试");
  return { batch, has_processable_files, quality_counts };
}

export function listCaptureBatchFiles(batchId: string, filter: CaptureListQuery & { scope?: "failed" }, signal?: AbortSignal) {
  return captureApi.listCaptureBatchFiles({ path: { id: batchId }, query: filter, signal });
}

export async function listCaptureBatchPages(batchId: string, filter: CaptureListQuery & {
  scope: "all" | "issues" | "quality";
  order: "sequence";
  quality?: QualityPageFilter;
  page_id?: string;
  submission_id?: string;
}, signal?: AbortSignal) {
  const result = await captureApi.listCaptureBatchPages({ path: { id: batchId }, query: filter, signal });
  return { ...result, pages: result.pages.map(displayCapturePage) };
}

function isTemplateCandidate(candidate: unknown): candidate is Record<string, unknown> {
  return typeof candidate === "object" && candidate !== null && !Array.isArray(candidate);
}

function displayCapturePage(page: CaptureBatchPage): CapturePage {
  return { ...page, match_candidates: (page.match_candidates ?? []).filter(isTemplateCandidate) };
}

export async function listCaptureBatchSubmissions(batchId: string, filter: CaptureListQuery & { submission_id?: string }, signal?: AbortSignal) {
  const result = await captureApi.listCaptureBatchSubmissions({ path: { id: batchId }, query: filter, signal });
  const submissions: CaptureBatchSubmission[] = result.submissions.map(({ submission_id, page_count, ready_page_count, grouping_blocked }) => {
    // 分组状态决定是否允许处理答卷；缺少该信息时停止展示写入操作。
    if (typeof ready_page_count !== "number" || typeof grouping_blocked !== "boolean") throw new Error("答卷列表缺少分组或处理状态，请重试");
    return { submission_id, page_count, ready_page_count, grouping_blocked };
  });
  return { ...result, submissions };
}

export function listCaptureUploadGroups(batchId: string, filter: CaptureListQuery, signal?: AbortSignal) {
  return captureApi.listCaptureBatchUploadGroups({ path: { id: batchId }, query: filter, signal });
}

export function listPageQualityRuns(submissionPageId: string) {
  // 契约以开放对象返回质检记录；视图沿用网关 imagequality.Run 的字段及诊断原值。
  return captureApi.listSubmissionPageQualityRuns({ path: { id: submissionPageId } }) as Promise<{
    runs: ImageQualityRun[];
  }>;
}

export function runImageQualityCheck(submissionId: string): Promise<{ runs: ImageQualityRun[] }> {
  return captureApi.runImageQualityCheck({ path: { id: submissionId } });
}

export interface CaptureUploadGroupInput {
  upload_group_id: string;
  upload_group_file_count: number;
  // 文件位置从 1 开始；服务端按此顺序及文件内页序分组，不按请求完成时间排列。
  upload_group_file_index: number;
  pages_per_student: number;
}

export async function registerCaptureFile(batchId: string, fileAssetId: string, idempotencyKey: string, group?: CaptureUploadGroupInput) {
  // 同组登记重试沿用请求体的幂等键和文件位置，HTTP 幂等键由共享传输另行生成。
  return captureApi.registerCaptureFile({
    path: { id: batchId },
    body: { file_asset_id: fileAssetId, idempotency_key: idempotencyKey, ...group },
  });
}

export async function processCaptureBatch(batchId: string) {
  // 生产网关要求幂等键，和原传输默认行为一样为本次调用生成键。
  return captureApi.processCaptureBatch({ path: { id: batchId }, headers: { "Idempotency-Key": crypto.randomUUID() } });
}

export async function overrideCapturePageQuality(submissionPageId: string, reason: string): Promise<{
  page: { id: string; submission_id: string; quality_status: string };
  registration_runs: RegistrationRun[];
}> {
  return captureApi.overrideCapturePageQuality({ path: { id: submissionPageId }, body: { reason } });
}

export async function completeCaptureBatch(batchId: string, reason: string): Promise<{ batch: CaptureBatch }> {
  return captureApi.completeCaptureBatch({ path: { id: batchId }, body: { reason } });
}

export async function reopenCaptureBatch(batchId: string, reason: string) {
  return captureApi.reopenCaptureBatch({ path: { id: batchId }, body: { reason } });
}

export async function cancelCaptureBatch(batchId: string, reason: string) {
  return captureApi.cancelCaptureBatch({ path: { id: batchId }, body: { reason } });
}

export async function updateCapturePage(pageId: string, payload: CapturePageUpdateRequest) {
  return captureApi.updateCapturePage({ path: { id: pageId }, body: payload });
}

export async function processSubmissionPages(submissionId: string): Promise<{ runs: RegistrationRun[] }> {
  return captureApi.processSubmissionPages({ path: { id: submissionId } });
}

// 整批响应可能很大。模板候选已符合列表展示要求时直接沿用，异常条目按采集页列表的规则过滤。
function hasDisplayCandidates(queue: CaptureMatchingQueue): queue is CaptureMatchingQueue & MatchingQueue {
  return queue.submissions.every(item => item.pages.every(page => page.match_candidates?.every(isTemplateCandidate)));
}

function displayMatchingQueue(result: CaptureMatchingQueue | CaptureSubmissionSplitChanges | CaptureSubmissionsMergeChanges): MatchingOrganizationResult {
  if (hasDisplayCandidates(result)) return result;
  return { ...result, submissions: result.submissions.map(item => ({ ...item, pages: item.pages.map(displayCapturePage) })) };
}

export async function getMatchingQueue(batchId: string, signal?: AbortSignal, filter?: { cursor?: string; submission_id?: string }): Promise<MatchingQueue> {
  const result = await captureApi.getMatchingQueue({ path: { id: batchId }, query: { view: "submissions", limit: 20, ...filter }, signal });
  // 旧网关忽略视图参数并返回完整队列。续页或精确读取不能接受完整响应。
  if (!("view" in result) && !filter && Array.isArray(result.candidates) && Array.isArray(result.submissions)) return displayMatchingQueue(result);
  if (!("view" in result) || result.view !== "submissions" || typeof result.has_more !== "boolean" ||
    !Array.isArray(result.submissions) || result.submissions.some(item => !Number.isSafeInteger(item.page_count) || item.page_count < 1) ||
    result.has_more && (!result.next_cursor || result.next_cursor === filter?.cursor)) {
    throw new Error("答卷分页响应不完整，请刷新重试");
  }
  return {
    batch_id: result.batch_id, exam_id: result.exam_id,
    submissions: result.submissions.map(item => ({ ...item, identity_evidence: {}, pages: [] })),
    candidates: [], pagination: { nextCursor: result.has_more ? result.next_cursor : "", revision: 0 },
  };
}

export async function listMatchingCandidates(batchId: string, filter: CaptureListQuery & { submission_id: string; search?: string }, signal?: AbortSignal) {
  // 保留原查询中 limit=0 时省略参数、使用网关默认页大小的行为。
  const result = await captureApi.getMatchingQueue({
    path: { id: batchId }, query: { view: "candidates", ...filter, limit: filter.limit === 0 ? undefined : filter.limit }, signal,
  });
  if (!("view" in result) || result.view !== "candidates" || result.batch_id !== batchId || typeof result.has_more !== "boolean" || !Array.isArray(result.candidates) ||
    result.has_more && (!result.next_cursor || result.next_cursor === filter.cursor)) {
    throw new Error("学生候选分页响应不完整，请刷新重试");
  }
  return result;
}

// 两种身份命令都使用答卷身份修订号。回执中的 pages 为 null，工作区确认写入后重新读取答卷。
export async function confirmStudentMatch(submissionId: string, studentId: string, revision: number, reason = "人工核对答卷信息") {
  return captureApi.confirmStudentMatch({ path: { id: submissionId }, body: { student_id: studentId, revision, reason } });
}

export async function markStudentUnknown(submissionId: string, revision: number, reason: string) {
  return captureApi.markStudentUnknown({ path: { id: submissionId }, body: { revision, reason } });
}

export async function confirmPageMatch(pageId: string, pageNo: number, revision: number, reason = "人工核对页码") {
  return captureApi.confirmCapturePageMatch({ path: { id: pageId }, body: { page_no: pageNo, revision, reason } });
}

export async function deleteCapturePage(pageId: string, revision: number, reason: string) {
  return captureApi.deleteCapturePage({ path: { id: pageId }, body: { revision, reason } });
}

export async function restoreCapturePage(pageId: string, revision: number, reason: string) {
  return captureApi.restoreCapturePage({ path: { id: pageId }, body: { revision, reason } });
}

export async function splitCaptureSubmission(batchId: string, submissionId: string, pageIds: string[], reason: string) {
  return displayMatchingQueue(await captureApi.splitCaptureSubmission({
    path: { id: batchId }, query: { view: "changes" }, body: { submission_id: submissionId, page_ids: pageIds, reason },
  }));
}

export async function mergeCaptureSubmissions(batchId: string, targetSubmissionId: string, sourceSubmissionId: string, reason: string) {
  return displayMatchingQueue(await captureApi.mergeCaptureSubmissions({
    path: { id: batchId }, query: { view: "changes" },
    body: { target_submission_id: targetSubmissionId, source_submission_id: sourceSubmissionId, reason },
  }));
}
export function getProcessingSummary(submissionId: string, signal?: AbortSignal) {
  return captureApi.getCaptureSubmissionProcessingSummary({ path: { id: submissionId }, signal });
}

export async function confirmRegistration(runId: string, reason: string): Promise<{ run: RegistrationRun }> {
  return captureApi.confirmRegistration({ path: { id: runId }, body: { reason } });
}

export async function retryRegistration(runId: string): Promise<{ run: RegistrationRun }> {
  return captureApi.retryRegistration({ path: { id: runId } });
}

export async function getRegistrationCorrectionContext(runId: string) {
  return captureApi.getRegistrationCorrectionContext({ path: { id: runId } });
}

// 创建时绑定采集页修订号。预览、应用和撤销使用校正自身的修订号，冲突后须重新读取。
export async function createRegistrationCorrection(
  runId: string,
  payload: Required<CaptureRegistrationCorrectionCreateRequest>,
): Promise<{ correction: RegistrationCorrection }> {
  return captureApi.createRegistrationCorrection({ path: { id: runId }, body: payload });
}

export async function getRegistrationCorrection(id: string): Promise<{ correction: RegistrationCorrection }> {
  return captureApi.getRegistrationCorrection({ path: { id } });
}

export async function previewRegistrationCorrection(id: string, revision: number): Promise<{ correction: RegistrationCorrection }> {
  return captureApi.previewRegistrationCorrection({ path: { id }, body: { revision } });
}

export async function applyRegistrationCorrection(id: string, revision: number, reason: string): Promise<{ correction: RegistrationCorrection }> {
  return captureApi.applyRegistrationCorrection({ path: { id }, body: { revision, reason } });
}

export async function undoRegistrationCorrection(id: string, revision: number, reason: string): Promise<{ correction: RegistrationCorrection }> {
  return captureApi.undoRegistrationCorrection({ path: { id }, body: { revision, reason } });
}
