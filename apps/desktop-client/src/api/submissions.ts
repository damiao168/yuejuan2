import { EduGradeApi, type SubmissionDetail } from "@edugrade/sdk";
import type { DesktopApiClient } from "./client";

export async function runSubmissionQualityCheck(client: DesktopApiClient, submissionId: string) {
  return new EduGradeApi(client).checkSubmissionPageCompleteness({ path: { id: submissionId } });
}

export type SubmissionImageQuality = Pick<SubmissionDetail,
  "id" | "exam_id" | "quality_status" | "quality_issues" | "expected_page_count" | "actual_page_count">;

/** 页数检查的 valid 不代表图像质量通过；图像结论只从答卷的服务端聚合状态读取。 */
export function getSubmissionImageQuality(client: DesktopApiClient, submissionId: string) {
  return new EduGradeApi(client).getSubmission({ path: { id: submissionId } });
}
