import { afterEach, describe, expect, it, vi } from "vitest";
import {
  type AccountProfile,
  completeActivation,
  completeRecovery,
  type DeviceSession,
  getAccountProfile,
  updateAccountProfile,
  listSecurityEvents,
  listSessions,
  lockCurrentSession,
  login,
  logoutAll,
  reauthenticate,
  revokeSession,
  verifyActivation,
  verifyRecovery,
} from "./auth";
import { getOnboardingReadiness } from "./onboarding";

afterEach(() => vi.unstubAllGlobals());

describe("browser accounts on the generated client", () => {
  const loginInput = { identifier: "synthetic-user", password: "synthetic-password", public_device: true };
  const oneTimeInput = { token: "synthetic-one-time-token", password: "synthetic-password" };
  const profile: AccountProfile = {
    id: "user-1", username: "synthetic-user", display_name: "示例账号", phone_masked: "138****0000",
    employee_no: "", school_id: "school-1", teaching_subjects: [], roles: ["teacher"],
  };

  it.each([
    { path: "/api/v1/auth/login", run: () => login(loginInput), body: loginInput },
    { path: "/api/v1/auth/activation/verify", run: () => verifyActivation(oneTimeInput.token), body: { token: oneTimeInput.token } },
    { path: "/api/v1/auth/activation/complete", run: () => completeActivation(oneTimeInput), body: oneTimeInput },
    { path: "/api/v1/auth/recovery/verify", run: () => verifyRecovery(oneTimeInput.token), body: { token: oneTimeInput.token } },
    { path: "/api/v1/auth/recovery/complete", run: () => completeRecovery(oneTimeInput), body: oneTimeInput },
    { path: "/api/v1/auth/reauthenticate", run: () => reauthenticate(oneTimeInput.password), body: { password: oneTimeInput.password } },
    { path: "/api/v1/auth/profile", run: getAccountProfile, body: undefined, response: { profile } },
    { path: "/api/v1/auth/security-events", run: listSecurityEvents, body: undefined },
    { path: "/api/v1/onboarding/readiness", run: getOnboardingReadiness, body: undefined },
  ])("preserves the browser request for $path", async ({ path, run, body, response = { marker: "original response" } }) => {
    const fetch = vi.fn().mockResolvedValue(Response.json(response));
    vi.stubGlobal("fetch", fetch);

    await expect(run()).resolves.toEqual(response);
    expect(fetch).toHaveBeenCalledTimes(1);
    const [url, options] = fetch.mock.calls[0]!;
    expect(url).toBe(path);
    expect(options.credentials).toBe("include");
    expect(options.method).toBe(body ? "POST" : "GET");
    if (body) {
      expect(JSON.parse(options.body)).toEqual(body);
      expect(options.headers.get("X-EduGrade-CSRF")).toBe("1");
    } else {
      expect(options.body).toBeUndefined();
      expect(options.headers.has("X-EduGrade-CSRF")).toBe(false);
    }
    expect(options.headers.has("Idempotency-Key")).toBe(false);
  });

  it("用当前会话更新本人资料，携带防伪头且不发送被掩码的号码作为新号码", async () => {
    const body = {
      display_name: "新姓名", employee_no: "", expected_display_name: profile.display_name,
      expected_employee_no: "", expected_phone_masked: profile.phone_masked,
    };
    const response = { profile: { ...profile, display_name: "新姓名" }, login_identity_changed: false };
    const request = vi.fn().mockResolvedValue(Response.json(response));
    vi.stubGlobal("fetch", request);
    await expect(updateAccountProfile(body)).resolves.toEqual(response);
    expect(request).toHaveBeenCalledOnce();
    const [url, options] = request.mock.calls[0]!;
    expect(url).toBe("/api/v1/auth/profile");
    expect(options.method).toBe("PATCH");
    expect(options.credentials).toBe("include");
    expect(options.headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(options.headers.has("Idempotency-Key")).toBe(false);
    expect(JSON.parse(options.body)).toEqual(body);
  });

  it("lists the current device and sends bodyless session changes with browser CSRF only", async () => {
    const session: DeviceSession = {
      id: "device/1 %", session_type: "public_device", device_name: "公共电脑", current: true,
      created_at: "2026-12-01T12:00:00Z", last_seen_at: "2026-12-01T12:05:00Z", expires_at: "2026-12-01T13:00:00Z",
    };
    const other = { ...session, id: "other/2 %", current: false };
    const listing = { sessions: [session, other] };
    const all = { status: "logged_out_all", revoked_count: 3 };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(listing))
      .mockResolvedValueOnce(Response.json({ status: "revoked" }))
      .mockResolvedValueOnce(Response.json(all));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listSessions()).resolves.toEqual(listing);
    await expect(revokeSession(other.id)).resolves.toEqual({ status: "revoked" });
    // 过期但尚未撤销的记录也可能计入总数，不能用可见设备数推算结果。
    await expect(logoutAll()).resolves.toEqual(all);
    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method, init?.body])).toEqual([
      ["/api/v1/auth/sessions", "GET", undefined],
      ["/api/v1/auth/sessions/other%2F2%20%25", "DELETE", undefined],
      ["/api/v1/auth/logout-all", "POST", undefined],
    ]);
    for (const [, init] of fetchMock.mock.calls) {
      const headers = new Headers(init?.headers);
      expect(init?.credentials).toBe("include");
      expect(headers.get("X-EduGrade-CSRF")).toBe(init?.method === "GET" ? null : "1");
      expect(headers.has("Idempotency-Key")).toBe(false);
    }
  });

  it("surfaces missing devices and an expired session when logging out all devices", async () => {
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json({ error: { code: "session_not_found" } }, { status: 404 }))
      .mockResolvedValueOnce(Response.json({ error: { code: "unauthenticated" } }, { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(revokeSession("gone")).rejects.toMatchObject({ status: 404, code: "session_not_found" });
    await expect(logoutAll()).rejects.toMatchObject({ status: 401, code: "unauthenticated" });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("preserves the reauthentication error and page-exit lock transport", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json({ error: { code: "invalid_credentials" } }, { status: 401 }))
      .mockResolvedValueOnce(Response.json({ status: "locked" }));
    vi.stubGlobal("fetch", fetch);

    await expect(reauthenticate(oneTimeInput.password)).rejects.toMatchObject({ status: 401, code: "invalid_credentials" });
    await expect(lockCurrentSession()).resolves.toEqual({ status: "locked" });
    expect(fetch.mock.calls[1]?.[0]).toBe("/api/v1/auth/lock");
    expect(fetch.mock.calls[1]?.[1]).toMatchObject({ method: "POST", credentials: "include", keepalive: true });
  });
});
