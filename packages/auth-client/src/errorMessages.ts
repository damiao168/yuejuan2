export const DEFAULT_USER_ERROR_MESSAGE = "操作失败，请稍后重试。";
export const NETWORK_USER_ERROR_MESSAGE = "网络连接异常，请检查网络后重试。";

type ApiErrorClient = "web-admin" | "desktop-client" | "student-portal";
type ErrorMessageVariant = { text: string; clients: readonly ApiErrorClient[] };

const staff = ["web-admin", "desktop-client"] as const;
const portals = ["web-admin", "student-portal"] as const;

// 同一错误码只维护一个条目。不同客户端的恢复步骤不同时，在该条目内选择对应文案。
const sharedErrorMessages: Readonly<Record<string, readonly ErrorMessageVariant[]>> = {
  capture_duplicate_file: [{ text: "该文件已加入当前批次，无需重复导入。", clients: staff }],
  capture_invalid_input: [{ text: "采集信息有误，请检查后重试。", clients: staff }],
  capture_invalid_transition: [{ text: "当前采集状态不能执行此操作，请刷新页面查看最新状态。", clients: staff }],
  capture_not_found: [{ text: "采集记录不存在或已被删除。", clients: staff }],
  capture_operation_failed: [{ text: "采集操作失败，请稍后重试。", clients: staff }],
  capture_revision_conflict: [{ text: "采集记录已被其他操作更新，请刷新页面后重试。", clients: staff }],
  exam_not_collecting: [{ text: "当前考试尚未进入答卷采集阶段，请先完成考试准备并开始采集。", clients: staff }],
  resource_version_conflict: [{ text: "任务已被其他人更新，请刷新页面后重试。", clients: staff }],
  access_scope_missing: [{ text: "当前账号没有访问这些数据的权限。", clients: staff }],
  exam_not_found: [{ text: "考试不存在或已被删除。", clients: staff }],
  operation_in_progress: [{ text: "操作正在处理中，请稍后查看结果。", clients: staff }],
  unauthenticated: [{ text: "登录状态已失效，请重新登录。", clients: staff }],
  capture_progress_unavailable: [{ text: "服务器未返回扫描进度，请确认网关版本后重试。", clients: ["desktop-client"] }],
  invalid_credentials: [
    { text: "学校或登录信息不正确。", clients: ["web-admin"] },
    { text: "学校代码、账号或密码不正确。", clients: ["desktop-client"] },
    { text: "学校代码、账号或密码不正确，请核对学校发放的登录信息。", clients: ["student-portal"] },
  ],
  password_change_required: [{ text: "首次登录需要先修改学校发放的初始密码。", clients: portals }],
  current_password_invalid: [
    { text: "当前密码不正确，请重新输入。", clients: ["web-admin"] },
    { text: "当前初始密码不正确，请重新输入。", clients: ["student-portal"] },
  ],
  password_unchanged: [
    { text: "新密码不能与当前密码相同。", clients: ["web-admin"] },
    { text: "新密码不能与初始密码相同。", clients: ["student-portal"] },
  ],
  weak_password: [
    { text: "密码长度不足：普通账号至少 8 个字符，管理员至少 12 个字符。", clients: ["web-admin"] },
    { text: "新密码至少8个字符，且不能全部为空格或超过长度上限。", clients: ["student-portal"] },
  ],
  password_changed_concurrently: [{ text: "密码已在其他会话修改，请退出后使用新密码重新登录。", clients: portals }],
  login_rate_limited: [
    { text: "尝试次数过多，请稍后重试。", clients: ["web-admin"] },
    { text: "登录尝试过于频繁，请稍后再试；如忘记密码，请联系学校管理员。", clients: ["student-portal"] },
  ],
};

const httpErrorMessages: Readonly<Record<string, string>> = {
  400: "提交内容有误，请检查后重试。",
  401: "登录状态已失效，请重新登录。",
  403: "当前账号没有执行此操作的权限。",
  404: "请求的内容不存在或已被删除。",
  409: "当前数据状态已发生变化，请刷新后重试。",
  413: "上传内容过大，请调整文件后重试。",
  415: "文件格式不受支持，请更换文件后重试。",
  422: "提交内容暂时无法处理，请检查设置后重试。",
  428: "请先完成身份验证，再重新执行该操作。",
  429: "操作过于频繁，请稍后再试。",
};

export function lookupErrorMessage<Message>(catalog: Readonly<Record<string, Message>>, key?: string): Message | undefined {
  // 错误码来自响应。原型属性没有公开文案，按未知错误处理。
  return key && Object.prototype.hasOwnProperty.call(catalog, key) ? catalog[key] : undefined;
}

export function getSharedApiErrorMessage(code?: string, client?: ApiErrorClient): string | undefined {
  return lookupErrorMessage(sharedErrorMessages, code)?.find(({ clients }) => !client || clients.includes(client))?.text;
}

export function getHttpApiErrorMessage(status?: number): string {
  if (status && status >= 500 && status <= 599) return "系统暂时无法完成操作，请稍后重试。";
  return lookupErrorMessage(httpErrorMessages, status?.toString()) ?? DEFAULT_USER_ERROR_MESSAGE;
}

export function getDesktopApiErrorMessage(code?: string, status?: number): string {
  return getSharedApiErrorMessage(code, "desktop-client") ?? getHttpApiErrorMessage(status);
}

export function getSafeUserText(value: unknown, fallback: string): string {
  // 这里只判断是否有可读中文。返回值仍应作为普通文本渲染。
  return typeof value === "string" && /[\u3400-\u9fff]/u.test(value) ? value : fallback;
}

export function describeUserError(
  error: unknown,
  describeApiError: (code: string, status: number) => string,
  fallback?: string,
): string {
  // API 失败按公开错误码翻译。允许显示中文原文的规则只适用于本地错误。
  if (isApiClientError(error)) return describeApiError(error.code, error.status);
  if (error instanceof TypeError && /failed to fetch|fetch failed|network(?:error| request failed| disconnected)|load failed/i.test(error.message)) {
    return NETWORK_USER_ERROR_MESSAGE;
  }
  if (error instanceof DOMException && error.name === "AbortError") return "操作已取消，请重新发起。";
  return getSafeUserText(error instanceof Error ? error.message : undefined, getSafeUserText(fallback, DEFAULT_USER_ERROR_MESSAGE));
}

function isApiClientError(error: unknown): error is { status: number; code: string } {
  if (!error || typeof error !== "object") return false;
  const candidate = error as { name?: unknown; status?: unknown; code?: unknown };
  return (candidate.name === "ApiClientError" || candidate.name === "PortalApiError")
    && typeof candidate.status === "number"
    && typeof candidate.code === "string";
}
