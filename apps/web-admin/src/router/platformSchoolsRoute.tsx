import { lazy } from "react";
import type { AppRouteParams } from "./pageRendering";

const PlatformSchoolsPage = lazy(() => import("../pages/PlatformSchoolsPage").then((module) => ({ default: module.PlatformSchoolsPage })));

export function renderPlatformSchools({ path }: Readonly<Pick<AppRouteParams, "path">>) {
  // 从已提交的路由取查询段。旧页等待新模块时，不能读到新地址的筛选条件。
  const searchIndex = path.indexOf("?");
  return <PlatformSchoolsPage initialSearch={searchIndex < 0 ? "" : path.slice(searchIndex)} />;
}
