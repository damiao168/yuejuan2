import { createContext, useContext, type ReactElement } from "react";
import { useMatch } from "@tanstack/react-router";
import { useAuth } from "../auth/AuthContext";
import { sessionAuthorizationKey } from "../auth/session";
import { useAppRouteRenderer, type AppRouteParams, type AppRouteRenderer } from "./pageRendering";
import { RouteContent } from "./RouteContent";

export type { AppRouteRenderer } from "./pageRendering";
export const AppRouteParamsContext = createContext<Readonly<AppRouteParams> | null>(null);

export function AuthenticatedRouteMatch(): ReactElement {
  const params = useContext(AppRouteParamsContext);
  const renderPage = useMatch({ strict: false, select: match => match.context.pageRenderer });
  if (!params) throw new Error("Authenticated route requires AppShell");

  return <AuthenticatedRouteContent {...params} renderPage={renderPage} />;
}

export function AuthenticatedRouteContent({ renderPage, ...params }: Readonly<
  AppRouteParams & { renderPage?: AppRouteRenderer }
>) {
  const { user } = useAuth();
  const renderAppRouteContent = useAppRouteRenderer(renderPage);
  // 旧页只能在同一授权及工作端下等待新模块。锁定会话不会改写授权，也不应清除草稿。
  const scopeKey = JSON.stringify([sessionAuthorizationKey(user), params.experience]);
  // 暂存边界用实际页面的组件类型和 key 比较查询参数变化，不能把它们藏在统一包装组件里。
  const content = renderAppRouteContent(params);
  return (
    <RouteContent scopeKey={scopeKey} locationKey={`${params.navigationExperience}:${params.path}`} title={params.route.title}>
      {content}
    </RouteContent>
  );
}
