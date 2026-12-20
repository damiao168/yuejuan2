export interface ApiErrorPayload {
  error?: { code?: string; message?: string };
  code?: string;
  message?: string;
  request_id?: string;
  trace_id?: string;
  field_errors?: Record<string, string[]>;
  conflict_revision?: number;
}

export class ApiClientError<Payload extends ApiErrorPayload = ApiErrorPayload> extends Error {
  readonly status: number;
  readonly code: string;
  readonly payload: Payload;
  readonly retryAfterSeconds?: number;
  readonly requestId?: string;
  readonly traceId?: string;
  readonly fieldErrors?: Record<string, string[]>;
  readonly conflictRevision?: number;

  constructor(
    status: number,
    code: string,
    message: string,
    payload: Payload = {} as Payload,
    retryAfterSeconds?: number,
  ) {
    super(message);
    this.name = "ApiClientError";
    this.status = status;
    this.code = code;
    this.payload = payload;
    this.retryAfterSeconds = retryAfterSeconds;
    this.requestId = payload.request_id;
    this.traceId = payload.trace_id;
    this.fieldErrors = payload.field_errors;
    this.conflictRevision = payload.conflict_revision;
  }
}

interface TransportOptions<Failure extends ApiClientError> {
  url: (path: string) => string;
  authMode: "cookie-csrf" | "bearer";
  getToken?: () => string | null;
  createError: (failure: TransportErrorDetails) => Failure;
  watchSession?: (path: string, credentials?: RequestCredentials, authorization?: string | null) => (error: Failure) => void;
  onRecentAuthRequired?: () => void;
  requiresIdempotency?: (path: string, method: string) => boolean;
}

const writeMethods = new Set(["POST", "PUT", "PATCH", "DELETE"]);

export function createEduGradeTransport<Failure extends ApiClientError>(options: TransportOptions<Failure>) {
  function prepare(path: string, init: RequestInit, accept?: string, requiresIdempotency = true) {
    const method = (init.method ?? "GET").toUpperCase();
    const headers = new Headers(init.headers);
    if (accept) headers.set("Accept", accept);
    if (accept === "application/json" && init.body && !headers.has("Content-Type") &&
        !(typeof FormData !== "undefined" && init.body instanceof FormData)) {
      headers.set("Content-Type", "application/json");
    }
    const credentials = init.credentials ?? (options.authMode === "cookie-csrf" ? "include" : undefined);
    const token = options.getToken?.();
    const authorization = token ? `Bearer ${token}` : null;
    if (authorization) headers.set("Authorization", authorization);
    if (writeMethods.has(method)) {
      if (options.authMode === "cookie-csrf" && !headers.has("X-EduGrade-CSRF")) {
        headers.set("X-EduGrade-CSRF", "1");
      }
      // 默认键只绑定本次请求。要恢复同一条业务命令，调用方必须传回原键。
      if (requiresIdempotency && !path.startsWith("/api/v1/auth/") && !headers.has("Idempotency-Key") &&
          (options.requiresIdempotency?.(path, method) ?? true)) {
        headers.set("Idempotency-Key", crypto.randomUUID());
      }
    }
    // 在发送前捕获原身份，旧会话的迟到错误不得注销新会话。
    const checkSession = options.watchSession?.(path, credentials, authorization);
    return {
      headers,
      credentials,
      reportFailure(details: TransportErrorDetails) {
        const failure = options.createError(details);
        if (failure.status === 428 && failure.code === "recent_auth_required") options.onRecentAuthRequired?.();
        checkSession?.(failure);
        return failure;
      },
    };
  }

  async function send(path: string, init: RequestInit = {}, accept?: string) {
    const { headers, credentials, reportFailure } = prepare(path, init, accept);
    const response = await fetch(options.url(path), { ...init, headers, ...(credentials ? { credentials } : {}) });
    if (!response.ok) {
      throw reportFailure(await readTransportError(response));
    }
    return response;
  }

  return {
    send,
    async request<T>(path: string, init?: RequestInit): Promise<T> {
      const response = await send(path, init, "application/json");
      return response.status === 204 ? undefined as T : response.json() as Promise<T>;
    },
    upload<T>(path: string, body: FormData, onProgress: (percent: number) => void, { requiresIdempotency = true } = {}): Promise<T> {
      // XHR 才提供上传进度。进度到 100% 时，仍须等到服务端确认结果。
      return new Promise((resolve, reject) => {
        const { headers, credentials, reportFailure } = prepare(path, { method: "POST", body }, "application/json", requiresIdempotency);
        const xhr = new XMLHttpRequest();
        xhr.open("POST", options.url(path));
        xhr.withCredentials = credentials === "include";
        headers.forEach((value, key) => xhr.setRequestHeader(key, value));
        xhr.upload.onprogress = (event) => {
          if (event.lengthComputable && event.total > 0) onProgress(Math.round((event.loaded / event.total) * 100));
        };
        xhr.onload = () => {
          if (xhr.status < 200 || xhr.status >= 300) {
            try {
              reject(reportFailure(readUploadError(xhr)));
            } catch (error) {
              reject(error);
            }
            return;
          }
          try {
            resolve(xhr.status === 204 ? undefined as T : JSON.parse(xhr.responseText) as T);
          } catch {
            reject(new ApiClientError(xhr.status, "invalid_response", "文件上传响应无法解析"));
          }
        };
        xhr.onerror = () => reject(new ApiClientError(0, "network_error", "文件上传网络错误"));
        xhr.send(body);
      });
    },
  };
}

