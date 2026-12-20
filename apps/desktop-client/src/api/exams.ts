import {
  EduGradeApi, type CaptureBatchDetailItem, type CaptureBatchSubmissionListResponse,
  type CaptureFile, type CaptureScanContextResponse, type operations,
} from "@edugrade/sdk";
import { ApiClientError, type DesktopApiClient } from "./client";
import { getApiErrorMessage } from "./userError";

export type ExamListFilter = Pick<NonNullable<operations["listExams"]["args"]["query"]>, "status" | "school_id">;

/** 扫描站用于选择真实服务端批次的精简采集批次结构。
 * 原生客户端不会在本地自行生成批次 UUID。 */
export type CaptureBatch = Pick<CaptureBatchDetailItem, "id" | "exam_id" | "name" | "file_count" | "page_count" | "created_at"> & {
  // 服务端可能新增批次状态，客户端保留原值，具体操作仍由工作区按已知状态判断。
  source_type: string;
  status: string;
};

export async function listExams(client: DesktopApiClient, filter: ExamListFilter = {}) {
  const { status, school_id } = filter;
  return new EduGradeApi(client).listExams({ query: { status, school_id } });
}

export async function listCaptureBatches(client: DesktopApiClient, examId: string) {
  return new EduGradeApi(client).listExamCaptureBatches({ path: { examId }, query: { limit: 100 } });
}

export interface CaptureBatchProgress {
  batch: CaptureBatch & { submission_count: number };
  has_pending_files: boolean;
}

export type LinkedCaptureSubmission = Pick<CaptureBatchSubmissionListResponse["submissions"][number], "submission_id" | "page_count">;
export type CaptureProgressFile = Pick<CaptureFile, "id" | "original_name" | "status" | "error_code">;

export async function getCaptureBatchProgress(client: DesktopApiClient, batchId: string): Promise<CaptureBatchProgress> {
  const { batch, has_pending_files: hasPendingFiles } = await new EduGradeApi(client).getCaptureBatchDetail({
    path: { id: batchId }, query: { view: "scan-progress" },
  });
  // 旧网关可能忽略 view 并返回完整详情。缺少标记时不能误判后台已处理完成。
  if (typeof hasPendingFiles !== "boolean") {
    throw new ApiClientError(502, "capture_progress_unavailable", getApiErrorMessage("capture_progress_unavailable", 502));
  }
  return { batch, has_pending_files: hasPendingFiles };
}

export function listCaptureBatchSubmissions(client: DesktopApiClient, batchId: string, filter: { cursor?: string; submissionId?: string } = {}) {
  return new EduGradeApi(client).listCaptureBatchSubmissions({
    path: { id: batchId }, query: { limit: 20, cursor: filter.cursor, submission_id: filter.submissionId },
  });
}

export function listCaptureBatchFiles(client: DesktopApiClient, batchId: string, cursor = "") {
  return new EduGradeApi(client).listCaptureBatchFiles({
    path: { id: batchId }, query: { limit: 20, cursor: cursor || undefined },
  });
}

export type CaptureScanContext = Omit<CaptureScanContextResponse, "batch"> & {
  batch: CaptureBatch;
};

/** 只投影当前获授权采集批次的考试与锁定模板；扫描员无需获得考试配置权限。 */
export function getCaptureScanContext(client: DesktopApiClient, batchId: string) {
  // 网关在扫描上下文中返回完整批次，计数字段即使为 0 也会写入响应。
  return new EduGradeApi(client).getCaptureScanContext({ path: { id: batchId } }) as Promise<CaptureScanContext>;
}
