// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { OfflineAccess } from "../../lib/durableStore";
import type { RememberedDesktopAccount } from "../../lib/localRuntime";
import { useDesktopSession } from "./useDesktopSession";

const auth = vi.hoisted(() => ({ login: vi.fn(), logout: vi.fn(), getCurrentUser: vi.fn() }));
const durable = vi.hoisted(() => ({
  bindDurableSession: vi.fn(), clearDurableSession: vi.fn(),
  authorizeOfflineAccess: vi.fn(), revokeOfflineAccess: vi.fn(), unlockOfflineAccess: vi.fn()
}));
const runtime = vi.hoisted(() => ({
  isTauriRuntime: vi.fn(), listRememberedDesktopAccounts: vi.fn(), loadStoredCredentials: vi.fn(), saveStoredCredentials: vi.fn(), deleteStoredCredentials: vi.fn()
}));
vi.mock("../../api/auth", () => auth);
vi.mock("../../lib/durableStore", () => durable);
vi.mock("../../lib/localRuntime", () => runtime);

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((finish) => { resolve = finish; });
  return { promise, resolve };
}

function offlineGrant(): OfflineAccess {
  return {
    server: "https://school.example", tenantId: "tenant-1", actorId: "user-1",
    tenantCode: "school", username: "teacher", displayName: "教师",
    authorizedAt: "2026-10-10T00:00:00Z", expiresAt: "2030-01-01T00:00:00Z"
  };
}

function rememberedAccount(actorId = "user-1", username = "teacher"): RememberedDesktopAccount {
  const grant = { ...offlineGrant(), actorId, username };
  return { id: actorId, serverUrl: grant.server, tenantCode: grant.tenantCode, username,
    scope: { server: grant.server, tenantId: grant.tenantId, actorId }, savedLogin: true, offlineAccess: grant };
}

