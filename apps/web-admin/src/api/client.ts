import { ApiClientError as SharedApiClientError, createEduGradeTransport, createSessionExpiryMonitor, createSSEParser, getWebAdminApiErrorMessage, type ApiErrorPayload as SharedApiErrorPayload, type ServerSentEvent, type TransportErrorDetails } from "@edugrade/auth-client";
export { getPaperImportUserMessage, getSafeUserText, getUserErrorMessage } from "./userError";

export const RECENT_AUTH_REQUIRED_EVENT = "edugrade:recent-auth-required";
export { parseRetryAfterSeconds, SESSION_EXPIRED_EVENT } from "@edugrade/auth-client";

export interface ApiErrorPayload extends SharedApiErrorPayload {
  providers?: Array<{
    key: string;
    display_name: string;
  }>;
  validation?: import("./modelApiConfig").ManagedAPIProbeResult;
}

export const ApiClientError = SharedApiClientError<ApiErrorPayload>;
export type ApiClientError = InstanceType<typeof ApiClientError>;

export interface ApiClientOptions {
  baseUrl?: string;
  getToken?: () => string | null;
}

export class ApiClient {
  private readonly baseUrl: string;
  private readonly getToken?: () => string | null;
  private readonly sessionExpiry = createSessionExpiryMonitor();
  private readonly transport = createEduGradeTransport({
    url: (path) => this.url(path),
    authMode: "cookie-csrf",
    getToken: () => this.getToken?.() ?? null,
    createError: toError,
    watchSession: (path, credentials) => this.sessionExpiry.watch(path, credentials),
    onRecentAuthRequired: () => {
      if (typeof window !== "undefined") window.dispatchEvent(new Event(RECENT_AUTH_REQUIRED_EVENT));
    },
    // 旧同步导出返回 CSV，附键会使网关拒绝超过 2 MiB 的响应。
    requiresIdempotency: (path, method) => method !== "POST" || path.split("?", 1)[0] !== "/api/v1/audit-logs/export",
  });

  constructor(options: ApiClientOptions = {}) {
    this.baseUrl = normalizeBaseUrl(options.baseUrl ?? import.meta.env.VITE_API_BASE_URL ?? "");
    this.getToken = options.getToken;
  }

  setSession(active: boolean, locked = false) {
    if (active) this.sessionExpiry.activate(locked);
    else this.sessionExpiry.clear();
  }

  url(path: string): string {
    return `${this.baseUrl}${path}`;
  }

  request<T>(path: string, init: RequestInit = {}): Promise<T> {
    return this.transport.request<T>(path, init);
  }

  upload<T>(path: string, body: FormData, onProgress: (percent: number) => void): Promise<T> {
    return this.transport.upload<T>(path, body, onProgress);
  }

  async requestBlob(path: string, init: RequestInit = {}) {
    const response = await this.transport.send(path, init);
    return {
      blob: await response.blob(),
      contentType: response.headers.get("Content-Type") ?? "application/octet-stream",
      filename: filenameFromDisposition(response.headers.get("Content-Disposition")),
      watermark: response.headers.get("X-EduGrade-Watermark") ?? undefined
    };
  }

  async requestEventStream<T>(path: string, init: RequestInit, onEvent: (event: T, frame: ServerSentEvent) => void): Promise<void> {
    const headers = new Headers(init.headers);
    headers.set("Content-Type", "application/json");
    const response = await this.transport.send(path, { ...init, headers }, "text/event-stream");
    if (!response.body) throw new Error("对话流不可用");
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    const parser = createSSEParser((frame) => {
      if (frame.data) onEvent(JSON.parse(frame.data) as T, frame);
    });
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        parser.append(decoder.decode(value, { stream: true }));
      }
      parser.append(decoder.decode());
      if (parser.hasIncompleteFrame()) {
        throw new Error("对话流意外中断");
      }
    } finally {
      await reader.cancel().catch(() => undefined);
      reader.releaseLock();
    }
  }
}

function toError({ status, code: originalCode, message, payload, retryAfterSeconds }: TransportErrorDetails): ApiClientError {
  // 旧网关路由固定报错映射为兼容码，业务记录的 404 保留原有含义。
  const code = status === 404 && originalCode === "not_found" && message === "route not found"
    ? "route_not_found" : originalCode;
  return new ApiClientError(status, code, getWebAdminApiErrorMessage(code, status), payload, retryAfterSeconds);
}

export const apiClient = new ApiClient();

export function normalizeBaseUrl(value: string) {
  const trimmed = value.trim();
  let end = trimmed.length;
  // 只去掉尾部斜杠，保留空地址的同源请求及相对地址；不用 URL 解析改变现有路径语义。
  while (end > 0 && trimmed[end - 1] === "/") end -= 1;
  return trimmed.slice(0, end);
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
