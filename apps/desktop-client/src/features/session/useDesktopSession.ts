import { useDesktopSessionVerification } from "./useDesktopSessionVerification";
import { useDesktopLoginForm } from "./useDesktopLoginForm";
import { useDesktopCredentialStore, loginCredentialPersistence, type CredentialPersistence } from "./useDesktopCredentialStore";
import { useCallback, useEffect, useMemo, useRef, useState, type Dispatch, type SetStateAction } from "react";
import { login, logout } from "../../api/auth";
import { DesktopApiClient, normalizeBaseUrl } from "../../api/client";
import { getUserErrorMessage } from "../../api/userError";
import { authorizeOfflineAccess, bindDurableSession, clearDurableSession, revokeOfflineAccess, unlockOfflineAccess, type OfflineAccess } from "../../lib/durableStore";
import {
  deleteStoredCredentials,
  isTauriRuntime,
  listRememberedDesktopAccounts,
  loadStoredCredentials,
  type DesktopAccountScope,
  type RememberedDesktopAccount,
  type StoredDesktopCredentials
} from "../../lib/localRuntime";
import type { AuthUser, LocalLogEntry, LoginResult } from "../../types";

type LogEvent = (level: LocalLogEntry["level"], message: string, context?: string) => Promise<void>;
function sameAccount(left: DesktopAccountScope | null, right: DesktopAccountScope) {
  return left?.tenantId === right.tenantId && left.actorId === right.actorId && left.server === right.server;
}

function logoutErrorMessage(clearError: string | null, revokeError: string | null): string | null {
  // 本机清理失败优先显示；退出流程仍用原有日志记录未完整完成。
  if (clearError) return "本地保存的会话清理失败，请检查本机凭据存储。";
  if (revokeError) return "本机已退出，但服务端会话吊销未确认；请在账户安全页退出所有设备。";
  return null;
}

