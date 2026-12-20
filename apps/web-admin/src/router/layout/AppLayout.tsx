import { useEffect, useRef, useState, type SubmitEvent, type ReactNode } from "react";
import { Alert, Button, ConfigProvider, Drawer, Grid, Input, Layout, Modal, Tag, theme } from "antd";
import { useAuth } from "../../auth/AuthContext";
import { accountIdentityLabel } from "../../auth/session";
import type { AppRoute } from "../routes";
import { hasRouteAccess, routeGroups, routePresentation, visibleRoutes } from "../routes";
import type { ProductExperience } from "../experience";
import { workspaceLabel } from "../../workspaces/registry";
import { MockBadge } from "./MockBadge";
import { applyReadingSize, readReadingSize } from "@edugrade/design-tokens";
import { isPublicComputerIdle, PUBLIC_COMPUTER_IDLE_LOCK_MS } from "../../auth/loginSecurity";
import { getUserErrorMessage } from "../../api/client";
import { StepUpDialog, useStepUp } from "../../auth/stepUpContext";
import { selectedNavigationPath, shellClassNames, ShellNavigation, ShellTopbar } from "./appLayoutPresentation";
import { GradingToolbarContext } from "../../features/grading/workbench/GradingToolbarContext";

const { Sider, Content } = Layout;
const DESKTOP_NAVIGATION_WIDTH = 192;
const DESKTOP_NAVIGATION_COLLAPSED_WIDTH = 64;
const MOBILE_NAVIGATION_WIDTH = 280;
const NAVIGATION_COLLAPSED_STORAGE_KEY = "edugrade.navigation.collapsed";
export type ShellMode = "standard" | "focused" | "grading";
export interface FocusedShellContext {
  title: string;
  backLabel: string;
  backPath: string;
}

