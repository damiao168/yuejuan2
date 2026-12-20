import {
  EduGradeApi, type AnalyzeAnswerSheetPageRequest, type AnalyzeAnswerSheetPageResponse, type TemplateAnalysisBBox as AnalysisBox,
  type TemplateAnalyzedObjectiveItem, type TemplateAnalyzedRegion, type TemplatePageAnalysis as ApiPageAnalysis,
} from "@edugrade/sdk";
import { apiClient } from "./client";
import type { LayoutRegion } from "./configuration";

export type { AnalysisBox };

const generatedApi = new EduGradeApi(apiClient);

export interface TemplateFillGradingGroup {
  group_id: string;
  question_labels: string[];
  bbox: AnalysisBox;
  reason_codes: string[];
}
// 题区与选项均为整页坐标，写入模板时才转换为本题内选项坐标。
export type TemplateObjectiveItem = TemplateAnalyzedObjectiveItem;
// 这里只接收身份栏类别，学生实际填写内容不能进入可复用模板。历史候选的定位框可能为空。
export type TemplateAnalysisCandidate = Omit<TemplateAnalyzedRegion, "proposed_bbox" | "source_bbox"> & {
  proposed_bbox: AnalysisBox | null;
  source_bbox?: AnalysisBox | null;
};
export type TemplatePageAnalysis = Omit<AnalyzeAnswerSheetPageResponse, "analysis"> & {
  analysis: Pick<ApiPageAnalysis, "request_id" | "status" | "coordinate_space" | "page_no" | "source_sha256" | "semantic_status"> & {
    schema_version: string;
    registration?: { version: string; status: "detected" | "not_found"; coordinate_space: "source_normalized";
      registration_marks: LayoutRegion[]; anchor_points?: Array<{ x: number; y: number }>;
      stable_quad?: Array<{ x: number; y: number }>; confidence?: number };
    fill_grading_groups?: TemplateFillGradingGroup[];
    reason_codes?: string[];
    semantic_error?: { code: string; retryable?: boolean; upstream_http_status?: number; upstream_error_code?: string } | null;
    model_identity?: { provider_key?: string; model_name?: string; model_version?: string };
    candidates: TemplateAnalysisCandidate[];
  };
};
type TemplatePageInput = AnalyzeAnswerSheetPageRequest & { media_type: "image/jpeg"; writing_state: "unknown" };
export function analyzeAnswerSheetTemplatePage(templateId: string, input: TemplatePageInput, signal?: AbortSignal): Promise<TemplatePageAnalysis> {
  // 网关还返回定位和填空共区信息，编辑器保留这些尚未进入 SDK 类型的字段。
  return generatedApi.analyzeAnswerSheetTemplatePage({ path: { id: templateId }, body: input, signal }) as Promise<TemplatePageAnalysis>;
}
