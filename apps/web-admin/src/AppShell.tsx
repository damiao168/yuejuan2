import { PendingBusinessCommands } from "./features/business-commands/PendingBusinessCommands";
import { setBusinessCommandScope } from "./api/businessCommand";
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useReducer, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Outlet, useRouter, useRouterState } from "@tanstack/react-router";
import { App as AntApp } from "antd";
import "antd/dist/reset.css";
import { changePassword, getCurrentUser, lockCurrentSession, login as loginWithPassword, logout as logoutSession, reauthenticate as reauthenticateSession, type LoginResponse } from "./api/auth";
import { apiClient, SESSION_EXPIRED_EVENT } from "./api/client";
import { listSchools } from "./api/org";
import { displayNameOrUsername, normalizeDisplayName, sessionFromAuthUser, type SessionUser } from "./auth/session";
import { AuthProvider } from "./auth/AuthContext";
import { createSessionLifecycle } from "./auth/sessionLifecycle";
import { loginErrorMessage } from "./auth/loginError";
import { clearAllReviewDraftFallbacks, clearReviewDraftFallbacks } from "./auth/reviewDraftFallback";
import { clearLegacyRememberedLogin, clearPublicComputerData, passwordMinimumForRoles } from "./auth/loginSecurity";
import { StepUpProvider } from "./auth/stepUpContext";
import { AppLayout } from "./router/layout/AppLayout";
import { LoadingState } from "./components/common/PageState";
import { LoginPage } from "./pages/LoginPage";
import { examWorkspaceFromPath, routeFromPath } from "./router/routes";
import {
  availableExperiences,
  canonicalPathFromPath,
  defaultExperience,
  experienceFromPath,
  hasExperienceAccess,
  pathForExperience,
  type ProductExperience
} from "./router/experience";
import type { LoginFormValues } from "./pages/LoginPage";
import { legacyRedirectForPath, normalizeEntryPath } from "./router/navigation";
import { OnboardingGate } from "./features/onboarding/OnboardingGate";
import { AppRouteParamsContext } from "./router/AuthenticatedRouteContent";
import "./router/route-content.css";
import { SchoolAssistantProvider } from "./features/school-assistant/SchoolAssistantProvider";
import { clearConversationRefresh } from "./features/school-assistant/conversationRefresh";
import { hasPendingLogout, rememberPendingLogout } from "./auth/pendingLogout";
import { FirstPasswordChange } from "./auth/FirstPasswordChange";
import { openStudentPortal, studentPortalDestination } from "./auth/loginDestination";

// 激活和恢复仅从专用链接进入。普通登录不加载这两套表单。
const ActivationPage = lazy(() => import("./pages/ActivationPage").then(m => ({ default: m.ActivationPage })));
const RecoveryPage = lazy(() => import("./pages/RecoveryPage").then(m => ({ default: m.RecoveryPage })));

