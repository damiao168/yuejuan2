import { lazy } from "react";
import { hasEveryPermission, type SessionUser } from "../auth/session";
import { managementExamWorkspaceRoute } from "../features/exams/management/managementPresentation";
import type { AppRouteParams } from "./pageRendering";

const ExamManagementPage = lazy(() => import("../pages/ExamManagementPage").then((module) => ({ default: module.ExamManagementPage })));

export function renderExamList({ path, experience, navigate }: Readonly<Pick<AppRouteParams, "path" | "experience" | "navigate">>, user: SessionUser) {
  // 直达地址里的进度和编辑目标由挂载时读取，完整路径继续区分列表实例。
  return <ExamManagementPage
    key={`${user.tenant}:${user.id}:${path}`}
    mode={experience}
    canManage={experience === "admin" && hasEveryPermission(user, ["exam:manage"])}
    currentUser={user}
    onOpenWorkspace={(exam) => navigate(managementExamWorkspaceRoute(exam))}
    onCreateExam={() => navigate("/exams/new")}
  />;
}
