import {
  EduGradeApi, type EditableAnswerSheetTemplate as AnswerSheetTemplate,
  type CreateAnswerSheetTemplateRequest as TemplatePayload,
  type ExamConfigurationReadiness as GeneratedReadiness,
  type ExamConfigurationReadinessAdvisory as ReadinessAdvisory,
  type ExamConfigurationReadinessCheck as ReadinessCheck,
} from "@edugrade/sdk";
import { apiClient } from "./client";

const generatedApi = new EduGradeApi(apiClient);

// 区域、共框分组和候选编辑状态都使用网关的模板结构。草稿候选不替代已确认的切题区域。
export type { AnswerSheetTemplate, TemplatePayload, ReadinessCheck, ReadinessAdvisory };
export type {
  ExamConfigurationReadinessAdvisoryQuestion as ReadinessAdvisoryQuestion,
  ReadinessScoringPreview,
  AnswerSheetLayoutRegion as LayoutRegion,
  AnswerSheetOptionRegion as OptionRegion,
  AnswerSheetTemplatePage as TemplatePage,
  AnswerSheetTemplateEditorCandidate as TemplateEditorCandidate,
  EditableAnswerSheetLayout as TemplateLayout,
  TemplateGradingGroup, TemplateOMRProfile, TemplateOMRReference,
} from "@edugrade/sdk";

export type ExamTemplateBinding = import("@edugrade/sdk").ExamTemplateBinding;
export type ExamTemplateBindingState = import("@edugrade/sdk").ExamTemplateBindingState;

export type OMRCalibrationStatus = import("@edugrade/sdk").OMRCalibrationSession["status"];
export type OMRCalibrationSummary = import("@edugrade/sdk").OMRCalibrationSummary;
export type OMRCalibrationSession = import("@edugrade/sdk").OMRCalibrationSession;
export type OMRCalibrationCase = import("@edugrade/sdk").OMRCalibrationCase;
export type OMRCalibrationDetail = import("@edugrade/sdk").OMRCalibrationDetail;

// 页面将空检查列表归一为空数组，旧记录可能没有提醒。历史确认时间只用于展示，
// 不能替代当前配置的 confirmed。评分预览和 configuration_hash 必须使用同次读取的结果。
export type ExamReadiness = Omit<GeneratedReadiness, "checks" | "advisories"> & {
  checks: ReadinessCheck[];
  advisories?: ReadinessAdvisory[];
};

export async function listAnswerSheetTemplates(examId: string) {
  return generatedApi.listAnswerSheetTemplates({ path: { examId } });
}

export async function createAnswerSheetTemplate(examId: string, payload: TemplatePayload) {
  return generatedApi.createAnswerSheetTemplate({ path: { examId }, body: payload });
}

export async function updateAnswerSheetTemplate(templateId: string, payload: TemplatePayload, expectedRevision: number) {
  // 编辑器复用创建表单。更新只接受布局和版本，不能把原试卷 ID 当成可修改字段。
  return generatedApi.updateAnswerSheetTemplate({
    path: { id: templateId },
    body: { name: payload.name, page_count: payload.page_count, layout: payload.layout, expected_revision: expectedRevision }
  });
}

export async function lockAnswerSheetTemplate(templateId: string, expectedRevision?: number) {
  // 历史调用允许省略正文，传入修订号时才启用这次锁定的版本校验。
  return generatedApi.lockAnswerSheetTemplate({
    path: { id: templateId },
    body: expectedRevision === undefined ? undefined : { expected_revision: expectedRevision }
  }) as Promise<{ template: AnswerSheetTemplate }>;
}

export async function cloneAnswerSheetTemplate(templateId: string) {
  return generatedApi.cloneAnswerSheetTemplate({ path: { id: templateId } });
}

export async function getExamTemplateBinding(examId: string) {
  return generatedApi.getExamTemplateBinding({ path: { examId } });
}

export async function bindExamTemplate(examId: string, templateId: string, expectedRevision: number, mode: "locked_with_guard" = "locked_with_guard") {
  return generatedApi.bindExamTemplate({ path: { examId }, body: { template_id: templateId, mode, expected_revision: expectedRevision } });
}

export async function unbindExamTemplate(examId: string, expectedRevision: number, reason: string) {
  return generatedApi.unbindExamTemplate({ path: { examId }, body: { expected_revision: expectedRevision, reason } });
}

export async function listOMRCalibrations(templateId: string) {
  return generatedApi.listOMRCalibrations({ path: { id: templateId } });
}

export async function createOMRCalibration(templateId: string) {
  return generatedApi.createOMRCalibration({ path: { id: templateId }, body: {} });
}

export async function getOMRCalibration(calibrationId: string) {
  return generatedApi.getOMRCalibration({ path: { id: calibrationId } });
}

export async function labelOMRCalibrationCase(calibrationId: string, caseId: string, expectedOptions: string[]) {
  // 空数组是已人工核对的空白样本，不能当作未填写而省略。
  return generatedApi.labelOMRCalibrationCase({
    path: { id: calibrationId, caseId }, body: { expected_options: expectedOptions }
  });
}

export async function approveOMRCalibration(calibrationId: string, approvalNote: string) {
  return generatedApi.approveOMRCalibration({ path: { id: calibrationId }, body: { approval_note: approvalNote } });
}

export async function revokeOMRCalibration(calibrationId: string, reason: string) {
  return generatedApi.revokeOMRCalibration({ path: { id: calibrationId }, body: { reason } });
}

export async function discardOMRCalibration(calibrationId: string, reason: string) {
  return generatedApi.discardOMRCalibration({ path: { id: calibrationId }, body: { reason } });
}

export async function downloadOMRCalibrationCaseImage(answerSegmentId: string) {
  return apiClient.requestBlob(`/api/v1/answer-segments/${encodeURIComponent(answerSegmentId)}/image`);
}

export async function getExamReadiness(examId: string) {
  return generatedApi.getExamConfigurationReadiness({ path: { examId } });
}

export async function confirmExamReadiness(examId: string, expectedConfigurationHash?: string): Promise<{ readiness: ExamReadiness }> {
  const response = await generatedApi.confirmExamReadiness({
    path: { examId },
    body: expectedConfigurationHash === undefined ? undefined : { expected_configuration_hash: expectedConfigurationHash }
  });
  // 契约允许空检查列表；页面统一用数组处理，不把 null 误当作准备度加载失败。
  return { readiness: { ...response.readiness, checks: response.readiness.checks ?? [], advisories: response.readiness.advisories ?? [] } };
}

export async function startExamCollection(examId: string) {
  return generatedApi.startExamCollection({ path: { examId } });
}