export function AppShell() {
  const router = useRouter();
  const queryClient = useQueryClient();
  const [user, setUser] = useState<SessionUser | null>(null);
  // 这里只触发会话转换后的渲染；真实代次仍取 session.generation，解锁即使不换代次也要刷新。
  const [, refreshSession] = useReducer((revision: number) => revision + 1, 0);
  const [session] = useState(() => createSessionLifecycle({
    publishUser: setUser,
    bindCommandScope: setBusinessCommandScope,
    onTransition: () => refreshSession(),
    onSessionChange: (active, locked) => apiClient.setSession(active, locked),
  }));
  const sessionGeneration = session.generation;
  const [authLoading, setAuthLoading] = useState(true);
  const [loginLoading, setLoginLoading] = useState(false);
  const [loginError, setLoginError] = useState<string | undefined>();
  const [loginNotice, setLoginNotice] = useState<string>();
  const [loginSchoolCode, setLoginSchoolCode] = useState("");
  const [logoutState, setLogoutState] = useState<"idle" | "pending" | "failed">(() => hasPendingLogout() ? "pending" : "idle");
  const routerPath = useRouterState({
    select: (state) => state.matches[0]?.context.appRoutePath ?? `${state.location.pathname}${state.location.searchStr}`
  });
  const path = normalizeEntryPath(routerPath);
  const routeSession = router.options.context.routeSession;
  useLayoutEffect(() => {
    // 路由只借用已提交的身份作预检查，恢复和认证写请求仍由 AppShell 的会话队列管理。
    routeSession.user = user;
    return () => { routeSession.user = null; };
  }, [routeSession, user]);
  const revokeSession = useCallback(async () => {
    clearConversationRefresh();
    setLogoutState("pending");
    try {
      await session.enqueueAuthentication(logoutSession);
      rememberPendingLogout(false);
      setLogoutState("idle");
    } catch {
      // HttpOnly Cookie 只能由服务端清除；失败时停留在隔离界面，不能宣称退出成功。
      setLogoutState("failed");
    }
  }, [session]);

  const clearLocalSession = useCallback(() => {
    const previousUser = session.user;
    // 先使业务命令失效，再取消读请求与清缓存；已发出的远端写入仍需按原命令查询回执。
    session.begin();
    clearConversationRefresh();
    if (previousUser?.id) {
      clearReviewDraftFallbacks(previousUser.id);
      if (previousUser.publicComputer) clearPublicComputerData(previousUser.tenant, previousUser.id);
    }
    void queryClient.cancelQueries();
    queryClient.clear();
    setAuthLoading(false);
    setLoginLoading(false);
    setLoginError(undefined);
  }, [queryClient, session]);

  useEffect(() => {
    const expireSession = () => {
      if (!session.user) return;
      // 网关已拒绝当前会话，直接清除本机状态，避免排队的退出请求影响下一次登录。
      clearLocalSession();
      setLoginNotice("登录状态已失效，请重新登录");
    };
    window.addEventListener(SESSION_EXPIRED_EVENT, expireSession);
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, expireSession);
  }, [clearLocalSession, session]);

  useEffect(() => {
    if (user?.mustChangePassword || !user?.permissions.includes("org:manage") || user.school !== user.tenant) {
      return;
    }
    let active = true;
    const generation = session.generation;
    listSchools()
      .then((response) => {
        const school = response.schools[0];
        if (active && school && session.user && session.isCurrent(generation)) {
          session.updateUser(generation, { ...session.user, school: school.name });
        }
      })
      .catch(() => undefined);
    return () => { active = false; };
  }, [session, user]);

  useEffect(() => {
    let active = true;
    const generation = session.begin();
    if (hasPendingLogout()) {
      setAuthLoading(false);
      void revokeSession();
      return () => { active = false; };
    }
    clearLegacyRememberedLogin();
    setAuthLoading(true);
    getCurrentUser()
      .then((response) => {
        if (active) {
          session.commit(generation, sessionFromAuthUser(response.user));
        }
      })
      .catch(() => {
        if (active && session.isCurrent(generation)) {
          clearAllReviewDraftFallbacks();
          clearConversationRefresh();
          session.commit(generation, null);
        }
      })
      .finally(() => {
        if (active && session.isCurrent(generation)) {
          setAuthLoading(false);
        }
      });
    return () => {
      active = false;
      session.invalidate();
    };
  }, [session, revokeSession]);

  const requestedExperience = useMemo(() => experienceFromPath(path), [path]);
  const experience = useMemo<ProductExperience>(
    () => requestedExperience ?? (user ? defaultExperience(user) : "admin"),
    [requestedExperience, user]
  );
  const navigationExperience = useMemo<ProductExperience>(
    () => user && !hasExperienceAccess(user, experience) ? defaultExperience(user) : experience,
    [experience, user]
  );
  const canonicalPath = useMemo(() => canonicalPathFromPath(path), [path]);
  const route = useMemo(() => routeFromPath(canonicalPath), [canonicalPath]);
  const examWorkspace = useMemo(() => {
    const workspace = examWorkspaceFromPath(canonicalPath);
    // 历史概览链接继续可用，但内容归到学生范围，不再提供跨阶段概览。
    return workspace?.section === "overview" ? { ...workspace, section: "students" } : workspace;
  }, [canonicalPath]);

  useEffect(() => {
    if (!user || requestedExperience || defaultExperience(user) === "student") return;
    const nextPath = legacyRedirectForPath(path, user);
    if (nextPath) {
      router.history.replace(nextPath);
    }
  }, [path, requestedExperience, router, user]);

  useEffect(() => {
    if (authLoading || logoutState !== "idle" || !user || defaultExperience(user) !== "student") return;
    const params = new URLSearchParams(window.location.search);
    openStudentPortal(studentPortalDestination(window.location.search, loginSchoolCode || params.get("tenant") || params.get("school") || ""));
  }, [authLoading, loginSchoolCode, logoutState, user]);

  useEffect(() => {
    if (user && canonicalPath === "/system/models") {
      router.history.replace(pathForExperience("/platform/model-config?tab=governance", "admin"));
    }
  }, [canonicalPath, router, user]);

  const navigate = (nextPath: string) => {
    const targetExperience = experienceFromPath(nextPath) ?? navigationExperience;
    const externalPath = pathForExperience(nextPath, targetExperience);
    router.history.push(externalPath);
  };

  const changeExperience = (nextExperience: ProductExperience) => {
    navigate(pathForExperience("/dashboard", nextExperience));
  };

  const finishLogin = useCallback((response: LoginResponse, generation: number, schoolCode = "") => {
    if (!session.isCurrent(generation)) return;
    const nextUser = sessionFromAuthUser(response.user);
    const nextPath = pathForExperience("/dashboard", defaultExperience(nextUser));
    clearAllReviewDraftFallbacks();
    // 明确重新认证后不保留前一会话的刷新检查点；正常刷新恢复身份不经过此入口。
    clearConversationRefresh();
    setLoginSchoolCode(schoolCode);
    session.commit(generation, nextUser);
    // 过期时登录表单留在原地址，重新认证后沿用该深链和路由权限检查。
    if (defaultExperience(nextUser) !== "student" && !loginNotice) router.history.push(nextPath);
    setLoginNotice(undefined);
  }, [router, session, loginNotice]);

  const authenticateWechat = useCallback(async (authenticate: () => Promise<LoginResponse | undefined>) => {
    const generation = session.begin();
    setLoginLoading(false);
    // 轮询本身可能写 Cookie，必须等此前认证响应落定后才发送；只串行完成回调无法保护 Cookie。
    const response = await session.enqueueAuthentication(() => {
      session.assertCurrent(generation);
      return authenticate();
    });
    if (response) finishLogin(response, generation);
  }, [finishLogin, session]);

  const login = async (values: LoginFormValues) => {
    const generation = session.begin();
    setAuthLoading(false);
    setLoginLoading(true);
    setLoginError(undefined);
    try {
      const response = await session.enqueueAuthentication(() => {
        session.assertCurrent(generation);
        return loginWithPassword(values);
      });
      finishLogin(response, generation, values.tenant_code || values.tenant_hint || "");
    } catch (error) {
      if (session.isCurrent(generation)) setLoginError(loginErrorMessage(error));
    } finally {
      if (session.isCurrent(generation)) setLoginLoading(false);
    }
  };

  const logout = useCallback(() => {
    if (!session.isCurrent(sessionGeneration)) return;
    clearLocalSession();
    rememberPendingLogout(true);
    void revokeSession();
  }, [clearLocalSession, revokeSession, session, sessionGeneration]);

  const onProfileSaved = useCallback((displayName: string, loginIdentityChanged: boolean) => {
    // 只处理提交时的会话。姓名更新不能覆盖期间补齐的学校信息，也不能让旧响应退出新账号。
    const current = session.user;
    if (!current || !session.isCurrent(sessionGeneration)) return;
    if (loginIdentityChanged) {
      // 网关已撤销旧凭据，无需再向可能已切换账号的浏览器发送退出请求。
      clearLocalSession();
      setLoginNotice("资料已保存，登录信息已变更，请重新登录。");
      return;
    }
    session.updateUser(sessionGeneration, { ...current, displayName: normalizeDisplayName(displayName), name: displayNameOrUsername(displayName, current.username) });
  }, [clearLocalSession, session, sessionGeneration]);

  const reauthenticate = useCallback(async (password: string) => {
    session.assertCurrent(sessionGeneration);
    await session.enqueueAuthentication(() => {
      session.assertCurrent(sessionGeneration);
      return reauthenticateSession(password);
    });
    session.assertCurrent(sessionGeneration);
    session.unlock(sessionGeneration);
  }, [session, sessionGeneration]);

  const lockSession = useCallback(async () => {
    session.assertCurrent(sessionGeneration);
    const generation = session.begin(true);
    await session.enqueueAuthentication(() => {
      session.assertCurrent(generation);
      return lockCurrentSession();
    });
    session.assertCurrent(generation);
  }, [session, sessionGeneration]);

  const changeInitialPassword = async (input: { current_password: string; new_password: string }) => {
    await session.enqueueAuthentication(() => {
      session.assertCurrent(sessionGeneration);
      return changePassword(input);
    });
    session.assertCurrent(sessionGeneration);
    // 服务端已经改密并撤销全部会话；清本机身份后直接回登录，不再用旧会话恢复业务页。
    session.begin();
    clearAllReviewDraftFallbacks();
    clearConversationRefresh();
    void queryClient.cancelQueries(); queryClient.clear();
    rememberPendingLogout(false);
    setAuthLoading(false); setLoginLoading(false); setLoginError(undefined);
  };

  if (logoutState !== "idle") {
    return <main className="portal-loading" role="status">{logoutState === "pending" ? "正在退出登录…" : <><p>退出尚未完成，服务端会话可能仍有效。请连接网络后重试。</p><button type="button" onClick={() => void revokeSession()}>重试退出登录</button></>}</main>;
  }

  if (authLoading) {
    return (
      <AntApp>
        <LoadingState label="正在恢复登录状态" />
      </AntApp>
    );
  }

  if (user && defaultExperience(user) === "student") {
    return <AntApp><LoadingState label="正在进入学生成绩页" /></AntApp>;
  }

  // 放在激活/恢复和业务路由之前；改URL也不能挂载初始密码会话的业务内容。
  if (user?.mustChangePassword) {
    return <AntApp><FirstPasswordChange key={`${user.tenant}:${user.id}:${sessionGeneration}`} minimumPasswordLength={passwordMinimumForRoles(user.roles)} onChangePassword={changeInitialPassword} onLogout={logout} /></AntApp>;
  }

  const activationPath = window.location.pathname === "/activate";
  const recoveryPath = window.location.pathname === "/recover";
  if (activationPath || recoveryPath) {
    const returnToLogin = (tenantCode?: string) => {
      if (user) logout();
      const loginPath = tenantCode ? `/?tenant=${encodeURIComponent(tenantCode)}` : "/";
      window.history.replaceState({}, "", loginPath);
      router.history.replace(loginPath);
    };
    return (
      <AntApp>
        <Suspense fallback={<LoadingState />}>
          {activationPath ? <ActivationPage onComplete={returnToLogin} /> : <RecoveryPage onComplete={returnToLogin} />}
        </Suspense>
      </AntApp>
    );
  }

  if (!user) {
    return (
      <AntApp>
        <LoginPage
          onLogin={login}
          onWechatAuthenticate={authenticateWechat}
          loading={loginLoading}
          error={loginError}
          notice={loginNotice ?? (new URLSearchParams(window.location.search).get("session_expired") === "1" ? "登录状态已失效，请重新登录" : undefined)}
        />
      </AntApp>
    );
  }

  return (
    <AntApp>
      <AuthProvider user={user} logout={logout} onProfileSaved={onProfileSaved}>
        <StepUpProvider onReauthenticate={reauthenticate}>
          <AppLayout
            currentRoute={route}
            examWorkspaceSection={examWorkspace?.section}
            experience={navigationExperience}
            availableExperiences={availableExperiences(user)}
            onNavigate={navigate}
            onExperienceChange={changeExperience}
            onLockSession={lockSession}
            onReauthenticate={reauthenticate}
            shellMode={experience === "teacher" && (route.path === "/grading" || examWorkspace?.section === "grading") ? "grading" : "standard"}
          >
            <SchoolAssistantProvider user={user} onNavigate={navigate} locationKey={`${navigationExperience}:${canonicalPath}`}>
              <OnboardingGate user={user} currentPath={canonicalPath} navigate={navigate} />
              <PendingBusinessCommands key={`${user.tenant}:${user.id}`} tenant={user.tenant} actor={user.id} onNavigate={navigate} />
              <AppRouteParamsContext.Provider value={{ route, path, experience, navigationExperience, examWorkspace, navigate }}>
                <Outlet />
              </AppRouteParamsContext.Provider>
            </SchoolAssistantProvider>
          </AppLayout>
        </StepUpProvider>
      </AuthProvider>
    </AntApp>
  );
}
