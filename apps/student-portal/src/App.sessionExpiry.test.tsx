import { StrictMode } from "react";
import { act, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import App from "./App";
import { getResult, listPublishedExams, login, logout, SESSION_EXPIRED_EVENT } from "./api";
import { leaveForUnifiedLogin } from "./loginEntry";
import { deferredResponse, installApi, jsonResponse, makeResult, resultRoute, studentUser } from "./test/studentAppBatch8Fixtures";

const expired = () => jsonResponse({ error: { code: "unauthenticated" } }, 401);

afterEach(() => { vi.clearAllMocks(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

it("并发业务请求收到401只跳转一次，保留学校和考试路径", async () => {
  window.history.replaceState(null, "", "/student/exams/exam-1?school=S053");
  const list = deferredResponse();
  const result = deferredResponse();
  let revoked = false;
  const calls = installApi((call) => {
    if (call.url.pathname === "/api/v1/student/exams") return list.promise;
    if (call.url.pathname.endsWith("/result") && revoked) return result.promise;
    return resultRoute(call, makeResult());
  });
  const dispatch = vi.spyOn(window, "dispatchEvent");
  render(<StrictMode><App /></StrictMode>);
  await screen.findByLabelText(/^第 1 题，/);
  revoked = true;
  const reads = Promise.allSettled([listPublishedExams(), getResult("exam-1")]);
  // 代理可能给 401 返回纯文本。另一个已发请求稍后再返回，不能引起第二次跳转。
  await act(async () => list.resolve(new Response("proxy rejected request", { status: 401 })));
  expect(await screen.findByText("登录状态已失效，请重新登录")).toBeTruthy();
  await act(async () => {
    result.resolve(expired());
    await reads;
  });

  expect(screen.queryByText(studentUser.display_name)).toBeNull();
  expect(dispatch.mock.calls.filter(([event]) => event.type === SESSION_EXPIRED_EVENT)).toHaveLength(1);
  expect(leaveForUnifiedLogin).toHaveBeenCalledOnce();
  const target = new URL(vi.mocked(leaveForUnifiedLogin).mock.calls[0][0]);
  expect(target.searchParams.get("return_to")).toBe("/student/exams/exam-1?school=S053");
  expect(target.searchParams.get("session_expired")).toBe("1");
  expect(calls.some((call) => call.url.pathname === "/api/v1/auth/logout")).toBe(false);
});

it("旧账号正在等响应时登录新账号，旧401不会触发新会话重登", async () => {
  const late = deferredResponse();
  installApi((call) => call.url.pathname.endsWith("/result") ? late.promise : undefined);
  const oldView = render(<App />);
  await screen.findByText(studentUser.display_name);
  const oldRequest = getResult("exam-1").catch((reason: unknown) => reason);
  oldView.unmount();
  const nextUser = { ...studentUser, id: "student-user-2", display_name: "新账户" };
  installApi(undefined, nextUser);
  render(<App />);
  await screen.findByText(nextUser.display_name);

  await act(async () => {
    late.resolve(expired());
    await oldRequest;
  });

  expect(screen.getByText(nextUser.display_name)).toBeTruthy();
  expect(leaveForUnifiedLogin).not.toHaveBeenCalled();
});

it("错误登录凭据和退出接口的401继续由各自的调用方处理", async () => {
  installApi((call) => {
    if (call.url.pathname === "/api/v1/auth/login") return jsonResponse({ error: { code: "invalid_credentials" } }, 401);
    if (call.url.pathname === "/api/v1/auth/logout") return expired();
    return undefined;
  });
  render(<App />);
  await screen.findByText(studentUser.display_name);

  await expect(login({ tenant_code: "school-a", username: "student-001", password: "wrong" })).rejects.toMatchObject({ code: "invalid_credentials" });
  await expect(logout()).resolves.toBeUndefined();

  expect(screen.getByText(studentUser.display_name)).toBeTruthy();
  expect(leaveForUnifiedLogin).not.toHaveBeenCalled();
});
