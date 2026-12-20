import assert from "node:assert/strict";
import { test } from "node:test";
import { ApiClientError, createEduGradeTransport, normalizeApiError, readTransportError, readUploadError } from "./src/transport.ts";
import { getDesktopApiErrorMessage } from "./src/errorMessages.ts";
import { newPasswordProblem, passwordMinimumForRoles } from "./src/passwordPolicy.ts";

const createError = ({ status, code, payload, retryAfterSeconds }) => {
  return new ApiClientError(status, code, getDesktopApiErrorMessage(code, status), payload, retryAfterSeconds);
};

test("Cookie 命令复用显式幂等键，公开凭据设置和请求信号传给 fetch", async (t) => {
  const mock = t.mock.method(globalThis, "fetch", async () => new Response(null, { status: 204 }));
  const transport = createEduGradeTransport({ url: (path) => "/proxy" + path, authMode: "cookie-csrf", createError });
  const signal = new AbortController().signal;
  assert.equal(await transport.request("/api/v1/exams/x", {
    method: "PATCH", body: "{}", headers: { "Idempotency-Key": "saved-command" }, signal,
  }), undefined);
  const [url, init] = mock.mock.calls[0].arguments;
  assert.equal(url, "/proxy/api/v1/exams/x");
  assert.equal(init.credentials, "include");
  assert.equal(init.signal, signal);
  assert.equal(init.headers.get("Idempotency-Key"), "saved-command");
  assert.equal(init.headers.get("X-EduGrade-CSRF"), "1");
  assert.equal(init.headers.get("Content-Type"), "application/json");
  await transport.request("/api/v1/auth/logout", { method: "POST", credentials: "omit" });
  const [, logout] = mock.mock.calls[1].arguments;
  assert.equal(logout.credentials, "omit");
  assert.equal(logout.headers.has("Idempotency-Key"), false);
});

test("Bearer 请求保留错误追踪和重试时间，按发出请求时的身份处置错误", async (t) => {
  const callbacks = [];
  let currentToken = "old";
  const mock = t.mock.method(globalThis, "fetch", async () => {
    currentToken = "new";
    return new Response('{"error":{"code":"rate_limited"},"trace_id":"trace-1"}', {
      status: 429, headers: { "Retry-After": "30" },
    });
  });
  const transport = createEduGradeTransport({
    url: (path) => path, authMode: "bearer", getToken: () => currentToken, createError,
    watchSession: (path, credentials, token) => (error) => callbacks.push({ path, credentials, token, error }),
  });
  await assert.rejects(transport.request("/api/v1/exams", { method: "POST", body: new FormData() }), {
    status: 429, code: "rate_limited", traceId: "trace-1", retryAfterSeconds: 30,
  });
  const [{ token, error }] = callbacks;
  assert.equal(token, "Bearer old");
  assert.equal(error.status, 429);
  const [, init] = mock.mock.calls[0].arguments;
  assert.equal(init.headers.get("Authorization"), "Bearer old");
  assert.equal(init.headers.has("Content-Type"), false);
  assert.equal(init.headers.has("X-EduGrade-CSRF"), false);
  assert.equal(init.headers.has("Idempotency-Key"), true);
});

test("近期认证只响应该错误码，通用错误文案拒绝继承的属性", async (t) => {
  const replies = [
    Response.json({ error: { code: "some_other_precondition" } }, { status: 428 }),
    Response.json({ error: { code: "recent_auth_required" } }, { status: 428 }),
  ];
  t.mock.method(globalThis, "fetch", async () => replies.shift());
  const callback = t.mock.fn();
  const transport = createEduGradeTransport({
    url: (path) => path, authMode: "cookie-csrf", createError, onRecentAuthRequired: callback,
  });
  await assert.rejects(transport.request("/api/v1/exams"), { status: 428 });
  await assert.rejects(transport.request("/api/v1/exams"), { status: 428 });
  assert.equal(callback.mock.callCount(), 1);
  for (const code of ["constructor", "__proto__", "toString", "csrf_validation_failed"]) {
    assert.equal(getDesktopApiErrorMessage(code, 403), "当前账号没有执行此操作的权限。");
  }
  assert.equal(getDesktopApiErrorMessage("unauthenticated", 401), "登录状态已失效，请重新登录。");
});

test("Fetch 和带上传进度的 XHR 统一解析嵌套错误、追踪字段和重试时间", async () => {
  const payload = { error: { code: "capture_revision_conflict", message: "私有故障详情" }, code: "legacy_code",
    conflict_revision: 4, request_id: "req-1", trace_id: "trace-1", field_errors: { exam: ["required"] } };
  const fetchDetail = await readTransportError(Response.json(payload, { status: 409, headers: { "Retry-After": "15" } }));
  const uploadDetail = readUploadError({ status: 409, responseText: JSON.stringify(payload), getResponseHeader: () => "15" });
  assert.deepEqual(fetchDetail, uploadDetail);
  const { status, code, retryAfterSeconds } = uploadDetail;
  const error = new ApiClientError(status, code, getDesktopApiErrorMessage(code, status), uploadDetail.payload, retryAfterSeconds);
  assert.equal(error.message, "采集记录已被其他操作更新，请刷新页面后重试。");
  assert.equal(error.requestId, "req-1");
  assert.equal(error.traceId, "trace-1");
  assert.equal(error.conflictRevision, 4);
  assert.deepEqual(error.fieldErrors, { exam: ["required"] });
  assert.equal(error.retryAfterSeconds, 15);
});