/** 保留响应结构供业务判断。服务端原文只用于受控兼容判断，页面文案由客户端按错误码查找。 */
export function normalizeApiError<Payload extends ApiErrorPayload = ApiErrorPayload>(value: unknown) {
  const payload = (asErrorObject(value) ?? {}) as Payload;
  const envelope = asErrorObject(ownValue(payload, "error"));
  return {
    code: stringValue(ownValue(envelope, "code")) ?? stringValue(ownValue(payload, "code")) ?? "request_failed",
    message: stringValue(ownValue(envelope, "message")) ?? stringValue(ownValue(payload, "message")),
    payload,
  };
}

function asErrorObject(value: unknown): object | undefined {
  return value && typeof value === "object" && !Array.isArray(value) ? value : undefined;
}

function ownValue(value: object | undefined, key: string): unknown {
  return value && Object.prototype.hasOwnProperty.call(value, key) ? (value as Record<string, unknown>)[key] : undefined;
}

function stringValue(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined;
}

export type TransportErrorDetails = ReturnType<typeof normalizeApiError> & {
  status: number;
  retryAfterSeconds?: number;
};

export async function readTransportError(response: Response): Promise<TransportErrorDetails> {
  let value: unknown;
  try {
    value = await response.json();
  } catch {
    // 代理可能返回 HTML 或空响应。HTTP 状态和可解析的重试时间仍然有效。
  }
  return {
    ...normalizeApiError(value),
    status: response.status,
    retryAfterSeconds: parseRetryAfterSeconds(response.headers.get("Retry-After")),
  };
}

export function readUploadError(xhr: XMLHttpRequest): TransportErrorDetails {
  let value: unknown;
  try {
    value = JSON.parse(xhr.responseText);
  } catch {
    // 上传进度使用 XHR，也可能收到代理错误页，按同一套规则保留 HTTP 状态。
  }
  return {
    ...normalizeApiError(value),
    status: xhr.status,
    retryAfterSeconds: parseRetryAfterSeconds(xhr.getResponseHeader("Retry-After")),
  };
}

export function parseRetryAfterSeconds(value: string | null, now = Date.now()): number | undefined {
  if (!value) return undefined;
  const numeric = Number(value);
  const seconds = Number.isFinite(numeric) ? numeric : Math.ceil((Date.parse(value) - now) / 1000);
  return Number.isFinite(seconds) && seconds > 0 ? seconds : undefined;
}
