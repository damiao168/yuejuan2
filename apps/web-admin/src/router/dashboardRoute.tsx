import { lazy } from "react";
import type { SessionUser } from "../auth/session";
import type { AppRouteParams } from "./pageRendering";

const DashboardPage = lazy(() => import("../pages/DashboardPage").then((module) => ({ default: module.DashboardPage })));
const TeacherDashboardPage = lazy(() => import("../pages/TeacherDashboardPage").then((module) => ({ default: module.TeacherDashboardPage })));
const IdentityLandingPage = lazy(() => import("../pages/IdentityLandingPage").then((module) => ({ default: module.IdentityLandingPage })));

export function renderDashboard({ experience, navigate }: Readonly<Pick<AppRouteParams, "experience" | "navigate">>, user: SessionUser) {
  if (experience === "admin") return <DashboardPage user={user} onNavigate={navigate} />;
  if (experience === "teacher") return <TeacherDashboardPage user={user} onNavigate={navigate} />;
  return <IdentityLandingPage user={user} experience={experience} onNavigate={navigate} />;
}

