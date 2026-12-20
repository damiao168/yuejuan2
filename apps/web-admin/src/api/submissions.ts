import {
  EduGradeApi, type CreateSubmissionRequest as CreateSubmissionPayload, type ExamSubmissionRow,
  type SubmissionAnswerSegment, type SubmissionDetailPage, type SubmissionOcrTask as OcrTask,
  type SubmissionQualityIssue as QualityIssue, type UpdateSubmissionStatusRequest,
} from "@edugrade/sdk";
import { apiClient } from "./client";

const submissionApi = new EduGradeApi(apiClient);

export type { SubmissionOcrResult as OcrResult } from "@edugrade/sdk";
export type { CreateSubmissionPayload, OcrTask, QualityIssue };

// 摘要页也用此类型，旧快照可能未包含图像质检状态和人工放行记录。
type PageQualityState = Pick<SubmissionDetailPage, "quality_status" | "quality_override">;
export type SubmissionPage = Omit<SubmissionDetailPage, keyof PageQualityState> & Partial<PageQualityState>;

export type Submission = ExamSubmissionRow & { pages?: SubmissionPage[] };

// 阅卷上下文可附加当前切片的处理信息；采集片段列表只返回基础记录。
export type AnswerSegment = SubmissionAnswerSegment & {
  crop_file_asset_id?: string;
  crop_sha256?: string;
  processing_status?: string;
  confidence?: number;
};

export async function downloadAnswerSegmentImage(segmentId: string) {
  return apiClient.requestBlob(`/api/v1/answer-segments/${encodeURIComponent(segmentId)}/image`);
}

export async function createSubmission(examId: string, payload: CreateSubmissionPayload) {
  return submissionApi.createSubmission({
    path: { examId }, headers: { "Idempotency-Key": crypto.randomUUID() }, body: payload
  });
}

export async function listSubmissions(
  examId: string,
  filter: { limit?: number; cursor?: string } = {},
  signal?: AbortSignal
): Promise<{ submissions: Submission[]; next_cursor: string; has_more: boolean }> {
  // 旧调用用 0 选择网关默认页大小，生成的 SDK 会发送 0，需沿用原来的省略规则。
  return submissionApi.listExamSubmissions({ path: { examId }, query: { limit: filter.limit || undefined, cursor: filter.cursor }, ...(signal ? { signal } : {}) });
}

export async function getSubmission(submissionId: string, signal?: AbortSignal) {
  return submissionApi.getSubmission({ path: { id: submissionId }, ...(signal ? { signal } : {}) });
}

export async function addSubmissionPage(submissionId: string, fileAssetId: string, pageNo: number) {
  return submissionApi.addSubmissionPage({
    path: { id: submissionId }, body: { file_asset_id: fileAssetId, page_no: pageNo }
  });
}

export async function replaceSubmissionPage(submissionId: string, pageNo: number, fileAssetId: string) {
  return submissionApi.replaceSubmissionPage({ path: { id: submissionId, pageNo }, body: { file_asset_id: fileAssetId } });
}

export async function listSubmissionPages(submissionId: string, signal?: AbortSignal) {
  return submissionApi.listSubmissionPages({ path: { id: submissionId }, ...(signal ? { signal } : {}) });
}

export async function runQualityCheck(submissionId: string) {
  return submissionApi.checkSubmissionPageCompleteness({ path: { id: submissionId } });
}

export async function updateSubmissionStatus(submissionId: string, status: UpdateSubmissionStatusRequest["status"], expectedRevision: number) {
  return submissionApi.updateSubmissionStatus({
    path: { id: submissionId }, body: { status, expected_revision: expectedRevision }
  });
}

export async function createOcrTask(submissionId: string) {
  return submissionApi.createSubmissionOcrTask({
    path: { id: submissionId }, headers: { "Idempotency-Key": crypto.randomUUID() },
    // 队列记录识别协议版本，具体模型和供应商凭据由服务端解析。
    body: { engine: "multimodal-api", engine_version: "vision-v1", min_confidence: 0.8 }
  });
}

export async function listOcrTasks(submissionId: string, filter: { limit?: number; cursor?: string } = {}, signal?: AbortSignal) {
  // 旧工作台用 0 省略页大小，让网关选择默认值。
  return submissionApi.listSubmissionOcrTasks({ path: { id: submissionId }, query: { limit: filter.limit || undefined, cursor: filter.cursor }, ...(signal ? { signal } : {}) });
}

export async function getOcrTask(taskId: string) {
  return submissionApi.getSubmissionOcrTask({ path: { id: taskId } });
}

export async function listAnswerSegments(submissionId: string, signal?: AbortSignal) {
  return submissionApi.listSubmissionAnswerSegments({ path: { id: submissionId }, ...(signal ? { signal } : {}) });
}
