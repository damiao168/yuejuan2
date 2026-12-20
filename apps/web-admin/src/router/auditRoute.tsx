import { lazy } from "react";
import { hasEveryPermission } from "../auth/session";
import type { AppRouteRenderer } from "./pageRendering";

const AuditLogPage = lazy(() => import("../pages/AuditLogPage").then((module) => ({ default: module.AuditLogPage })));

// 管理端和审计端共用当前会话的租户范围，读取权限不包含导出权限。
export const renderAudit: AppRouteRenderer = (_params, user) => (
  <AuditLogPage
    canRead={hasEveryPermission(user, ["audit:read"])}
    canExport={hasEveryPermission(user, ["audit:export"])}
    tenantName={user.tenant}
  />
);