export function AppLayout({
  currentRoute,
  examWorkspaceSection,
  experience,
  availableExperiences,
  children,
  onNavigate,
  onExperienceChange,
  onLockSession,
  onReauthenticate,
  shellMode = "standard",
  focusedContext = { title: "新建考试", backLabel: "返回考试列表", backPath: "/exams" }
}: Readonly<{
  currentRoute: AppRoute;
  examWorkspaceSection?: string;
  experience: ProductExperience;
  availableExperiences: ProductExperience[];
  children: ReactNode;
  onNavigate: (path: string) => void;
  onExperienceChange: (experience: ProductExperience) => void;
  onLockSession: () => Promise<void>;
  onReauthenticate: (password: string) => Promise<void>;
  shellMode?: ShellMode;
  focusedContext?: FocusedShellContext;
}>) {
  const { user, logout: onLogout } = useAuth();
  const immersive = shellMode !== "standard";
  const [gradingToolbar, setGradingToolbar] = useState<HTMLDivElement | null>(null);
  const screens = Grid.useBreakpoint();
  const [readingSize, setReadingSize] = useState(readReadingSize);
  useEffect(() => { applyReadingSize(readingSize); }, [readingSize]);
  const desktopNavigation = Boolean(screens.lg);
  const [navigationOpen, setNavigationOpen] = useState(false);
  const [navigationScrollbarVisible, setNavigationScrollbarVisible] = useState(false);
  const [navigationScrollbarFading, setNavigationScrollbarFading] = useState(false);
  const navigationScrollbarHideTimer = useRef<number | null>(null);
  const [workspaceScrollbarVisible, setWorkspaceScrollbarVisible] = useState(false);
  const [workspaceScrollbarFading, setWorkspaceScrollbarFading] = useState(false);
  const workspaceScrollbarHideTimer = useRef<number | null>(null);
  const [workspaceLocked, setWorkspaceLocked] = useState(false);
  const [unlockPassword, setUnlockPassword] = useState("");
  const [unlocking, setUnlocking] = useState(false);
  const [lockingSession, setLockingSession] = useState(false);
  const [unlockError, setUnlockError] = useState<string>();
  const { cancel: cancelStepUp } = useStepUp();
  const [navigationCollapsed, setNavigationCollapsed] = useState(() => {
    try {
      return window.localStorage.getItem(NAVIGATION_COLLAPSED_STORAGE_KEY) === "true";
    } catch {
      return false;
    }
  });
  const permittedRoutes = visibleRoutes(experience).filter((route) => hasRouteAccess(user, route, experience));
  const selectedPath = selectedNavigationPath(currentRoute, examWorkspaceSection);
  const shellClasses = shellClassNames(shellMode, currentRoute.key);
  const currentPresentation = routePresentation(currentRoute, experience);
  useEffect(() => () => {
    if (navigationScrollbarHideTimer.current !== null) {
      window.clearTimeout(navigationScrollbarHideTimer.current);
    }
    if (workspaceScrollbarHideTimer.current !== null) {
      window.clearTimeout(workspaceScrollbarHideTimer.current);
    }
  }, []);
  useEffect(() => {
    if (!user.publicComputer) {
      setWorkspaceLocked(false);
      return;
    }
    if (workspaceLocked) return;
    let lastActivityAt = Date.now();
    let timer = 0;
    let lockTriggered = false;
    const lockWorkspace = () => {
      if (lockTriggered) return;
      lockTriggered = true;
      cancelStepUp();
      // 公共电脑空闲时先设置本地锁定状态，再请求服务端锁定；请求失败也保留本地锁定，不因网络抖动恢复内容。
      setWorkspaceLocked(true);
      setUnlockError(undefined);
      setLockingSession(true);
      void onLockSession()
        .catch(() => setUnlockError("暂时无法确认服务端锁定状态，请恢复网络后重新验证或退出。"))
        .finally(() => setLockingSession(false));
    };
    const checkIdle = () => {
      if (isPublicComputerIdle(lastActivityAt)) {
        lockWorkspace();
        return;
      }
      timer = window.setTimeout(checkIdle, Math.max(1, PUBLIC_COMPUTER_IDLE_LOCK_MS - (Date.now() - lastActivityAt)));
    };
    const recordActivity = () => {
      lastActivityAt = Date.now();
      window.clearTimeout(timer);
      timer = window.setTimeout(checkIdle, PUBLIC_COMPUTER_IDLE_LOCK_MS);
    };
    const checkOnReturn = () => {
      if (document.visibilityState === "visible") checkIdle();
    };
    window.addEventListener("pointerdown", recordActivity);
    window.addEventListener("keydown", recordActivity);
    window.addEventListener("touchstart", recordActivity, { passive: true });
    window.addEventListener("pagehide", lockWorkspace);
    document.addEventListener("visibilitychange", checkOnReturn);
    timer = window.setTimeout(checkIdle, PUBLIC_COMPUTER_IDLE_LOCK_MS);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("pointerdown", recordActivity);
      window.removeEventListener("keydown", recordActivity);
      window.removeEventListener("touchstart", recordActivity);
      window.removeEventListener("pagehide", lockWorkspace);
      document.removeEventListener("visibilitychange", checkOnReturn);
    };
  }, [cancelStepUp, onLockSession, user.publicComputer, workspaceLocked]);
  const unlockWorkspace = async (event: SubmitEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!unlockPassword || unlocking || lockingSession) return;
    setUnlocking(true);
    setUnlockError(undefined);
    try {
      await onReauthenticate(unlockPassword);
      setUnlockPassword("");
      setWorkspaceLocked(false);
    } catch (error) {
      setUnlockError(getUserErrorMessage(error, "验证失败，请检查当前账号密码后重试。"));
    } finally {
      setUnlocking(false);
    }
  };
  const showNavigationScrollbar = () => {
    if (navigationScrollbarHideTimer.current !== null) {
      window.clearTimeout(navigationScrollbarHideTimer.current);
      navigationScrollbarHideTimer.current = null;
    }
    setNavigationScrollbarVisible(true);
    setNavigationScrollbarFading(false);
  };
  const scheduleNavigationScrollbarHide = () => {
    if (navigationScrollbarHideTimer.current !== null) {
      window.clearTimeout(navigationScrollbarHideTimer.current);
    }
    setNavigationScrollbarFading(true);
    navigationScrollbarHideTimer.current = window.setTimeout(() => {
      setNavigationScrollbarVisible(false);
      setNavigationScrollbarFading(false);
      navigationScrollbarHideTimer.current = null;
    }, 3000);
  };
  useEffect(() => {
    const root = document.documentElement;
    root.classList.toggle("is-workspace-scrollbar-visible", workspaceScrollbarVisible);
    root.classList.toggle("is-workspace-scrollbar-fading", workspaceScrollbarFading);
    return () => {
      root.classList.remove("is-workspace-scrollbar-visible", "is-workspace-scrollbar-fading");
    };
  }, [workspaceScrollbarVisible, workspaceScrollbarFading]);
  const showWorkspaceScrollbar = () => {
    if (workspaceScrollbarHideTimer.current !== null) {
      window.clearTimeout(workspaceScrollbarHideTimer.current);
      workspaceScrollbarHideTimer.current = null;
    }
    setWorkspaceScrollbarVisible(true);
    setWorkspaceScrollbarFading(false);
  };
  const scheduleWorkspaceScrollbarHide = () => {
    if (workspaceScrollbarHideTimer.current !== null) {
      window.clearTimeout(workspaceScrollbarHideTimer.current);
    }
    setWorkspaceScrollbarFading(true);
    workspaceScrollbarHideTimer.current = window.setTimeout(() => {
      setWorkspaceScrollbarVisible(false);
      setWorkspaceScrollbarFading(false);
      workspaceScrollbarHideTimer.current = null;
    }, 3000);
  };
  const toggleNavigation = () => {
    const next = !navigationCollapsed;
    setNavigationCollapsed(next);
    try { window.localStorage.setItem(NAVIGATION_COLLAPSED_STORAGE_KEY, String(next)); } catch { /* 持久化是可选的。 */ }
  };
  const menuItems = routeGroups(experience, user)
    .map((group) => {
      const children = permittedRoutes
        .filter((route) => routePresentation(route, experience).group === group)
        .map((route) => ({
          key: route.path,
          icon: route.icon,
          label: routePresentation(route, experience).title
        }));
      return children.length > 0
        ? {
            key: group,
            label: group,
            type: "group" as const,
            children
          }
        : null;
    })
    .filter((item): item is NonNullable<typeof item> => item !== null);
  const accountMenu = {
    inlineCollapsed: false,
    items: [
      {
        key: "account",
        type: "group" as const,
        label: `当前登录用户名：${accountIdentityLabel(user)}`
      },
      { key: "reading-size", label: readingSize === "large" ? "✓ 大字阅读 · 切换标准字号" : "大字阅读" },
      ...availableExperiences.filter((value) => value !== experience).map((value) => ({ key: `experience:${value}`, label: `切换到${workspaceLabel(user, value)}` })),
      { key: "logout", label: "退出登录" }
    ],
    onClick: ({ key }: { key: string }) => {
      setNavigationOpen(false);
      if (key === "logout") {
        onLogout();
      } else if (key === "reading-size") {
        setReadingSize((size) => size === "large" ? "standard" : "large");
      } else if (key.startsWith("experience:")) {
        onExperienceChange(key.slice(11) as ProductExperience);
      }
    }
  };
  const navigation = <ShellNavigation desktop={desktopNavigation} collapsed={navigationCollapsed}
    scrollbarVisible={navigationScrollbarVisible} scrollbarFading={navigationScrollbarFading}
    onShowScrollbar={showNavigationScrollbar} onHideScrollbar={scheduleNavigationScrollbarHide}
    onCloseNavigation={() => setNavigationOpen(false)} onToggleNavigation={toggleNavigation}
    onNavigate={onNavigate} onExperienceChange={onExperienceChange} user={user} experience={experience}
    availableExperiences={availableExperiences} selectedPath={selectedPath} menuItems={menuItems} accountMenu={accountMenu} />;

  return (
    <ConfigProvider
      theme={{
        algorithm: theme.defaultAlgorithm,
        token: {
          fontSize: readingSize === "large" ? 16 : 14,
          fontSizeSM: readingSize === "large" ? 14 : 13,
          controlHeight: readingSize === "large" ? 44 : 40,
          controlHeightSM: 36,
          lineHeight: 1.6,
          colorPrimary: "#1677ff",
          // 沉浸式阅卷的小字号提交按钮和链接需要在浅色背景上保持 AA 对比度，含悬停及按下状态。
          ...(shellMode === "grading" ? {
            colorPrimary: "#0958d9",
            colorPrimaryHover: "#0649b5",
            colorPrimaryActive: "#04368c",
            colorLink: "#0958d9",
            colorLinkHover: "#0649b5",
            colorLinkActive: "#04368c",
          } : {}),
          colorText: "#172033",
          colorTextSecondary: "#667085",
          colorBorder: "#e4e7ec",
          colorSuccess: "#52c41a",
          colorWarning: "#ad6800",
          colorError: "#c9363e",
          colorInfo: "#13c2c2",
          borderRadius: 6,
          fontFamily: "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Microsoft YaHei', 'Noto Sans CJK SC', Arial, sans-serif"
        }
      }}
    >
      <Layout className={shellClasses.frame}>
        <a className="skip-to-workspace" href="#main-workspace" onClick={(event) => { event.preventDefault(); document.getElementById("main-workspace")?.focus(); }}>跳到主要内容</a>
        {!immersive && desktopNavigation ? (
          <Sider width={DESKTOP_NAVIGATION_WIDTH} collapsedWidth={DESKTOP_NAVIGATION_COLLAPSED_WIDTH} collapsed={navigationCollapsed} trigger={null} className="sidebar">
            {navigation}
          </Sider>
        ) : null}
        {!immersive && !desktopNavigation ? (
          <Drawer
            className="mobile-navigation"
            title={null}
            placement="left"
            size={MOBILE_NAVIGATION_WIDTH}
            open={navigationOpen}
            onClose={() => setNavigationOpen(false)}
            styles={{ body: { padding: 0 } }}
          >
            {navigation}
          </Drawer>
        ) : null}
        <Layout>
          <GradingToolbarContext.Provider value={shellMode === "grading" ? gradingToolbar : null}>
          {user.publicComputer ? (
            <output className="public-computer-banner">
              <span><Tag color="orange">公共电脑</Tag>请勿让他人使用当前会话，离开前退出并清理本机数据。</span>
              <Button danger size="small" onClick={onLogout}>立即退出</Button>
            </output>
          ) : null}
          <ShellTopbar mode={shellMode} desktop={desktopNavigation} focusedContext={focusedContext}
            user={user} experience={experience} title={currentPresentation.title} mock={currentRoute.mock}
            accountMenu={accountMenu} onNavigate={onNavigate} onOpenNavigation={() => setNavigationOpen(true)} onGradingToolbarMount={setGradingToolbar} />
          <Content
            id="main-workspace"
            tabIndex={-1}
            className={shellClasses.workspace}
            onMouseEnter={showWorkspaceScrollbar}
            onMouseLeave={scheduleWorkspaceScrollbarHide}
          >
            {!immersive && desktopNavigation && currentRoute.mock ? <div className="workspace-route-indicator"><MockBadge compact={true} /></div> : null}
            {children}
          </Content>
          </GradingToolbarContext.Provider>
        </Layout>
        {/* 公共电脑锁定后，只能验证当前账号或退出，点击遮罩不会解锁。 */}
        <Modal
          rootClassName="public-computer-lock-modal"
          open={user.publicComputer && workspaceLocked}
          title="公共电脑已锁定"
          closable={false}
          keyboard={false}
          mask={{ closable: false }}
          footer={null}
          width={420}
        >
          <form className="public-computer-unlock" onSubmit={unlockWorkspace}>
            <p>为保护未完成的阅卷内容，工作区已在 15 分钟无操作后锁定。请使用 <strong>{accountIdentityLabel(user)}</strong> 的密码解锁。</p>
            {unlockError ? <Alert type="error" showIcon message={unlockError} /> : null}
            <Input.Password
              value={unlockPassword}
              onChange={(event) => setUnlockPassword(event.target.value)}
              placeholder="当前账号密码"
              autoComplete="current-password"
              autoFocus
            />
            <div className="public-computer-unlock-actions">
              <Button danger onClick={onLogout}>退出并清理</Button>
              <Button type="primary" htmlType="submit" loading={unlocking || lockingSession} disabled={!unlockPassword || lockingSession}>解锁</Button>
            </div>
          </form>
        </Modal>
        <StepUpDialog accountLabel={accountIdentityLabel(user)} hidden={workspaceLocked} />
      </Layout>
    </ConfigProvider>
  );
}
