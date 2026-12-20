import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient, apiClient, ApiClientError, parseRetryAfterSeconds, RECENT_AUTH_REQUIRED_EVENT, SESSION_EXPIRED_EVENT } from "./client";
import { uploadFileWithProgress } from "./files";

afterEach(() => {
  apiClient.setSession(false);
  vi.unstubAllGlobals();
});

describe("web API diagnostics", () => {
  it.each([
    { path: "/api/v1/audit-logs/export?action=user.updated", key: undefined, expected: null },
    { path: "/api/v1/audit-logs/export", key: "audit-export-replay", expected: "audit-export-replay" },
    { path: "/api/v1/exams/exam-1/reports/export", key: undefined, expected: expect.any(String) },
  ])("sets the expected key and keeps CSRF for $path", async ({ path, key, expected }) => {
    const fetchMock = vi.fn().mockResolvedValue(new Response("id\n1\n"));
    vi.stubGlobal("fetch", fetchMock);

    await new ApiClient().requestBlob(path, { method: "POST", headers: key ? { "Idempotency-Key": key } : undefined });

    const init = fetchMock.mock.calls[0]?.[1];
    expect(init.headers.get("Idempotency-Key")).toEqual(expected);
    expect(init.headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(init.credentials).toBe("include");
  });

  it.each([
    ["route_not_found", "route not found", "route_not_found", "当前功能的服务尚未更新，请联系管理员更新服务后重试。"],
    ["not_found", "route not found", "route_not_found", "当前功能的服务尚未更新，请联系管理员更新服务后重试。"],
    ["not_found", "template not found", "not_found", "请求的内容不存在或已被删除。"]
  ])("distinguishes missing routes from missing records: %s / %s", async (code, message, expectedCode, expectedMessage) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: { code, message }, request_id: "route-diagnostic"
    }), { status: 404, headers: { "Content-Type": "application/json" } })));
    await expect(new ApiClient().request("/api/v1/test")).rejects.toMatchObject({
      status: 404, code: expectedCode, message: expectedMessage, requestId: "route-diagnostic"
    });
  });

  it("parses chat events across network chunk boundaries", async () => {
    const bytes = new TextEncoder().encode('data: {"type":"reasoning","delta":"思考"}\n\ndata: {"type":"content","delta":"答案"}\n\n');
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(bytes.slice(0, 29));
        controller.enqueue(bytes.slice(29, 46));
        controller.enqueue(bytes.slice(46));
        controller.close();
      }
    });
    const fetchMock = vi.fn().mockResolvedValue(new Response(body, { headers: { "Content-Type": "text/event-stream" } }));
    vi.stubGlobal("fetch", fetchMock);
    const events: Array<{ type: string; delta: string }> = [];
    await new ApiClient({ baseUrl: "https://grading.example.edu" }).requestEventStream("/api/v1/ai-chat/completions/stream", {
      method: "POST", body: "{}"
    }, (event) => events.push(event as { type: string; delta: string }));
    expect(events).toEqual([{ type: "reasoning", delta: "思考" }, { type: "content", delta: "答案" }]);
    expect(fetchMock.mock.calls[0]?.[1]?.headers.get("Accept")).toBe("text/event-stream");
  });

  it("combines multiline data and ignores heartbeats with mixed SSE line endings", async () => {
    const encoder = new TextEncoder();
    const frames = [
      ": heartbeat\r",
      "\n\r\nevent: message\rdata: {\"type\":\r",
      'data: "content",\ndata: "delta":"一：二"}\r',
      "\n\r",
      "\n: final heartbeat",
    ];
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        for (const frame of frames) controller.enqueue(encoder.encode(frame));
        controller.close();
      }
    });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(body)));
    const onEvent = vi.fn();
    await new ApiClient().requestEventStream("/api/v1/ai-chat/completions/stream", { method: "POST" }, onEvent);
    expect(onEvent).toHaveBeenCalledExactlyOnceWith(
      { type: "content", delta: "一：二" },
      expect.objectContaining({ type: "message", lastEventId: "", retryMs: undefined }),
    );
  });

  it("retains stream IDs and retry hints, resets event names and never replays chat POSTs", async () => {
    const payload = [
      "id: turn-7\nretry: 1500\n\n",
      "event: delta\ndata: 1\n\n",
      "id: invalid\0value\nretry: +5\ndata: 2\n\n",
      "id\nevent: done\ndata: 3\n\n",
    ].join("");
    const fetchMock = vi.fn().mockResolvedValue(new Response(payload));
    vi.stubGlobal("fetch", fetchMock);
    const onEvent = vi.fn();
    await new ApiClient().requestEventStream("/api/v1/ai-chat/completions/stream", { method: "POST" }, onEvent);
    expect(onEvent.mock.calls).toEqual([
      [1, { data: "1", type: "delta", lastEventId: "turn-7", retryMs: 1500 }],
      [2, { data: "2", type: "message", lastEventId: "turn-7", retryMs: 1500 }],
      [3, { data: "3", type: "done", lastEventId: "", retryMs: 1500 }],
    ]);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it.each(['data: {"type":"done"}\r\n', 'dat'])("reports an unfinished SSE frame at EOF: %j", async (tail) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(tail)));
    const onEvent = vi.fn();
    await expect(new ApiClient().requestEventStream(
      "/api/v1/ai-chat/completions/stream", { method: "POST" }, onEvent
    )).rejects.toThrow("对话流意外中断");
    expect(onEvent).not.toHaveBeenCalled();
  });

  it("preserves request, trace and field context from the shared error envelope", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: { code: "invalid_exam", message: "internal detail" },
      request_id: "req-web-1",
      trace_id: "trace-web-1",
      field_errors: { name: ["required"] },
      validation: { status_code: 429, error_code: "api_rate_limited" },
    }), { status: 400, headers: { "Content-Type": "application/json" } })));
    const client = new ApiClient({ baseUrl: "https://grading.example.edu" });

    const error = await client.request("/api/v1/exams", { method: "POST", body: "{}" }).catch((value) => value);

    expect(error).toBeInstanceOf(ApiClientError);
    expect(error).toMatchObject({
      status: 400,
      code: "invalid_exam",
      requestId: "req-web-1",
      traceId: "trace-web-1",
      fieldErrors: { name: ["required"] },
      payload: { validation: { status_code: 429, error_code: "api_rate_limited" } }
    });
  });

  it("announces that a sensitive action needs recent authentication", async () => {
    const dispatchEvent = vi.fn();
    vi.stubGlobal("window", { dispatchEvent });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
      error: { code: "recent_auth_required", message: "internal detail" }
    }), { status: 428, headers: { "Content-Type": "application/json" } })));
    const client = new ApiClient({ baseUrl: "https://grading.example.edu" });

    const error = await client.request("/api/v1/users/user-1/status", { method: "PATCH", body: "{}" }).catch((value) => value);

    expect(error).toMatchObject({ status: 428, code: "recent_auth_required" });
    expect(dispatchEvent).toHaveBeenCalledTimes(1);
    expect(dispatchEvent.mock.calls[0]?.[0]).toMatchObject({ type: RECENT_AUTH_REQUIRED_EVENT });
  });

  it("在真实上传入口保留文件表单和请求头，并仅通知当前会话的 401", async () => {
    const dispatchEvent = vi.fn();
    vi.stubGlobal("window", { dispatchEvent });
    const uploads: FileUploadRequest[] = [];
    class FileUploadRequest {
      readonly headers = new Headers();
      readonly upload = {};
      readonly open = vi.fn();
      withCredentials = false;
      status = 401;
      responseText = JSON.stringify({ error: { code: "unauthenticated", message: "服务端内部详情" }, trace_id: "upload-trace" });
      getResponseHeader() { return null; }
      onload?: () => void;
      body?: FormData;
      setRequestHeader(key: string, value: string) { this.headers.set(key, value); }
      send(body: FormData) { this.body = body; uploads.push(this); }
    }
    vi.stubGlobal("XMLHttpRequest", FileUploadRequest);
    const sendFile = () => uploadFileWithProgress(new File(["sample"], "sheet.pdf"), { owner_type: "exam", exam_id: "exam-1" }, vi.fn());

    apiClient.setSession(true);
    const oldUpload = sendFile();
    const [oldRequest] = uploads;
    expect(oldRequest.open).toHaveBeenCalledWith("POST", apiClient.url("/api/v1/files"));
    expect(oldRequest.body?.get("exam_id")).toBe("exam-1");
    expect(oldRequest.headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(oldRequest.headers.get("Idempotency-Key")).toEqual(expect.any(String));
    expect(oldRequest.withCredentials).toBe(true);

    // 先换会话，再让旧上传返回，旧的 401 仍拒绝原请求，但不能注销新会话。
    apiClient.setSession(true);
    const activeUpload = sendFile();
    oldRequest.onload?.();
    await expect(oldUpload).rejects.toMatchObject({ status: 401, traceId: "upload-trace", message: "登录状态已失效，请重新登录。" });
    expect(dispatchEvent).not.toHaveBeenCalled();
    uploads[1].onload?.();
    await expect(activeUpload).rejects.toBeInstanceOf(ApiClientError);
    expect(dispatchEvent).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ type: SESSION_EXPIRED_EVENT }));
  });
});

