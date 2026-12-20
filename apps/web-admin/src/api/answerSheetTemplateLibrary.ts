import {
  EduGradeApi, type AnswerSheetTemplateLibraryInstance, type AnswerSheetTemplateLibraryResolution,
  type AnswerSheetTemplateLibraryVersion, type PublishAnswerSheetTemplateRequest
} from "@edugrade/sdk";
import { apiClient } from "./client";
import type { AnswerSheetTemplate } from "./configuration";
import type { PaperVersion } from "./papers";

const generatedApi = new EduGradeApi(apiClient);

export type AnswerSheetTemplateLibrary = AnswerSheetTemplateLibraryVersion;

// 旧模板实例沿用编辑器的模板和试卷类型，允许缺少纸张用途和底图存储位置。
export type TemplateLibraryInstance = Pick<AnswerSheetTemplateLibraryInstance, "reused">
  & { template: AnswerSheetTemplate; paper: PaperVersion };
export type TemplateLibraryResolution = Omit<AnswerSheetTemplateLibraryResolution, "instance">
  & { instance?: TemplateLibraryInstance };

export function listAnswerSheetTemplateLibrary(examId: string, signal?: AbortSignal): Promise<{ libraries: AnswerSheetTemplateLibrary[] }> {
  return generatedApi.listAnswerSheetTemplateLibrary({ path: { examId }, signal });
}

export function publishAnswerSheetTemplate(templateId: string, payload: PublishAnswerSheetTemplateRequest, idempotencyKey: string): Promise<{ library: AnswerSheetTemplateLibrary }> {
  // 收录超时后，调用方会用原键重试同一模板快照，以便网关重放响应。
  return generatedApi.publishAnswerSheetTemplateToLibrary({
    path: { id: templateId }, headers: { "Idempotency-Key": idempotencyKey }, body: payload
  });
}

export function instantiateAnswerSheetTemplate(examId: string, libraryId: string): Promise<TemplateLibraryInstance> {
  // 中间件以请求体计算幂等指纹，实例化继续发送原有空对象。
  return generatedApi.instantiateAnswerSheetTemplateLibrary({ path: { examId, libraryId }, body: {} }) as Promise<TemplateLibraryInstance>;
}

export function resolveAnswerSheetTemplate(examId: string, paperId: string): Promise<TemplateLibraryResolution> {
  // 命中时返回同一种考试模板。编辑器沿用现有版面类型，包括 SDK 用开放对象描述的 OMR 配置。
  return generatedApi.resolveAnswerSheetTemplateLibrary({ path: { examId }, body: { exam_paper_id: paperId } }) as Promise<TemplateLibraryResolution>;
}
