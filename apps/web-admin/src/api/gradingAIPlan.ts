import { EduGradeApi, type GradingAIPlanDetail, type GradingAIPlanInput } from "@edugrade/sdk";
import { apiClient } from "./client";

export type {
  GradingAIDecisionConfig as GradingAIDecision,
  GradingAIModel,
  GradingAIPlan,
  GradingAIPlanInput as SaveGradingAIPlan,
  GradingAIRoleSelection as GradingAIRole,
} from "@edugrade/sdk";

// 旧网关可能省略 can_configure，保留页面对缺省值的兼容处理。
export type GradingAIPlanResponse = Omit<GradingAIPlanDetail, "can_configure">
  & Partial<Pick<GradingAIPlanDetail, "can_configure">>;

const generatedApi = new EduGradeApi(apiClient);

export function getGradingAIPlan(examId: string): Promise<GradingAIPlanResponse> {
  return generatedApi.getExamGradingAIPlan({ path: { examId } });
}

export function saveGradingAIPlan(examId: string, payload: GradingAIPlanInput): Promise<GradingAIPlanResponse> {
  return generatedApi.saveExamGradingAIPlan({ path: { examId }, body: payload });
}

export function probeGradingAIModel(examId: string, modelConfigId: string, frozen?: { requestId: string; configRevision: string; bindingRevision: string }) {
  // 批量检测重试沿用请求标识；配置和绑定已换版时，服务端会拒绝旧请求。
  return generatedApi.probeExamGradingAIModel({
    path: { examId },
    body: {
      model_config_id: modelConfigId,
      request_id: frozen?.requestId ?? crypto.randomUUID(),
      expected_config_revision: frozen?.configRevision,
      expected_binding_revision: frozen?.bindingRevision,
    },
  });
}
