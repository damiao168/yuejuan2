// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useDesktopSession } from "./useDesktopSession";

const auth = vi.hoisted(() => ({
  login: vi.fn(),
  logout: vi.fn(),
  getCurrentUser: vi.fn()
}));
const durable = vi.hoisted(() => ({
  bindDurableSession: vi.fn(),
  clearDurableSession: vi.fn()
}));
vi.mock("../../api/auth", () => auth);
vi.mock("../../lib/durableStore", () => durable);
vi.mock("../../lib/localRuntime", () => ({
  isTauriRuntime: () => false,
  loadStoredCredentials: vi.fn(),
  saveStoredCredentials: vi.fn(),
  deleteStoredCredentials: vi.fn()
}));

function unauthorizedResponse() {
  return new Response(JSON.stringify({ error: { code: "unauthenticated" } }), { status: 401 });
}

describe("desktop session lifecycle", () => {
  let root: Root;
  let container: HTMLDivElement;
  let current: ReturnType<typeof useDesktopSession>;

  beforeEach(() => {
    vi.clearAllMocks();
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    auth.login.mockResolvedValue({
      access_token: "active-bearer",
      expires_at: "2030-01-01T00:00:00Z",
      user: { id: "user-1", tenant_id: "tenant-1", username: "admin", tenant_code: "demo" }
    });
    durable.bindDurableSession.mockResolvedValue("scope-1");
    durable.clearDurableSession.mockResolvedValue(undefined);
    auth.logout.mockResolvedValue({ status: "logged_out" });
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => { root.unmount(); });
    container.remove();
    vi.unstubAllGlobals();
  });

  async function mountAndLogin() {
    function Probe() {
      current = useDesktopSession("http://localhost:8080", vi.fn().mockResolvedValue(undefined));
      return null;
    }
    await act(async () => { root.render(<Probe />); });
    await act(async () => { await current.handleLogin(); });
    expect(current.token).toBe("active-bearer");
  }

  it("clears the current desktop identity and native lease once across concurrent 401s", async () => {
    await mountAndLogin();
    vi.stubGlobal("fetch", vi.fn(async () => unauthorizedResponse()));

    await act(async () => {
      await Promise.allSettled([
        current.client.request("/api/v1/review-tasks"),
        current.client.requestBlob("/api/v1/files/file-1/download")
      ]);
    });

    expect(current.token).toBeNull();
    expect(current.user).toBeNull();
    expect(current.expiresAt).toBeNull();
    expect(current.durableScopeKey).toBe("");
    expect(current.sessionExpired).toBe(true);
    expect(current.authError).toBe("登录状态已失效，请重新登录");
    expect(durable.clearDurableSession).toHaveBeenCalledTimes(2);
    expect(auth.logout).not.toHaveBeenCalled();
  });

  it("does not invalidate a new login when the previous bearer receives a delayed 401", async () => {
    await mountAndLogin();
    let resolveOldRequest!: (response: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((resolve) => { resolveOldRequest = resolve; })));

    const oldRequest = current.client.request("/api/v1/review-tasks").catch((error) => error);
    auth.login.mockResolvedValueOnce({
      access_token: "new-bearer",
      expires_at: "2030-01-01T00:00:00Z",
      user: { id: "user-2", tenant_id: "tenant-2", username: "other", tenant_code: "other" }
    });
    durable.bindDurableSession.mockResolvedValueOnce("scope-2");
    await act(async () => { await current.handleLogin(); });
    await act(async () => { resolveOldRequest(unauthorizedResponse()); await oldRequest; });

    expect(current.token).toBe("new-bearer");
    expect(current.user?.id).toBe("user-2");
    expect(current.durableScopeKey).toBe("scope-2");
    expect(current.sessionExpired).toBe(false);
    expect(durable.clearDurableSession).toHaveBeenCalledTimes(2);
  });

  it("discards an online identity mismatch even when native cleanup fails", async () => {
    await mountAndLogin();
    auth.getCurrentUser.mockResolvedValueOnce({ user: { id: "other-user", tenant_id: "other-tenant" } });
    durable.clearDurableSession.mockRejectedValueOnce(new Error("native clear failed"));
    await act(async () => { await current.handleCheckSession(); });
    expect(current.token).toBeNull();
    expect(current.user).toBeNull();
    expect(current.durableScopeKey).toBe("");
    expect(current.authError).toContain("服务端身份已变化");
  });

  it("revokes the active bearer before clearing local state", async () => {
    await mountAndLogin();
    auth.logout.mockImplementation(async (client) => {
      expect(client.authorizationHeader()).toBe("Bearer active-bearer");
      expect(current.token).toBe("active-bearer");
      return { status: "logged_out" };
    });
    await act(async () => { await current.handleLogout(); });
    expect(auth.logout).toHaveBeenCalledOnce();
    expect(current.token).toBeNull();
    expect(current.authError).toBeNull();
  });

  it("clears local state and reports an unconfirmed revocation when offline", async () => {
    await mountAndLogin();
    auth.logout.mockRejectedValue(new Error("network unavailable"));
    await act(async () => { await current.handleLogout(); });
    expect(current.token).toBeNull();
    expect(durable.clearDurableSession).toHaveBeenCalledTimes(2);
    expect(current.authError).toContain("会话吊销");
  });
});
