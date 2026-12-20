import { EduGradeApi, type AnalyzeAnswerSheetPageOrderResponse, type AnswerSheetPageOrderPage as AnswerSheetPageOrderImage } from "@edugrade/sdk";
import { apiClient } from "./client";

export type { AnswerSheetPageOrderImage };

const generatedApi = new EduGradeApi(apiClient);

export type AnswerSheetPageOrderResult = Omit<AnalyzeAnswerSheetPageOrderResponse, "model_identity">
  & { model_identity?: Partial<AnalyzeAnswerSheetPageOrderResponse["model_identity"]> };

/** 页序只确认整套版面顺序，不代表这些页面属于同一名学生。 */
export function orderAnswerSheetPages(examId: string, pages: readonly AnswerSheetPageOrderImage[], signal?: AbortSignal) {
  return generatedApi.analyzeAnswerSheetPageOrder({ path: { examId }, body: { pages: [...pages] }, signal });
}
