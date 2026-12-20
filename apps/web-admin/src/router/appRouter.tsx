import {
  createBrowserHistory,
  createRootRouteWithContext,
  createRoute,
  createRouter,
  type RouterHistory
} from "@tanstack/react-router";
import { AppShell } from "../AppShell";
import type { SessionUser } from "../auth/session";
import { renderAppeals } from "./appealsRoute";
import { renderAudit } from "./auditRoute";
import { AuthenticatedRouteMatch, type AppRouteRenderer } from "./AuthenticatedRouteContent";
import { prepareCanonicalPageRenderer, prepareExamWorkspaceRenderer, prepareManagementExamRenderer } from "./canonicalPage";
import { renderDashboard } from "./dashboardRoute";
import { renderExamList } from "./examListRoute";
import { staticPageRenderers } from "./pageRendering";
import { renderPlatformSchools } from "./platformSchoolsRoute";
import { listenForLegacyHashRoutes, migrateLegacyHashRoute } from "./location";

const rootRoute = createRootRouteWithContext<{ routeSession: { user: SessionUser | null } }>()({
  component: AppShell,
  notFoundComponent: () => null,
  beforeLoad: ({ location }): { appRoutePath: string; pageRenderer?: AppRouteRenderer } => ({
    // 绑定到已提交匹配，避免等待期间把旧匹配的渲染器配给新地址。
    appRoutePath: `${location.pathname}${location.searchStr}`
  })
});

const dashboardRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$experience/dashboard",
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareCanonicalPageRenderer(context.appRoutePath, "/dashboard", context.routeSession.user, renderDashboard)
  })
});

// 同层匹配使用同一个组件，切换时才能保留 RouteContent 中已经挂载的页面和草稿。
const examListRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$experience/exams",
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareCanonicalPageRenderer(context.appRoutePath, "/exams", context.routeSession.user, renderExamList)
  })
});

const platformSchoolsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$experience/platform/schools",
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareCanonicalPageRenderer(context.appRoutePath, "/platform/schools", context.routeSession.user, renderPlatformSchools)
  })
});

const appealsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$experience/appeals",
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareCanonicalPageRenderer(context.appRoutePath, "/appeals", context.routeSession.user, renderAppeals)
  })
});

const auditRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$experience/audit",
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareCanonicalPageRenderer(context.appRoutePath, "/audit", context.routeSession.user, renderAudit)
  })
});

// 路径和渲染器在建树时绑定。匹配到具体子路由后只检查该路径的权限，不再从当前地址猜页面。
const staticPageRoutes = staticPageRenderers.map(([path, renderPage]) => createRoute({
  getParentRoute: () => rootRoute,
  path: `/$experience${path}` as const,
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareCanonicalPageRenderer(context.appRoutePath, path, context.routeSession.user, renderPage)
  })
}));

const examWorkspaceRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$experience/exams/$examId/$section",
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareExamWorkspaceRenderer(context.appRoutePath, context.routeSession.user)
  })
});

const managementExamRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$experience/exams/overview/$kind/$examId",
  component: AuthenticatedRouteMatch,
  beforeLoad: ({ context }) => ({
    pageRenderer: prepareManagementExamRenderer(context.appRoutePath, context.routeSession.user)
  })
});

// 旧入口继续由路由注册表解析和鉴权；通配匹配本身不授予页面访问权限。
const compatibilityRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/$",
  component: AuthenticatedRouteMatch
});

const routeTree = rootRoute.addChildren([
  dashboardRoute,
  examListRoute,
  platformSchoolsRoute,
  appealsRoute,
  auditRoute,
  ...staticPageRoutes,
  managementExamRoute,
  examWorkspaceRoute,
  compatibilityRoute
]);

migrateLegacyHashRoute();

export function createAppRouter(history: RouterHistory) {
  return createRouter({
    routeTree,
    history,
    context: { routeSession: { user: null } },
    defaultPreload: "intent"
  });
}

export const appRouter = createAppRouter(createBrowserHistory());

// 监听随模块生效，不受 React StrictMode 重挂载影响；热更新前注销，避免重复迁移同一次导航。
const stopLegacyHashListener = listenForLegacyHashRoutes();
import.meta.hot?.dispose(stopLegacyHashListener);

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof appRouter;
  }
}
