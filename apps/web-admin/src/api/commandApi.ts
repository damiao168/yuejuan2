import { EduGradeApi } from "@edugrade/sdk";
import { apiClient } from "./client";

// 生成方法尚无幂等头参数。每次调用绑定各自的业务命令 ID，并沿用管理端的会话和错误处理。
export function createCommandApi(commandId: string) {
  return new EduGradeApi({
    async request<T>(path: string, init?: RequestInit): Promise<T> {
      const headers = new Headers(init?.headers);
      headers.set("Idempotency-Key", commandId);
      return apiClient.request<T>(path, { ...init, headers });
    }
  });
}