describe("desktop login persistence boundaries", () => {
  let root: Root;
  let host: HTMLDivElement;
  let current: ReturnType<typeof useDesktopSession>;
  const logEvent = vi.fn();

  beforeEach(() => {
    vi.resetAllMocks();
    window.sessionStorage.clear();
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    runtime.isTauriRuntime.mockReturnValue(true);
    runtime.listRememberedDesktopAccounts.mockResolvedValue([]);
    runtime.loadStoredCredentials.mockResolvedValue(null);
    runtime.saveStoredCredentials.mockResolvedValue(undefined);
    runtime.deleteStoredCredentials.mockResolvedValue(undefined);
    durable.bindDurableSession.mockResolvedValue("scope-1");
    durable.clearDurableSession.mockResolvedValue(undefined);
    durable.authorizeOfflineAccess.mockResolvedValue(offlineGrant());
    durable.revokeOfflineAccess.mockResolvedValue(undefined);
    auth.login.mockResolvedValue({
      token_type: "Bearer", access_token: "online-token", expires_at: "2030-01-01T00:00:00Z",
      user: { id: "user-1", tenant_id: "tenant-1", tenant_code: "school", username: "teacher", display_name: "教师" }
    });
    auth.logout.mockResolvedValue({ status: "logged_out" });
    logEvent.mockResolvedValue(undefined);
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    host.remove();
  });

  async function mount() {
    function Probe() {
      current = useDesktopSession("https://school.example", logEvent);
      return null;
    }
    await act(async () => root.render(<Probe />));
  }

  it("publishes the authenticated identity only after its local lease is bound", async () => {
    await mount();
    const lease = deferred<string>();
    durable.bindDurableSession.mockReturnValueOnce(lease.promise);
    await act(async () => {
      current.setTenantCode(" school "); current.setUsername(" teacher ");
      current.setPassword("password"); current.setRememberLogin(true); current.setEnableOfflineAccess(true);
    });
    let pending!: Promise<boolean>;
    await act(async () => { pending = current.handleLogin(); });
    expect(auth.login).toHaveBeenCalledWith(expect.objectContaining({ baseUrl: "https://school.example" }), {
      tenant_code: "school", username: "teacher", password: "password"
    });
    expect(current.token).toBeNull(); expect(current.user).toBeNull();
    expect(durable.authorizeOfflineAccess).not.toHaveBeenCalled();
    expect(runtime.saveStoredCredentials).not.toHaveBeenCalled();
    await act(async () => { lease.resolve("bound-lease"); expect(await pending).toBe(true); });
    expect(durable.authorizeOfflineAccess).toHaveBeenCalledWith(expect.objectContaining({ actorId: "user-1", tenantId: "tenant-1" }), "bound-lease");
    expect(runtime.saveStoredCredentials).toHaveBeenCalledWith({
      server_url: "https://school.example", tenant_code: " school ", username: " teacher ", password: "password"
    }, { server: "https://school.example", tenantId: "tenant-1", actorId: "user-1" }, "bound-lease", false);
    expect(durable.authorizeOfflineAccess.mock.invocationCallOrder[0]).toBeLessThan(runtime.saveStoredCredentials.mock.invocationCallOrder[0]);
    expect(current.token).toBe("online-token"); expect(current.durableScopeKey).toBe("bound-lease");
    expect(current.password).toBe("");
  });

  it.each([true, false])("keeps online login and continues credential storage when offline grant update fails with allowOffline=%s", async (allowOffline) => {
    await mount();
    const update = allowOffline ? durable.authorizeOfflineAccess : durable.revokeOfflineAccess;
    update.mockRejectedValueOnce(new Error("offline store unavailable"));
    await act(async () => { current.setEnableOfflineAccess(allowOffline); current.setRememberLogin(true); });
    await act(async () => { expect(await current.handleLogin()).toBe(true); });
    expect(current.offlineAccessMessage).toBe("本机离线授权保存失败；重启后需联网登录。");
    expect(current.token).toBe("online-token"); expect(current.durableScopeKey).toBe("scope-1");
    expect(runtime.saveStoredCredentials).toHaveBeenCalledOnce();
    expect(durable.clearDurableSession).toHaveBeenCalledOnce();
    expect(current.authError).toBeNull();
    expect(logEvent).toHaveBeenLastCalledWith("info", "login succeeded", "teacher@school");
  });

  it.each(["save", "delete"] as const)("retains the online identity after a system credential %s failure", async (action) => {
    await mount();
    const operation = action === "save" ? runtime.saveStoredCredentials : runtime.deleteStoredCredentials;
    operation.mockRejectedValueOnce(new Error("credential store unavailable"));
    await act(async () => current.setRememberLogin(action === "save"));
    await act(async () => { expect(await current.handleLogin()).toBe(true); });
    expect(operation).toHaveBeenCalledOnce();
    expect(current.credentialStoreMessage).toBe(action === "save"
      ? "系统凭据库保存失败；未写入其他本地存储。" : "系统凭据清除失败。");
    expect(current.credentialStoreReady).toBe(action === "delete");
    expect(current.token).toBe("online-token"); expect(current.user?.id).toBe("user-1");
    expect(current.durableScopeKey).toBe("scope-1"); expect(current.authError).toBeNull();
    expect(durable.clearDurableSession).toHaveBeenCalledOnce();
  });

  it("discards a startup credential read that completes after manual login", async () => {
    const stored = deferred<RememberedDesktopAccount[]>();
    runtime.listRememberedDesktopAccounts.mockReturnValueOnce(stored.promise);
    await mount();
    await act(async () => current.setUsername("teacher"));
    await act(async () => { expect(await current.handleLogin()).toBe(true); });
    await act(async () => stored.resolve([rememberedAccount("old-user", "old-user")]));
    expect(auth.login).toHaveBeenCalledOnce();
    expect(current.serverUrl).toBe("https://school.example"); expect(current.username).toBe("teacher");
    expect(current.user?.id).toBe("user-1"); expect(current.offlineAccess).toBeNull();
    expect(current.rememberLogin).toBe(false);
  });

  it("keeps saved passwords out of the startup index and loads only the selected account", async () => {
    const selected = rememberedAccount();
    runtime.listRememberedDesktopAccounts.mockResolvedValue([rememberedAccount("other", "different"), selected]);
    runtime.loadStoredCredentials.mockResolvedValue({ server_url: selected.serverUrl, tenant_code: "school", username: "teacher", password: "password" });
    await mount();
    expect(current.selectedAccount).toBeUndefined();
    expect(runtime.loadStoredCredentials).not.toHaveBeenCalled();
    expect(auth.login).not.toHaveBeenCalled();

    await act(async () => current.selectRememberedAccount(selected.id));
    await act(async () => { expect(await current.handleSavedLogin()).toBe(true); });
    expect(runtime.loadStoredCredentials).toHaveBeenCalledExactlyOnceWith(selected.id);
    expect(durable.bindDurableSession).toHaveBeenCalledExactlyOnceWith(selected.serverUrl, "tenant-1", "user-1");
    expect(current.user?.id).toBe("user-1");
  });

  it("rejects a saved login returned for a reassigned account before opening its local data", async () => {
    const old = rememberedAccount("reassigned-user");
    runtime.listRememberedDesktopAccounts.mockResolvedValue([old]);
    runtime.loadStoredCredentials.mockResolvedValue({ server_url: old.serverUrl, tenant_code: "school", username: "teacher", password: "password" });
    await mount();
    expect(current.authError).toContain("账号不一致");
    expect(auth.logout).toHaveBeenCalledOnce();
    expect(durable.bindDurableSession).not.toHaveBeenCalled();
    expect(durable.authorizeOfflineAccess).not.toHaveBeenCalled();
    expect(current.token).toBeNull();
  });

  it("forgets only the selected account and leaves the second account available", async () => {
    const selected = rememberedAccount();
    const other = rememberedAccount("other", "different");
    runtime.listRememberedDesktopAccounts.mockResolvedValueOnce([selected, other]).mockResolvedValueOnce([other]);
    await mount();
    await act(async () => current.selectRememberedAccount(selected.id));
    await act(async () => current.handleForgetStoredLogin());
    expect(runtime.deleteStoredCredentials).toHaveBeenCalledExactlyOnceWith({ id: selected.id });
    expect(durable.revokeOfflineAccess).toHaveBeenCalledExactlyOnceWith(selected.scope, undefined);
    expect(current.rememberedAccounts).toEqual([other]);
    expect(current.offlineAccess).toBeNull();
  });

  it("migrates a legacy password after authentication without changing another offline grant", async () => {
    const legacy = { ...rememberedAccount(), id: "legacy", scope: null, offlineAccess: null };
    const other = { ...rememberedAccount("other"), savedLogin: false };
    const credentials = { server_url: legacy.serverUrl, tenant_code: "school", username: "teacher", password: "password" };
    runtime.listRememberedDesktopAccounts.mockResolvedValue([legacy, other]);
    runtime.loadStoredCredentials.mockResolvedValue(credentials);
    await mount();
    await act(async () => current.selectRememberedAccount(legacy.id));
    await act(async () => { expect(await current.handleSavedLogin()).toBe(true); });
    expect(runtime.saveStoredCredentials).toHaveBeenCalledExactlyOnceWith(credentials, rememberedAccount().scope, "scope-1", true);
    expect(durable.revokeOfflineAccess).not.toHaveBeenCalled();
    expect(durable.authorizeOfflineAccess).not.toHaveBeenCalled();
  });

  it("stops a late offline grant result after logout before credential persistence", async () => {
    await mount();
    const grant = deferred<OfflineAccess>();
    durable.authorizeOfflineAccess.mockReturnValueOnce(grant.promise);
    await act(async () => { current.setEnableOfflineAccess(true); current.setRememberLogin(true); });
    let pending!: Promise<boolean>;
    // 授权保存仍在等待时退出；迟到结果不能恢复离线身份，也不能继续保存这次登录的密码。
    await act(async () => { pending = current.handleLogin(); });
    expect(current.token).toBe("online-token");
    await act(async () => { await current.handleLogout(); });
    await act(async () => { grant.resolve(offlineGrant()); expect(await pending).toBe(false); });
    expect(current.token).toBeNull(); expect(current.user).toBeNull(); expect(current.offlineAccess).toBeNull();
    expect(current.durableScopeKey).toBe(""); expect(runtime.saveStoredCredentials).not.toHaveBeenCalled();
    expect(logEvent).not.toHaveBeenCalledWith("info", "login succeeded", expect.any(String));
  });

  it("does not carry a workbench grant or opt-in into another manually entered account", async () => {
    await mount();
    await act(async () => current.setEnableOfflineAccess(true));
    await act(async () => { expect(await current.handleLogin()).toBe(true); });
    expect(current.offlineAccess).toEqual(offlineGrant());

    await act(async () => current.setUsername("second-teacher"));
    expect(current.enableOfflineAccess).toBe(false);
    auth.login.mockRejectedValueOnce(new Error("synthetic login failure"));
    await act(async () => { expect(await current.handleLogin()).toBe(false); });
    expect(current.offlineAccess).toBeNull();
    expect(current.user).toBeNull();
    expect(durable.authorizeOfflineAccess).toHaveBeenCalledOnce();
  });
});