describe("web session expiry", () => {
  it("waits for an active session and keeps credential errors on their forms", async () => {
    const dispatchEvent = vi.fn();
    vi.stubGlobal("window", { dispatchEvent });
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const client = new ApiClient();
    const rejectWith401 = async (path: string, code: string) => {
      fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ error: { code } }), { status: 401 }));
      await expect(client.request(path)).rejects.toMatchObject({ status: 401, code });
    };

    await rejectWith401("/api/v1/auth/me", "unauthenticated");
    client.setSession(true);
    await rejectWith401("/api/v1/auth/login", "invalid_credentials");
    await rejectWith401("/api/v1/auth/logout", "unauthenticated");
    await rejectWith401("/api/v1/auth/password", "current_password_invalid");
    await rejectWith401("/api/v1/auth/reauthenticate", "reauthentication_failed");
    expect(dispatchEvent).not.toHaveBeenCalled();

    await rejectWith401("/api/v1/auth/profile", "unauthenticated");
    expect(dispatchEvent).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ type: SESSION_EXPIRED_EVENT }));
  });

  it("keeps the public computer locked unless the unlock endpoint rejects the session", async () => {
    const dispatchEvent = vi.fn();
    vi.stubGlobal("window", { dispatchEvent });
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ error: { code: "unauthenticated" } }), { status: 401 })));
    const client = new ApiClient();
    client.setSession(true, true);

    await expect(client.request("/api/v1/exams")).rejects.toMatchObject({ status: 401 });
    expect(dispatchEvent).not.toHaveBeenCalled();
    await expect(client.request("/api/v1/auth/reauthenticate")).rejects.toMatchObject({ status: 401 });
    expect(dispatchEvent).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ type: SESSION_EXPIRED_EVENT }));
  });
});

describe("Retry-After recovery delay", () => {
  it("accepts both delay seconds and HTTP dates", () => {
    const now = Date.parse("2026-09-07T00:00:00Z");
    expect(parseRetryAfterSeconds("15", now)).toBe(15);
    expect(parseRetryAfterSeconds("Mon, 07 Sep 2026 00:00:30 GMT", now)).toBe(30);
  });

  it("ignores missing, invalid and elapsed delays", () => {
    const now = Date.parse("2026-09-07T00:00:00Z");
    for (const value of [null, "", "invalid", "-1", "0", "Mon, 07 Sep 2026 00:00:00 GMT"]) {
      expect(parseRetryAfterSeconds(value, now)).toBeUndefined();
    }
  });
});
