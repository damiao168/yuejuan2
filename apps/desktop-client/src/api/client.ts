import { ApiClientError, createEduGradeTransport, getDesktopApiErrorMessage, isSessionExpiryResponse, readTransportError, type TransportErrorDetails } from "@edugrade/auth-client";
import { EduGradeApi } from "@edugrade/sdk";

export { ApiClientError, type ApiErrorPayload } from "@edugrade/auth-client";
export type { SystemStatusResponse as SystemStatus } from "@edugrade/sdk";

export interface DesktopApiClientOptions {
  baseUrl: string;
  getToken?: () => string | null;
  onSessionExpired?: () => void;
}

export class DesktopApiClient {
  private readonly baseUrl: string;
  private readonly getToken?: () => string | null;
  private readonly onSessionExpired?: () => void;
  private readonly transport = createEduGradeTransport({
    url: (path) => this.url(path),
    authMode: "bearer",
    getToken: () => this.getToken?.() ?? null,
    createError: toError,
    watchSession: (path, _credentials, authorization) => this.watchSessionExpiry(path, authorization ?? null),
  });

  constructor(options: DesktopApiClientOptions) {
    this.baseUrl = normalizeBaseUrl(options.baseUrl);
    this.getToken = options.getToken;
    this.onSessionExpired = options.onSessionExpired;
  }

  url(path: string): string {
    if (!path.startsWith("/") || path.startsWith("//")) {
      throw new Error("API path must be a same-server absolute path");
    }
    return `${this.baseUrl}${path}`;
  }

  authorizationHeader(): string | null {
    const token = this.getToken?.();
    return token ? `Bearer ${token}` : null;
  }

  /** 只报告本次请求携带令牌时的 401，普通请求和上传共用此判断。 */
  watchSessionExpiry(path: string, authorization: string | null) {
    return (error: ApiClientError) => {
      if (!authorization || authorization !== this.authorizationHeader() || !isSessionExpiryResponse(path, error)) return;
      this.onSessionExpired?.();
    };
  }

  request<T>(path: string, init: RequestInit = {}): Promise<T> {
    return this.transport.request<T>(path, init);
  }

  upload<T>(path: string, body: FormData, onProgress: (percent: number) => void): Promise<T> {
    // 保留桌面旧直传的无幂等头行为。扫描队列使用按偏移确认的分片协议。
    return this.transport.upload<T>(path, body, onProgress, { requiresIdempotency: false });
  }

  async health() {
    // 登录前只检查网关连通性，不调用需要 system:read 的系统诊断。
    return new EduGradeApi(this).getGatewayHealth();
  }

  async systemStatus() {
    return new EduGradeApi(this).getSystemStatus();
  }

  async requestBlob(path: string, init: RequestInit = {}) {
    const response = await this.transport.send(path, init);
    return {
      blob: await response.blob(),
      contentType: response.headers.get("Content-Type") ?? "application/octet-stream",
      filename: filenameFromDisposition(response.headers.get("Content-Disposition"))
    };
  }
}

export function normalizeBaseUrl(value: string) {
  const trimmed = trimTrailingSlashes(value.trim());
  if (!trimmed) {
    throw new Error("API 服务端地址不能为空");
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error("API 服务端地址格式无效");
  }
  if (parsed.username || parsed.password) {
    throw new Error("API 服务端地址不能包含用户名或密码");
  }
  if (parsed.search || parsed.hash) {
    throw new Error("API 服务端地址不能包含查询参数或片段");
  }
  if (parsed.protocol !== "https:" && !(parsed.protocol === "http:" && isLoopbackHost(parsed.hostname))) {
    throw new Error("远程 API 必须使用 HTTPS；HTTP 仅允许本机开发地址");
  }
  return trimTrailingSlashes(parsed.toString());
}

function trimTrailingSlashes(value: string): string {
  // 只从末尾移除 ASCII /，保留协议和路径内部的斜杠；两处调用仍分别位于 URL 校验前后。
  let end = value.length;
  while (end > 0 && value[end - 1] === "/") {
    end -= 1;
  }
  return value.slice(0, end);
}

function isLoopbackHost(hostname: string) {
  const normalized = hostname.replace(/^\[|\]$/g, "").toLowerCase();
  if (normalized === "localhost" || normalized === "::1") return true;
  // URL 已规范化 IP；HTTP 例外只接受完整的 127/8 地址，不能把 127. 开头的远程域名当成本机。
  const octets = normalized.split(".");
  return octets.length === 4 && octets[0] === "127" && octets.every(octet => /^\d{1,3}$/.test(octet) && Number(octet) <= 255);
}

export async function apiClientErrorFromResponse(response: Response): Promise<ApiClientError> {
  return toError(await readTransportError(response));
}

function toError({ status, code, payload, retryAfterSeconds }: TransportErrorDetails): ApiClientError {
  // 页面展示本地文案，追踪号和冲突信息独立传递。
  return new ApiClientError(status, code, getDesktopApiErrorMessage(code, status), payload, retryAfterSeconds);
}

function filenameFromDisposition(disposition: string | null): string | undefined {
  if (!disposition) {
    return undefined;
  }
  const utf8Match = /filename\*=UTF-8''([^;]+)/i.exec(disposition);
  if (utf8Match?.[1]) {
    try {
      return decodeURIComponent(utf8Match[1]);
    } catch {
      return utf8Match[1];
    }
  }
  const plainMatch = /filename="?([^";]+)"?/i.exec(disposition);
  return plainMatch?.[1];
}
