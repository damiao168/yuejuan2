import { EduGradeApi, type CaptureCollectionSummary, type CompleteCaptureCollectionRequest } from "@edugrade/sdk";
import { apiClient } from "./client";

export type { CaptureCollectionEntry, CaptureCollectionIssue } from "@edugrade/sdk";
/** required_count 统计已匹配有效答卷的名册人数，未匹配学生自动计入 absent_count。 */
export type { CaptureCollectionSummary };
export type CompleteCaptureCollectionInput = CompleteCaptureCollectionRequest;

const generatedApi = new EduGradeApi(apiClient);

export function getCaptureCollectionSummary(examId: string) {
  return generatedApi.getCaptureCollectionSummary({ path: { examId } });
}

export function completeCaptureCollection(examId: string, input: CompleteCaptureCollectionInput) {
  // 结束导入重试沿用原始修订号和请求体中的业务幂等键，网关据此恢复已提交结果。
  return generatedApi.completeCaptureCollection({ path: { examId }, body: input });
}

export function excludeCaptureFile(fileId: string, reason: string, replacementFileId?: string) {
  // 网关恢复已完成的排除时会核对原始原因和替代文件，重试须使用相同输入。
  return generatedApi.excludeCaptureFile({
    path: { id: fileId },
    body: { reason, replacement_file_id: replacementFileId }
  });
}
