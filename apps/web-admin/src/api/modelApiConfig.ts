import {
  EduGradeApi,
  type AnswerSheetModelSelection,
  type AnswerSheetModelSelectionInput,
  type AutoManagedModelAPIConfigInput,
  type AutoManagedModelAPIInput as ManagedModelDiscoveryInput,
  type CreateManagedModelAPIInput as ManagedModelAPIConfigInput,
  type DocumentModelSelection,
  type DocumentModelSelectionInput,
  type ManagedAPIProbeMode,
  type ManagedModelAPIConfigDetail,
  type ManagedModelAPIConfigUpdateInput as GeneratedConfigUpdate,
  type ManagedModelContextPolicy,
  type ModelApplications as ApiModelApplications,
  type PanelModelRoleBinding as ApiPanelModelRoleBinding,
  type PanelModelRoleBindingInput as GeneratedPanelModelRoleBindingInput,
  type ResolveManagedModelAPIProviderInput,
} from "@edugrade/sdk";
import { ApiClientError, apiClient, getUserErrorMessage } from "./client";

export type {
  AnswerSheetModelSelection,
  AutoManagedModelAPIConfigInput,
  DocumentModelSelection,
  ManagedAPIProbeMode,
  ManagedModelAPIConfigInput,
  ManagedModelContextPolicy,
  ManagedModelDiscoveryInput,
};
export type {
  ManagedAPICheckResult,
  ManagedAPIConnectionDiagnostic,
  ManagedAPIProbeDiagnostic,
  ManagedAPIProbeResult,
  ManagedAPIProbeStatus,
  ManagedAPIProbeUsage,
  ManagedAPIProviderDefinition as ProviderDefinition,
} from "@edugrade/sdk";

const generatedApi = new EduGradeApi(apiClient);

export type ManagedAdapterType = ManagedModelAPIConfigDetail["adapter_type"];
export type ManagedAPIConfigStatus = ManagedModelAPIConfigDetail["status"];

// 列表和探测返回完整详情。页面还接收旧版编辑回执，不能要求它包含所有历史检测和策略字段。
export type ManagedModelAPIConfig = Partial<ManagedModelAPIConfigDetail> & Pick<ManagedModelAPIConfigDetail,
  "id" | "tenant_id" | "provider_key" | "display_name" | "adapter_type" | "base_url" | "model_name" | "model_version" |
  "region" | "credential_configured" | "status" | "is_default" | "last_test_status" | "config_source" | "created_at" | "updated_at">;

export type PanelAgentRole = ApiPanelModelRoleBinding["agent_role"];
export type GradingModelUse = ApiModelApplications["grading_uses"][number];
// 历史配置可以只有评分模型列表，没有逐角色用途。
export type ModelApplications = Omit<ApiModelApplications, "grading_uses"> & { grading_uses?: GradingModelUse[] };

export function getModelApplications(tenantId: string): Promise<ModelApplications> {
  return generatedApi.getPlatformModelApplications({ query: { tenant_id: tenantId } });
}

// 三类用途各自用读取时的修订号保存，首次配置传 absent，网关拒绝覆盖已变更的设置。
export function saveDocumentModelSelection(tenantId: string, input: Omit<DocumentModelSelectionInput, "tenant_id">) {
  return generatedApi.savePlatformDocumentModelSelection({ body: { tenant_id: tenantId, ...input } });
}

export function saveAnswerSheetModelSelection(tenantId: string, input: Omit<AnswerSheetModelSelectionInput, "tenant_id">) {
  return generatedApi.savePlatformAnswerSheetModelSelection({ body: { tenant_id: tenantId, ...input } });
}

export function saveGradingModelSelection(tenantId: string, input: Omit<AnswerSheetModelSelectionInput, "tenant_id">) {
  return generatedApi.savePlatformGradingModelSelection({ body: { tenant_id: tenantId, ...input } });
}

export function probeGradingModelSelection(tenantId: string) {
  // 网关读取该校已保存的用途；每次主动检测生成独立标识供评分服务识别本次请求。
  return generatedApi.probePlatformGradingModelSelection({
    body: { tenant_id: tenantId, request_id: `vision-probe-${crypto.randomUUID()}` }
  });
}
export type PanelEducationStage = ApiPanelModelRoleBinding["education_stage"];
export type PanelModelRoleBinding = Omit<ApiPanelModelRoleBinding, "subject_code"> & { subject_code: string };

export type PanelModelRoleBindingInput = Pick<PanelModelRoleBinding,
  "education_stage" | "subject_code" | "archetype_code" | "agent_role" |
  "managed_model_api_config_id" | "prompt_version" | "strength_rank" | "status"> & { tenant_id: string; expected_revision: string };

