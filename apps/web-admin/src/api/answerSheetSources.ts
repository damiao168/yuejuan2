import { EduGradeApi } from "@edugrade/sdk";
import { apiClient } from "./client";

export type { DeleteAnswerSheetSourceResponse as DeletedAnswerSheetSource } from "@edugrade/sdk";

const generatedApi = new EduGradeApi(apiClient);

/** 服务端按考试、来源用途和正式引用检查删除边界；共享文件资产不会随来源登记删除。 */
export function deleteAnswerSheetSource(examId: string, paperId: string) {
  return generatedApi.deleteAnswerSheetSource({ path: { examId, id: paperId } });
}
