import { sessionAuthorizationKey, type SessionUser } from "../auth/session";
import { canonicalPathFromPath, experienceFromPath } from "./experience";
import { hasPathAccess } from "./navigation";
import { renderExamWorkspace, renderForbiddenPage, renderManagementExam, type AppRouteRenderer } from "./pageRendering";
import { examWorkspaceFromPath, managementExamFromPath } from "./routes";

export function prepareCanonicalPageRenderer(
  path: string,
  canonicalPath: string,
  sessionUser: SessionUser | null,
  renderPage: AppRouteRenderer
): AppRouteRenderer | undefined {
  if (!experienceFromPath(path) || canonicalPathFromPath(path) !== canonicalPath) return undefined;
  return prepareAuthorizedPageRenderer(path, sessionUser, renderPage);
}

// 沿用注册表的路径解析。无法解析的地址走未找到，能识别考试但分区未获授权时显示考试权限提示。
export function prepareExamWorkspaceRenderer(path: string, sessionUser: SessionUser | null) {
  if (!experienceFromPath(path) || !examWorkspaceFromPath(path)) return undefined;
  return prepareAuthorizedPageRenderer(path, sessionUser, renderExamWorkspace);
}

export function prepareManagementExamRenderer(path: string, sessionUser: SessionUser | null) {
  const exam = managementExamFromPath(path);
  if (!experienceFromPath(path) || !exam) return undefined;
  return prepareAuthorizedPageRenderer(path, sessionUser, (params, user) => renderManagementExam(exam, params, user));
}

function prepareAuthorizedPageRenderer(path: string, sessionUser: SessionUser | null, renderPage: AppRouteRenderer): AppRouteRenderer {
  // 直达时匹配先于 AppShell 恢复会话。授权变化后也以 AuthProvider 内的当前身份重查。
  const authorization = sessionUser && {
    key: sessionAuthorizationKey(sessionUser),
    allowed: hasPathAccess(sessionUser, path)
  };
  return (params, user) => {
    const allowed = authorization?.key === sessionAuthorizationKey(user)
      ? authorization.allowed
      : hasPathAccess(user, path);
    if (!allowed) return renderForbiddenPage(params, user);
    return renderPage(params, user);
  };
}
