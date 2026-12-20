import { EduGradeApi, type AnalyzeAnswerSheetObjectiveGridRequest } from "@edugrade/sdk";
import { apiClient } from "./client";

const generatedApi = new EduGradeApi(apiClient);

export type ObjectiveGridInput = AnalyzeAnswerSheetObjectiveGridRequest;
export type ObjectiveOptionOrientation = ObjectiveGridInput["option_orientation"];
export type { ObjectiveGridGroup, AnalyzeAnswerSheetObjectiveGridResponse as ObjectiveGridAnalysis } from "@edugrade/sdk";

/** 网格提取只生成几何建议，不绑定题号、保存草稿或调用多模态模型。 */
export function analyzeAnswerSheetObjectiveGrid(templateId: string, input: ObjectiveGridInput, signal?: AbortSignal) {
  return generatedApi.analyzeAnswerSheetObjectiveGrid({ path: { id: templateId }, body: input, signal });
}