export function useDesktopSession(defaultServer: string, logEvent: LogEvent) {
  const { serverUrl, setServerUrl, confirmedServerUrl, setConfirmedServerUrl, tenantCode, setTenantCode,
    username, setUsername, password, setPassword, confirmServerUrl } = useDesktopLoginForm(defaultServer);
  const { rememberLogin, setRememberLogin, credentialStoreMessage, setCredentialStoreMessage,
    credentialStoreReady, setCredentialStoreReady, persistLoginCredentials } = useDesktopCredentialStore();
  const [token, publishToken] = useState<string | null>(null);
  const tokenRef = useRef<string | null>(null);
  const setToken = useCallback((nextToken: string | null) => {
    // 在 React 提交前先作废旧客户端，随后返回的并发 401 不能再清理或打断重登。
    tokenRef.current = nextToken;
    publishToken(nextToken);
  }, []);
  const [durableSessionKey, setDurableSessionKey] = useState<string | null>(null);
  const [authenticatedServerUrl, setAuthenticatedServerUrl] = useState<string | null>(null);
  const [expiresAt, setExpiresAt] = useState<string | null>(null);
  const [user, setUser] = useState<AuthUser | null>(null);
  const [authError, setAuthError] = useState<string | null>(null);
  const [sessionExpired, setSessionExpired] = useState(false);
  const [isLoggingIn, setIsLoggingIn] = useState(false);
  const [isLoggingOut, setIsLoggingOut] = useState(false);
  const [enableOfflineAccess, setEnableOfflineAccess] = useState(false);
  const [offlineAccess, setOfflineAccess] = useState<OfflineAccess | null>(null);
  const [offlineAccessMessage, setOfflineAccessMessage] = useState<string | null>(null);
  const [offlineUnlocked, setOfflineUnlocked] = useState(false);
  const [rememberedAccounts, setRememberedAccounts] = useState<RememberedDesktopAccount[]>([]);
  const [selectedAccountId, setSelectedAccountId] = useState<string | null>(null);
  const selectedAccount = rememberedAccounts.find((account) => account.id === selectedAccountId);
  const accountScopeRef = useRef<DesktopAccountScope | null>(null);
  const autoLoginStartedRef = useRef(false);
  const loginAttemptRef = useRef(0);
  // 退出和会话失效都会递增登录序号，阻止尚未完成的登录和身份检查回写。
  const logoutInProgressRef = useRef(false);
  const renewalInProgressRef = useRef(false);
  const renewalIdentityRef = useRef({ server: authenticatedServerUrl, tenantId: user?.tenant_id, actorId: user?.id, lease: durableSessionKey });
  renewalIdentityRef.current = { server: authenticatedServerUrl, tenantId: user?.tenant_id, actorId: user?.id, lease: durableSessionKey };

  const clearLocalIdentity = useCallback(() => {
    accountScopeRef.current = null;
    setToken(null);
    setUser(null);
    setDurableSessionKey(null);
    setAuthenticatedServerUrl(null);
    setExpiresAt(null);
    setOfflineUnlocked(false);
    setIsLoggingIn(false);
  }, [setToken]);

  const expireOnlineSession = useCallback((expiredToken: string | null) => {
    if (!expiredToken || expiredToken !== tokenRef.current || logoutInProgressRef.current) return;
    ++loginAttemptRef.current;
    clearLocalIdentity();
    setPassword("");
    setAuthError("登录状态已失效，请重新登录");
    setSessionExpired(true);
    // 原生层立即作废当前租约，稍后串行清理绑定；保存的扫描队列、草稿和离线授权仍可按账号恢复。
    void clearDurableSession().catch((error) => {
      void logEvent("warning", "expired session cleanup failed", getUserErrorMessage(error, "本地会话清理失败")).catch(() => undefined);
    });
  }, [clearLocalIdentity, logEvent, setPassword]);

  // 地址输入允许暂时为空或不完整；只有显式校验通过的地址才能改变网络客户端，避免渲染时抛错。
  const client = useMemo(() => new DesktopApiClient({
    baseUrl: authenticatedServerUrl ?? confirmedServerUrl,
    getToken: () => tokenRef.current === token ? token : null,
    onSessionExpired: () => expireOnlineSession(token)
  }), [authenticatedServerUrl, confirmedServerUrl, expireOnlineSession, token]);
  const refreshRememberedAccounts = useCallback(async (isCurrent: () => boolean, scope?: DesktopAccountScope) => {
    if (!isTauriRuntime()) return;
    try {
      const accounts = await listRememberedDesktopAccounts();
      if (!isCurrent()) return;
      setRememberedAccounts(accounts);
      if (scope) setSelectedAccountId(accounts.find((account) => sameAccount(account.scope, scope))?.id ?? null);
    } catch {
      // 保存和撤销已经各自返回结果；索引刷新失败不改变当前在线会话。
    }
  }, []);

  const syncLoginOfflineAccess = useCallback(async (
    credentials: StoredDesktopCredentials,
    result: LoginResult,
    sessionKey: string,
    allowOffline: boolean,
    isCurrent: () => boolean
  ) => {
    if (!isTauriRuntime()) return true;
    try {
      // 离线授权归属刚绑定的账号租约；保存失败只提示，保留已经建立的在线会话。
      // 密码自动登录与本机离线解密是两个独立选择，未启用离线解锁时撤销旧授权。
      if (allowOffline) {
        const access = await authorizeOfflineAccess({ server: credentials.server_url, tenantId: result.user.tenant_id, actorId: result.user.id,
          tenantCode: result.user.tenant_code, username: result.user.username, displayName: result.user.display_name,
          authorizedAt: new Date().toISOString(), expiresAt: result.expires_at }, sessionKey);
        if (!isCurrent()) return false;
        setOfflineAccess(access);
        setOfflineAccessMessage(`已允许本机离线解锁至 ${new Date(access.expiresAt).toLocaleString("zh-CN")}。授权只保护本机草稿，上传和获取任务仍须在线登录。`);
      } else {
        await revokeOfflineAccess({ server: credentials.server_url, tenantId: result.user.tenant_id, actorId: result.user.id }, sessionKey);
        if (!isCurrent()) return false;
        setOfflineAccess(null);
        setOfflineAccessMessage("本次未启用跨重启离线解锁；可勾选后重新登录建立授权。");
      }
    } catch (error) {
      // 退出或另一次登录会使本次授权结果失效，迟到的成功与失败都不更新新账号提示。
      if (!isCurrent()) return false;
      setOfflineAccessMessage(getUserErrorMessage(error, "本机离线授权保存失败；重启后需联网登录。"));
    }
    return true;
  }, []);

  const performLogin = useCallback(async (
    credentials: StoredDesktopCredentials,
    persistence: CredentialPersistence,
    options: { allowOffline?: boolean; expectedScope?: DesktopAccountScope | null; migrateLegacy?: boolean }
  ) => {
    try { credentials = { ...credentials, server_url: normalizeBaseUrl(credentials.server_url) }; }
    catch (error) { setAuthError(getUserErrorMessage(error, "学校服务器地址无效，请修改后重试。")); return false; }
    const attempt = ++loginAttemptRef.current;
    const isCurrent = () => attempt === loginAttemptRef.current;
    setAuthError(null);
    const previousScope = accountScopeRef.current;
    if (previousScope && (!options.expectedScope || !sameAccount(options.expectedScope, previousScope))) {
      // 切换账号失败后，登录页也不能沿用上一会话的快捷解锁入口。
      setOfflineAccess(null);
      setOfflineAccessMessage(null);
    }
    clearLocalIdentity();
    setIsLoggingIn(true);
    try {
      await clearDurableSession();
      if (attempt !== loginAttemptRef.current) return false;
      const result = await login(new DesktopApiClient({ baseUrl: credentials.server_url }), {
        tenant_code: credentials.tenant_code.trim(),
        username: credentials.username.trim(),
        password: credentials.password
      });
      if (!isCurrent()) return false;
      const scope = { server: credentials.server_url, tenantId: result.user.tenant_id, actorId: result.user.id };
      if (options.expectedScope && !sameAccount(options.expectedScope, scope)) {
        // 登录名可能已改绑到其他人；保存的密码只能恢复原账号。
        void logout(new DesktopApiClient({ baseUrl: scope.server, getToken: () => result.access_token })).catch(() => undefined);
        throw new Error("保存的登录信息与服务器返回的账号不一致，请手动登录。");
      }
      // 在线认证与本机账号绑定都完成后才发布身份，旧登录的结果不能安装到新账号。
      const sessionKey = await bindDurableSession(credentials.server_url, result.user.tenant_id, result.user.id);
      if (!isCurrent()) return false;
      accountScopeRef.current = scope;
      setServerUrl(credentials.server_url);
      setConfirmedServerUrl(credentials.server_url);
      setAuthenticatedServerUrl(credentials.server_url);
      setTenantCode(credentials.tenant_code.trim());
      setUsername(credentials.username.trim());
      setToken(result.access_token);
      setSessionExpired(false);
      setDurableSessionKey(sessionKey);
      setExpiresAt(result.expires_at);
      setUser(result.user);
      if (options.allowOffline !== undefined
        && !await syncLoginOfflineAccess(credentials, result, sessionKey, options.allowOffline, isCurrent)) return false;
      await persistLoginCredentials(credentials, persistence, scope, sessionKey, isCurrent, options.migrateLegacy);
      if (!isCurrent()) return false;
      await refreshRememberedAccounts(isCurrent, scope);
      if (!isCurrent()) return false;
      await logEvent("info", "login succeeded", `${result.user.username}@${result.user.tenant_code}`);
      // 日志也可能晚于会话失效，旧登录的成功结果不能再发起导航。
      return isCurrent();
    } catch (error) {
      if (attempt !== loginAttemptRef.current) return false;
      await clearDurableSession().catch(() => undefined);
      if (!isCurrent()) return false;
      const message = getUserErrorMessage(error, "登录请求失败");
      setAuthError(message);
      await logEvent("error", "login failed", message);
      return false;
    } finally {
      if (attempt === loginAttemptRef.current) {
        setPassword("");
        setIsLoggingIn(false);
      }
    }
  }, [clearLocalIdentity, logEvent, persistLoginCredentials, refreshRememberedAccounts, syncLoginOfflineAccess, setConfirmedServerUrl, setPassword, setServerUrl, setTenantCode, setToken, setUsername]);

  const handleLogin = useCallback(() => logoutInProgressRef.current ? Promise.resolve(false) : performLogin(
    { server_url: serverUrl, tenant_code: tenantCode, username, password },
    loginCredentialPersistence(rememberLogin, credentialStoreReady),
    { allowOffline: enableOfflineAccess, expectedScope: selectedAccount?.scope }
  ), [credentialStoreReady, enableOfflineAccess, password, performLogin, rememberLogin, selectedAccount, serverUrl, tenantCode, username]);

  const publishRememberedSelection = useCallback((account: RememberedDesktopAccount | undefined) => {
    setSelectedAccountId(account?.id ?? null);
    setPassword("");
    setRememberLogin(account?.savedLogin ?? false);
    const access = account?.offlineAccess ?? null;
    setOfflineAccess(access);
    setEnableOfflineAccess(Boolean(access));
    setOfflineAccessMessage(access
      ? `本机可解锁 ${access.username}（${access.tenantCode}）的已保存草稿，有效至 ${new Date(access.expiresAt).toLocaleString("zh-CN")}。`
      : null);
    if (account) {
      setServerUrl(account.serverUrl);
      setTenantCode(account.tenantCode);
      setUsername(account.username);
    }
  }, [setPassword, setRememberLogin, setServerUrl, setTenantCode, setUsername]);

  const selectRememberedAccount = useCallback((id?: string) => {
    if (logoutInProgressRef.current || accountScopeRef.current) return;
    ++loginAttemptRef.current;
    setIsLoggingIn(false);
    setAuthError(null);
    setCredentialStoreMessage(null);
    publishRememberedSelection(rememberedAccounts.find((account) => account.id === id));
  }, [publishRememberedSelection, rememberedAccounts, setCredentialStoreMessage]);

  const editLoginField = (setField: Dispatch<SetStateAction<string>>): Dispatch<SetStateAction<string>> => (value) => {
    // 手动改填学校或账号后，原账号的离线同意不应带到新账号。
    if (accountScopeRef.current) {
      // 保留这次会话正在使用的离线凭据，续期仍绑定原账号。
      setSelectedAccountId(null);
      setRememberLogin(false);
      setEnableOfflineAccess(false);
    } else if (selectedAccountId) {
      selectRememberedAccount();
    }
    setField(value);
  };

  const loginSavedAccount = useCallback(async (
    account: RememberedDesktopAccount,
    choice?: { keepLogin: boolean; allowOffline: boolean }
  ) => {
    if (!account.savedLogin || logoutInProgressRef.current) return false;
    if (!navigator.onLine) {
      setCredentialStoreMessage("当前离线，已暂停已保存账号的在线登录。"); return false;
    }
    const attempt = ++loginAttemptRef.current;
    setIsLoggingIn(true);
    try {
      const stored = await loadStoredCredentials(account.id);
      if (attempt !== loginAttemptRef.current) return false;
      if (!stored) throw new Error("所选账号的登录信息已被清除。");
      setCredentialStoreMessage("正在使用 Windows 系统凭据库保存的登录信息。");
      const keepLogin = choice?.keepLogin ?? true;
      const persistence = keepLogin ? (account.scope ? "none" : "save") : "delete";
      // 旧密码在登录前没有已确认的账号，未勾选离线时保留该账号可能有的独立授权。
      const allowOffline = account.scope
        ? choice?.allowOffline ?? (account.offlineAccess ? true : undefined)
        : choice?.allowOffline || undefined;
      const success = await performLogin(stored, persistence, {
        expectedScope: account.scope,
        allowOffline,
        migrateLegacy: keepLogin && !account.scope
      });
      if (success && account.scope && keepLogin) setCredentialStoreMessage("已使用 Windows 系统凭据库登录。");
      return success;
    } catch (error) {
      if (attempt === loginAttemptRef.current) setCredentialStoreMessage(getUserErrorMessage(error, "本机已保存的登录信息读取失败。"));
      return false;
    } finally {
      if (attempt === loginAttemptRef.current) setIsLoggingIn(false);
    }
  }, [performLogin, setCredentialStoreMessage]);

  useEffect(() => {
    if (autoLoginStartedRef.current) return;
    autoLoginStartedRef.current = true;
    if (!isTauriRuntime()) {
      setCredentialStoreReady(false);
      setCredentialStoreMessage("浏览器开发模式不保存密码；请使用 Windows 桌面客户端测试自动登录。");
      return;
    }
    const initialAttempt = loginAttemptRef.current;
    void listRememberedDesktopAccounts()
      .then(async (accounts) => {
        // 启动读取可能慢于教师手动登录；迟到的旧凭据不能把新账号改回启动时保存的账号。
        if (initialAttempt !== loginAttemptRef.current) return;
        setRememberedAccounts(accounts);
        setCredentialStoreReady(true);
        if (accounts.length === 0) {
          setCredentialStoreMessage("Windows 系统凭据库可用，当前没有保存的登录信息。");
          return;
        }
        // 多个账号的设备需先选择账号，启动查询只向登录页返回显示信息。
        if (accounts.length === 1) {
          const account = accounts[0];
          publishRememberedSelection(account);
          if (account.savedLogin) await loginSavedAccount(account);
        }
      })
      .catch((error) => {
        if (initialAttempt !== loginAttemptRef.current) return;
        setCredentialStoreReady(false);
        setCredentialStoreMessage(getUserErrorMessage(error, "Windows 系统凭据库不可用；已停止自动登录。"));
      });
  }, [loginSavedAccount, publishRememberedSelection, setCredentialStoreMessage, setCredentialStoreReady]);

  const handleUnlockOffline = useCallback(async () => {
    if (!offlineAccess || accountScopeRef.current || isLoggingIn || logoutInProgressRef.current) return false;
    const attempt = ++loginAttemptRef.current;
    setAuthError(null); setIsLoggingIn(true);
    try {
      const result = await unlockOfflineAccess(offlineAccess);
      if (attempt !== loginAttemptRef.current) return false;
      const access = result.access;
      accountScopeRef.current = { server: access.server, tenantId: access.tenantId, actorId: access.actorId };
      setServerUrl(access.server); setAuthenticatedServerUrl(access.server);
      setTenantCode(access.tenantCode); setUsername(access.username);
      // 本机身份只用于账号隔离，不携带服务端权限或 bearer；网络操作仍由 token 门禁拒绝。
      setToken(null); setExpiresAt(access.expiresAt); setDurableSessionKey(result.sessionId); setOfflineUnlocked(true);
      setUser({ id: access.actorId, tenant_id: access.tenantId, tenant_code: access.tenantCode, username: access.username, display_name: access.displayName,
        status: "offline_local", roles: [], permissions: [], data_scope: {} });
      setOfflineAccessMessage("本机草稿已解锁。可进入离线阅卷加载已保存草稿；联网登录后才能恢复图片、获取任务或同步提交。");
      return true;
    } catch (error) {
      if (attempt !== loginAttemptRef.current) return false;
      setAuthError(getUserErrorMessage(error, "本机解锁失败，请联网登录后续期。")); return false;
    } finally { if (attempt === loginAttemptRef.current) setIsLoggingIn(false); }
  }, [isLoggingIn, offlineAccess, setServerUrl, setTenantCode, setToken, setUsername]);

  useEffect(() => {
    if (!offlineUnlocked || !offlineAccess) return;
    const timeout = window.setTimeout(() => {
      // 原生租约自行拒绝过期读写；编辑器保留未保存输入，不能因到期通知而卸载丢掉人工评分。
      setOfflineAccessMessage("本机离线授权已过期，本地读写已锁定，当前未保存输入仍保留；可在当前阅卷页联网续期本账号。");
    }, Math.max(0, new Date(offlineAccess.expiresAt).getTime() - Date.now()));
    return () => window.clearTimeout(timeout);
  }, [offlineAccess, offlineUnlocked]);

  const handleRenewOfflineAccess = useCallback(async (renewalPassword: string) => {
    if (renewalInProgressRef.current || isLoggingIn || logoutInProgressRef.current) return false;
    const identity = renewalIdentityRef.current;
    if (!offlineAccess || !identity.server || !identity.actorId || !identity.tenantId || !identity.lease
      || offlineAccess.server !== identity.server || offlineAccess.actorId !== identity.actorId || offlineAccess.tenantId !== identity.tenantId) {
      setAuthError("当前本机身份与离线授权不一致，不能在此续期；请保存或核对输入后重新登录。"); return false;
    }
    if (!navigator.onLine || !renewalPassword) { setAuthError("请联网并填写当前学校账号的密码，再在本页续期。"); return false; }
    const attempt = ++loginAttemptRef.current;
    renewalInProgressRef.current = true; setAuthError(null); setIsLoggingIn(true);
    const isCurrent = () => {
      const latest = renewalIdentityRef.current;
      return attempt === loginAttemptRef.current && latest.server === identity.server && latest.tenantId === identity.tenantId
        && latest.actorId === identity.actorId && latest.lease === identity.lease;
    };
    try {
      // 续期只能验证当前已解锁身份，失败前不清空账号或租约，避免卸载尚未保存的评分。
      const result = await login(new DesktopApiClient({ baseUrl: identity.server }), {
        tenant_code: offlineAccess.tenantCode, username: offlineAccess.username, password: renewalPassword
      });
      if (!isCurrent()) return false;
      if (result.user.id !== identity.actorId || result.user.tenant_id !== identity.tenantId) {
        void logout(new DesktopApiClient({ baseUrl: identity.server, getToken: () => result.access_token })).catch(() => undefined);
        throw new Error("续期返回的学校或账号与当前草稿不一致；当前输入保留，未切换本机身份。");
      }
      // 只有在线认证确认同一身份后才安装新租约；原生层仍拒绝旧租约的过期读写。
      const sessionKey = await bindDurableSession(identity.server, identity.tenantId, identity.actorId);
      if (!isCurrent()) return false;
      let access: OfflineAccess | null = null;
      let accessError: string | null = null;
      try {
        access = await authorizeOfflineAccess({ server: identity.server, tenantId: identity.tenantId, actorId: identity.actorId,
          tenantCode: result.user.tenant_code, username: result.user.username, displayName: result.user.display_name,
          authorizedAt: new Date().toISOString(), expiresAt: result.expires_at }, sessionKey);
      } catch (error) { accessError = getUserErrorMessage(error, "本机离线授权续期失败"); }
      if (!isCurrent()) return false;
      setToken(result.access_token); setSessionExpired(false); setDurableSessionKey(sessionKey); setExpiresAt(result.expires_at); setUser(result.user); setOfflineUnlocked(false);
      if (access) setOfflineAccess(access);
      setOfflineAccessMessage(accessError ? `已重新在线登录，可加密保存当前输入；${accessError}，重启离线恢复前请重试续期。`
        : `本账号已续期至 ${new Date(access!.expiresAt).toLocaleString("zh-CN")}；当前评分输入保留，请加密保存草稿。`);
      return true;
    } catch (error) {
      if (isCurrent()) setAuthError(getUserErrorMessage(error, "续期失败，当前输入保留；请核对网络和密码后重试。"));
      return false;
    } finally {
      renewalInProgressRef.current = false;
      if (attempt === loginAttemptRef.current) { setPassword(""); setIsLoggingIn(false); }
    }
  }, [isLoggingIn, offlineAccess, setPassword, setToken]);

  const forgetStoredLogin = useCallback(async () => {
    if (logoutInProgressRef.current || isLoggingIn) return;
    const activeScope = accountScopeRef.current;
    const reference = activeScope ?? (selectedAccount ? { id: selectedAccount.id } : null);
    if (!reference) return;
    const scope = activeScope ?? selectedAccount?.scope;
    const attempt = ++loginAttemptRef.current;
    const isCurrent = () => attempt === loginAttemptRef.current;
    let cleanupError: string | null = null;
    try {
      if (scope) {
        try {
          if (offlineUnlocked) {
            // 离线工作台退出与授权撤销由同一原生操作处理，撤销失败也应先锁住本机草稿。
            clearLocalIdentity();
            await clearDurableSession(scope);
          } else {
            await revokeOfflineAccess(scope, durableSessionKey ?? undefined);
          }
          if (isCurrent()) {
            setOfflineAccess(null);
            setEnableOfflineAccess(false);
            setOfflineAccessMessage(null);
          }
        } catch (error) {
          cleanupError = getUserErrorMessage(error, "本机离线授权撤销失败。");
        }
      }
      try {
        // 密码和离线授权独立保存，其中一项失败时仍应尝试清除另一项。
        await deleteStoredCredentials(reference);
      } catch (error) {
        cleanupError ??= getUserErrorMessage(error, "系统凭据清除失败。");
      }
      if (isCurrent()) {
        if (!cleanupError) {
          setRememberLogin(false);
          setSelectedAccountId(null);
        }
        setCredentialStoreMessage(cleanupError ?? "已从 Windows 系统凭据库清除本账号保存的登录信息。");
      }
    } finally {
      await refreshRememberedAccounts(isCurrent);
    }
  }, [clearLocalIdentity, durableSessionKey, isLoggingIn, offlineUnlocked, refreshRememberedAccounts, selectedAccount, setCredentialStoreMessage, setRememberLogin]);

  const handleLogout = useCallback(async () => {
    if (logoutInProgressRef.current) return;
    logoutInProgressRef.current = true;
    setIsLoggingOut(true);
    const attempt = ++loginAttemptRef.current;
    const currentScope = accountScopeRef.current;
    const currentToken = token;
    const currentServerUrl = authenticatedServerUrl ?? serverUrl;
    let revokeError: string | null = null;
    let clearError: string | null = null;
    const controller = new AbortController();
    const timeout = window.setTimeout(() => controller.abort(), 5000);
    try {
      if (currentToken) {
        await logout(new DesktopApiClient({ baseUrl: currentServerUrl, getToken: () => currentToken }), controller.signal);
      }
    } catch (error) {
      revokeError = getUserErrorMessage(error, "服务端会话吊销未确认");
    } finally {
      window.clearTimeout(timeout);
      // 服务端吊销超时也必须清空本机身份；吊销是否成功单独提示，不能阻止用户退出本机。
      clearLocalIdentity();
      setPassword("");
      setOfflineAccess(null);
      setEnableOfflineAccess(false);
      setOfflineAccessMessage(null);
      setCredentialStoreMessage(null);
      try {
        await clearDurableSession(currentScope ?? undefined);
      } catch (error) {
        clearError = getUserErrorMessage(error, "本地会话清理失败");
      }
      setSelectedAccountId(null);
      setRememberLogin(false);
      await refreshRememberedAccounts(() => loginAttemptRef.current === attempt);
      setAuthError(logoutErrorMessage(clearError, revokeError));
      await logEvent(revokeError || clearError ? "warning" : "info", revokeError || clearError ? "session logout incomplete" : "session logged out", clearError ?? revokeError ?? undefined).catch(() => undefined);
      setIsLoggingOut(false);
      logoutInProgressRef.current = false;
    }
  }, [authenticatedServerUrl, clearLocalIdentity, logEvent, refreshRememberedAccounts, serverUrl, setCredentialStoreMessage, setPassword, setRememberLogin, token]);

  const checkSession = useDesktopSessionVerification({ client, token, user, loginAttemptRef, setAuthError,
    clearLocalIdentity, setUser, logEvent });

  return {
    client, serverUrl, setServerUrl: editLoginField(setServerUrl), confirmServerUrl,
    tenantCode, setTenantCode: editLoginField(setTenantCode), username, setUsername: editLoginField(setUsername),
    password, setPassword, rememberLogin, setRememberLogin, credentialStoreMessage,
    credentialStoreReady, token, expiresAt, user, authError, sessionExpired, isLoggingIn, isLoggingOut,
    enableOfflineAccess, setEnableOfflineAccess, offlineAccess, offlineAccessMessage, offlineUnlocked, handleUnlockOffline,
    rememberedAccounts, selectedAccount, selectRememberedAccount,
    handleSavedLogin: () => selectedAccount && !accountScopeRef.current
      ? loginSavedAccount(selectedAccount, { keepLogin: rememberLogin, allowOffline: enableOfflineAccess })
      : Promise.resolve(false),
    handleRenewOfflineAccess,
    // 编辑器按已认证账号挂载，租约续期只替换读写凭证；换账号仍会创建新的编辑器。
    editorAccountKey: user && authenticatedServerUrl ? JSON.stringify([authenticatedServerUrl, user.tenant_id, user.id]) : "",
    durableScopeKey: (token || offlineUnlocked) && user && authenticatedServerUrl ? durableSessionKey ?? "" : "",
    handleLogin, handleLogout, handleForgetStoredLogin: forgetStoredLogin, handleCheckSession: checkSession
  };
}
