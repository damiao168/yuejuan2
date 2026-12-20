import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import App from "./App";
import { leaveForUnifiedLogin } from "./loginEntry";
import { deferredResponse, installApi, jsonResponse, makeResult, resultRoute, studentUser } from "./test/studentAppBatch8Fixtures";

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

it("独立学生域同源登录，保留考试深链并防止重复提交", async () => {
  vi.stubEnv("VITE_STUDENT_STANDALONE_LOGIN", "true");
  window.history.replaceState(null, "", "/student/exams/exam-1?school=S053");
  const pendingLogin = deferredResponse();
  const calls = installApi((call) => {
    if (call.url.pathname === "/api/v1/auth/me") return jsonResponse({ error: { code: "unauthenticated" } }, 401);
    if (call.url.pathname === "/api/v1/auth/login") return pendingLogin.promise;
    return resultRoute(call, makeResult());
  });
  render(<App />);
  expect(await screen.findByRole("heading", { name: "学生登录" })).toBeTruthy();
  expect(screen.getByLabelText("学校代码")).toHaveProperty("value", "S053");
  fireEvent.change(screen.getByLabelText("账号"), { target: { value: " student01 " } });
  fireEvent.change(screen.getByLabelText("密码"), { target: { value: "synthetic-password" } });
  const submit = screen.getByRole("button", { name: "登录" });
  const form = submit.closest("form");
  if (!form) throw new Error("login button is outside the form");
  fireEvent.submit(form);
  fireEvent.submit(form);
  const logins = calls.filter((call) => call.url.pathname === "/api/v1/auth/login");
  expect(logins).toHaveLength(1);
  expect(logins[0]?.url.origin).toBe("http://portal.test");
  expect(logins[0]?.init.credentials).toBe("include");
  expect(JSON.parse(String(logins[0]?.init.body))).toEqual({
    tenant_code: "S053",
    username: "student01",
    password: "synthetic-password",
    public_device: true,
  });
  pendingLogin.resolve(jsonResponse({ user: studentUser }));
  await screen.findByText(studentUser.display_name);
  await waitFor(() => expect(calls.some(({ url }) => url.pathname === "/api/v1/student/exams/exam-1/result")).toBe(true));
  expect(window.location.pathname).toBe("/student/exams/exam-1");
  expect(leaveForUnifiedLogin).not.toHaveBeenCalled();
});

it("独立端凭据失败后提示并清空密码，已登录的初始密码用户仍需改密", async () => {
  vi.stubEnv("VITE_STUDENT_STANDALONE_LOGIN", "true");
  window.history.replaceState(null, "", "/student/?tenant=S053");
  let failed = true;
  const calls = installApi(({ url }) => {
    if (url.pathname === "/api/v1/auth/me") return jsonResponse({ error: { code: "unauthenticated" } }, 401);
    if (url.pathname === "/api/v1/auth/login") {
      return failed
        ? jsonResponse({ error: { code: "invalid_credentials" } }, 401)
        : jsonResponse({ user: { ...studentUser, must_change_password: true } });
    }
    return undefined;
  });
  render(<App />);
  await screen.findByRole("heading", { name: "学生登录" });
  fireEvent.change(screen.getByLabelText("账号"), { target: { value: "student01" } });
  fireEvent.change(screen.getByLabelText("密码"), { target: { value: "wrong-password" } });
  fireEvent.click(screen.getByRole("button", { name: "登录" }));
  expect((await screen.findByRole("alert")).textContent).toContain("学校代码、账号或密码不正确");
  expect(screen.getByLabelText("密码")).toHaveProperty("value", "");
  failed = false;
  fireEvent.change(screen.getByLabelText("密码"), { target: { value: "initial-password" } });
  fireEvent.click(screen.getByRole("button", { name: "登录" }));
  await screen.findByRole("heading", { name: "首次登录请修改密码" });
  expect(calls.some(({ url }) => url.pathname.startsWith("/api/v1/student/"))).toBe(false);
});