test("上传进度请求使用共享头部，错误交由统一的认证回调处理", async (t) => {
  const uploads = [];
  class UploadRequest {
    headers = new Headers();
    upload = {};
    open(method, url) { Object.assign(this, { method, url }); }
    setRequestHeader(key, value) { this.headers.set(key, value); }
    getResponseHeader(key) { return key === "Retry-After" ? "18" : null; }
    send(body) { uploads.push({ xhr: this, body }); }
    respond(status, code) {
      this.status = status;
      this.responseText = JSON.stringify({ error: { code }, request_id: "upload-1" });
      this.onload();
    }
  }
  const original = Object.getOwnPropertyDescriptor(globalThis, "XMLHttpRequest");
  Object.defineProperty(globalThis, "XMLHttpRequest", { configurable: true, value: UploadRequest });
  t.after(() => {
    if (original) Object.defineProperty(globalThis, "XMLHttpRequest", original);
    else delete globalThis.XMLHttpRequest;
  });
  const recentAuth = t.mock.fn();
  const sessionCheck = t.mock.fn();
  const progress = t.mock.fn();
  const body = new FormData();
  const transport = createEduGradeTransport({
    url: (path) => path, authMode: "cookie-csrf", createError,
    watchSession: () => sessionCheck, onRecentAuthRequired: recentAuth,
  });
  const filePath = "/api/v1/files";
  const upload = transport.upload(filePath, body, progress);
  const [{ xhr, body: sentBody }] = uploads;
  assert.equal(sentBody, body);
  assert.equal(xhr.url, filePath);
  assert.equal(xhr.method, "POST");
  assert.equal(xhr.withCredentials, true);
  assert.equal(xhr.headers.get("Accept"), "application/json");
  assert.equal(xhr.headers.get("X-EduGrade-CSRF"), "1");
  assert.equal(xhr.headers.has("Idempotency-Key"), true);
  assert.equal(xhr.headers.has("Content-Type"), false);
  xhr.upload.onprogress({ lengthComputable: true, loaded: 10, total: 10 });
  assert.deepEqual(progress.mock.calls[0].arguments, [100]);
  xhr.respond(428, "recent_auth_required");
  await assert.rejects(upload, { status: 428, code: "recent_auth_required", requestId: "upload-1", retryAfterSeconds: 18 });
  assert.equal(recentAuth.mock.callCount(), 1);

  const legacy = createEduGradeTransport({
    url: (path) => path, authMode: "bearer", getToken: () => "desktop", createError,
    watchSession: (path, credentials, authorization) => {
      assert.equal(path, filePath);
      assert.equal(credentials, undefined);
      assert.equal(authorization, "Bearer desktop");
      return sessionCheck;
    },
  });
  const legacyUpload = legacy.upload(filePath, body, progress, { requiresIdempotency: false });
  const legacyXhr = uploads[1].xhr;
  assert.equal(legacyXhr.withCredentials, false);
  assert.equal(legacyXhr.headers.get("Authorization"), "Bearer desktop");
  assert.equal(legacyXhr.headers.has("Idempotency-Key"), false);
  legacyXhr.respond(401, "unauthenticated");
  await assert.rejects(legacyUpload, { status: 401, code: "unauthenticated" });
  assert.equal(sessionCheck.mock.calls.at(-1).arguments[0].status, 401);
});

test("错误包只接受自有字符串字段，空响应或错误页仍可按 HTTP 状态解释", async () => {
  const inheritedCode = { code: "forbidden", message: "不应读取" };
  assert.equal(normalizeApiError(Object.create(inheritedCode)).code, "request_failed");
  assert.equal(normalizeApiError({ error: { code: 123 }, code: "invalid_credentials" }).code, "invalid_credentials");
  assert.equal(normalizeApiError({ error: [] }).code, "request_failed");
  assert.deepEqual(await readTransportError(new Response("<html>", { status: 503 })), {
    code: "request_failed", message: undefined, payload: {}, status: 503, retryAfterSeconds: undefined,
  });
});

test("密码规则区分字符数、UTF-8 字节数与管理员下限", () => {
  assert.equal(newPasswordProblem("😀".repeat(7)), "too_short");
  assert.equal(newPasswordProblem("😀".repeat(256)), undefined);
  assert.equal(newPasswordProblem("😀".repeat(256) + "a"), "too_long");
  assert.equal(newPasswordProblem(" ".repeat(12)), "whitespace_only");
  assert.equal(newPasswordProblem("abcd1234", passwordMinimumForRoles(["teacher", "school_admin"])), "too_short");
  assert.equal(newPasswordProblem("abcd1234", passwordMinimumForRoles(["student"])), undefined);
});
