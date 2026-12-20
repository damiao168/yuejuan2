import assert from "node:assert/strict";
import { test } from "node:test";
import { createSessionExpiryMonitor, isSessionExpiryResponse } from "./src/sessionExpiry.ts";

const revoked = { status: 401, code: "unauthenticated" };

test("识别普通和未返回 JSON 的业务 401，排除表单、退出与公开接口", () => {
  assert.equal(isSessionExpiryResponse("/api/v1/exams", revoked), true);
  assert.equal(isSessionExpiryResponse("/api/v1/files/id/download", { status: 401 }), true);
  assert.equal(isSessionExpiryResponse("/api/v1/auth/password", revoked), true);
  assert.equal(isSessionExpiryResponse("/api/v1/auth/password", { status: 401, code: "current_password_invalid" }), false);
  assert.equal(isSessionExpiryResponse("/api/v1/auth/reauthenticate?mode=unlock", { status: 401, code: "reauthentication_failed" }), false);
  assert.equal(isSessionExpiryResponse("/api/v1/exams", { status: 403 }), false);
  for (const path of ["/health", "/api/v1/public/schools/S01", "/api/v1/auth/login", "/api/v1/auth/token",
    "/api/v1/auth/logout-all", "/api/v1/auth/logout?return_to=home", "/api/v1/auth/wechat/session",
    "/api/v1/auth/activation/verify", "/api/v1/auth/recovery/complete"]) {
    assert.equal(isSessionExpiryResponse(path, revoked), false, path);
  }
});

test("同一会话的并发 401 只通知一次，清理和迟到响应不能结束新会话", () => {
  let notifications = 0;
  const monitor = createSessionExpiryMonitor(() => { notifications += 1; });
  const unbound = monitor.watch("/api/v1/exams");
  const deactivateOld = monitor.activate();
  const old = monitor.watch("/api/v1/exams");
  monitor.activate();
  deactivateOld();
  unbound(revoked);
  old(revoked);
  const a = monitor.watch("/api/v1/student/exams");
  const b = monitor.watch("/api/v1/files/id/download");
  assert.equal(notifications, 0);
  a(revoked);
  b(revoked);
  assert.equal(notifications, 1);
  monitor.activate();
  b(revoked);
  monitor.watch("/api/v1/exams")(revoked);
  assert.equal(notifications, 2);
});

test("无凭据和锁定期间的业务 401 不处置会话，解锁入口被撤销时才通知", () => {
  let notifications = 0;
  const monitor = createSessionExpiryMonitor(() => { notifications += 1; });
  monitor.activate(true);
  monitor.watch("/api/v1/exams")(revoked);
  monitor.watch("/api/v1/auth/lock", "omit")(revoked);
  monitor.watch("/api/v1/auth/reauthenticate")({ status: 401, code: "reauthentication_failed" });
  assert.equal(notifications, 0);
  monitor.watch("/api/v1/auth/reauthenticate")(revoked);
  assert.equal(notifications, 1);
  monitor.activate();
  const request = monitor.watch("/api/v1/exams");
  monitor.clear();
  request(revoked);
  assert.equal(notifications, 1);
});
