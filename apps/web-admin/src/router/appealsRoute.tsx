import { lazy } from "react";
import { canWorkTeacherAppeals } from "../auth/capabilities";
import { hasEveryPermission, type SessionUser } from "../auth/session";
import type { AppRouteParams } from "./pageRendering";

export const AppealCenterPage = lazy(() => import("../pages/QuestionAppealCenterPage").then((module) => ({ default: module.QuestionAppealCenterPage })));

export function renderAppeals({ experience, navigate }: Readonly<Pick<AppRouteParams, "experience" | "navigate">>, user: SessionUser) {
  const adminAllows = (permissions: string[]) => experience === "admin" && hasEveryPermission(user, permissions);
  const canWork = canWorkTeacherAppeals(user, experience);
  const canManage = adminAllows(["appeal:manage"]);

  // 教师入口只处理个人复核，即使同一账号还有管理员身份，也不能读取学生身份或管理成绩。
  return <AppealCenterPage
    key={`${user.tenant}:${user.id}`}
    mode={experience}
    canRead={hasEveryPermission(user, ["appeal:read"])}
    canManage={canManage}
    canWork={canWork}
    canReadQuestionAppeals={canManage || canWork}
    canManageScores={adminAllows(["score:manage"])}
    canReadIdentities={adminAllows(["org:manage"])}
    canReadExams={hasEveryPermission(user, ["exam:manage"])}
    currentUser={user}
    onNavigate={navigate}
  />;
}