// 普通编辑必须提交完整表单和打开表单时的版本。仅换密钥走独立入口。
export type ManagedModelAPIConfigUpdateInput = Extract<GeneratedConfigUpdate, { credential_only?: false }> &
  Pick<ManagedModelAPIConfigInput, "api_key" | "adapter_type"> & Pick<ManagedModelAPIConfig, "status">;

export function listManagedModelAPIConfigs(tenantId: string) {
  return generatedApi.listManagedModelAPIConfigs({ query: { tenant_id: tenantId } });
}

export function createManagedModelAPIConfig(input: ManagedModelAPIConfigInput) {
  return generatedApi.createManagedModelAPIConfig({ body: input });
}

export function resolveManagedModelAPIProvider(input: ResolveManagedModelAPIProviderInput) {
  // 识别供应商只需要模型和地址。调用方即使传入完整表单，也不能把学校或密钥一起发送。
  const { model_name, provider, base_url } = input;
  const body = model_name === undefined ? { provider: provider ?? "", base_url } : { model_name, provider, base_url };
  return generatedApi.resolveManagedModelAPIProvider({ body });
}

export function validateManagedModelAPIConfig(input: AutoManagedModelAPIConfigInput) {
  return generatedApi.validateManagedModelAPIConfig({ body: input });
}

export async function listAvailableManagedModels(input: ManagedModelDiscoveryInput) {
  const response = await generatedApi.listAvailableManagedModels({ body: input });
  // 旧服务把空切片编码成 null；先转为空数组，避免进入表单后读取 length 或 map 时崩溃。
  const models = response.models === null ? [] : response.models;
  if (!Array.isArray(models) || models.some((model) => typeof model !== "string")) {
    throw new ApiClientError(502, "provider_invalid_response", "模型列表格式异常");
  }
  return { ...response, models };
}

export function managedModelDiscoveryErrorMessage(error: unknown, reusingCredential: boolean) {
  if (reusingCredential && error instanceof ApiClientError && error.code === "invalid_request") {
    return "当前 API 服务未识别同 Key 模型请求，请更新 API 服务及数据库迁移后重试。";
  }
  return getUserErrorMessage(error, "获取模型列表失败");
}

export function autoCreateManagedModelAPIConfig(input: AutoManagedModelAPIConfigInput) {
  return generatedApi.autoCreateManagedModelAPIConfig({ body: input });
}

export function updateManagedModelAPIConfig(id: string, tenantId: string, input: ManagedModelAPIConfigUpdateInput) {
  return generatedApi.updateManagedModelAPIConfig({
    path: { id }, query: { tenant_id: tenantId }, body: input
  }) as Promise<{ config: ManagedModelAPIConfig }>;
}

export function rotateManagedModelAPIConfigCredential(id: string, tenantId: string, apiKey: string, expectedUpdatedAt: string) {
  // 轮换凭据只提交新密钥和原版本，避免覆盖别处编辑的模型配置。
  return generatedApi.updateManagedModelAPIConfig({
    path: { id }, query: { tenant_id: tenantId },
    body: { credential_only: true, api_key: apiKey, expected_updated_at: expectedUpdatedAt }
  }) as Promise<{ config: ManagedModelAPIConfig }>;
}

export function probeManagedModelAPIConfig(id: string, tenantId: string, mode: ManagedAPIProbeMode = "quick", force = false) {
  return generatedApi.probeManagedModelAPIConfig({
    path: { id },
    query: { tenant_id: tenantId, mode, force: force || undefined },
  });
}

export function deleteManagedModelAPIConfig(id: string, tenantId: string) {
  return generatedApi.deleteManagedModelAPIConfig({ path: { id }, query: { tenant_id: tenantId } });
}

export function listPanelModelRoleBindings(tenantId: string, stage: PanelEducationStage, subjectCode: string, archetypeCode: string, signal?: AbortSignal): Promise<{ bindings: PanelModelRoleBinding[] }> {
  return generatedApi.listPlatformPanelModelBindings({
    query: { tenant_id: tenantId, education_stage: stage, subject_code: subjectCode, archetype_code: archetypeCode },
    signal,
  });
}

export function savePanelModelRoleBinding(input: PanelModelRoleBindingInput) {
  // 已保存的学科范围仍由网关校验，客户端保留原值和修订号提交。
  return generatedApi.savePlatformPanelModelBinding({ body: input as GeneratedPanelModelRoleBindingInput });
}
