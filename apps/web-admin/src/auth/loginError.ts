import { getWebAdminApiErrorMessage } from "@edugrade/auth-client";
import { ApiClientError } from "../api/client";

export function loginErrorMessage(error: unknown): string {
  if (!(error instanceof ApiClientError)) return "暂时无法登录，请检查网络连接后重试。";
  if (error.code === "login_rate_limited" && error.retryAfterSeconds) {
    return `尝试次数过多，请在 ${error.retryAfterSeconds} 秒后重试。`;
  }
  if (error.code === "invalid_credentials" || error.code === "login_rate_limited") {
    return getWebAdminApiErrorMessage(error.code, error.status);
  }
  return "暂时无法登录，请检查网络连接后重试。";
}
