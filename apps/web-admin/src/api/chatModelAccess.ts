import { EduGradeApi, type ChatModelAccess } from "@edugrade/sdk";
import { apiClient } from "./client";

export type { ChatModelAccess };

const api = new EduGradeApi(apiClient);

export function getChatModelAccess(tenantID: string) {
  // SDK 省略空查询值，网关仍会要求平台管理员明确选择学校。
  return api.getPlatformChatModelAccess({ query: { tenant_id: tenantID } });
}

export function saveChatModelAccess(tenantID: string, access: ChatModelAccess, modelIDs: string[]) {
  // 保存使用读到的修订号避免覆盖他人的变更；空数组表示明确撤销全部开放模型。
  return api.savePlatformChatModelAccess({
    body: { tenant_id: tenantID, expected_revision: access.revision, model_ids: modelIDs }
  });
}
