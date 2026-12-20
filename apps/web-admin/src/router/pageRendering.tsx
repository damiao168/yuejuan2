import { lazy, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useAuth } from "../auth/AuthContext";
import { useExamWorkspaceReadOnly } from "../features/exams/workspace/examWorkspaceMode";
import { hasAnyPermission, hasEveryPermission, type SessionUser } from "../auth/session";
import { canWorkTeacherAppeals } from "../auth/capabilities";
import { ForbiddenState, NotFoundState } from "../components/common/PageState";
import { invalidateExamWorkspace } from "../query/examWorkspace";
import { workspacesForExperience } from "../workspaces/registry";
import { AppealCenterPage, renderAppeals } from "./appealsRoute";
import { experienceFromPath, hasExperienceAccess, type ProductExperience } from "./experience";
import { hasExamWorkspaceSectionAccess, hasRouteAccess, managementExamFromPath, notFoundRoute, type AppRoute, type ExamWorkspaceSection } from "./routes";
import { renderDashboard } from "./dashboardRoute";
import { renderExamList } from "./examListRoute";

const ArbitrationPage = lazy(() => import("../pages/ArbitrationPage").then((module) => ({ default: module.ArbitrationPage })));
const ManagementExamOverviewPage = lazy(() => import("../features/exams/management/ManagementExamOverviewPage").then((module) => ({ default: module.ManagementExamOverviewPage })));
const CreateExamPage = lazy(() => import("../features/exams/create/CreateExamPage").then((module) => ({ default: module.CreateExamPage })));
const GradingWorkbenchPage = lazy(() => import("../pages/GradingWorkbenchPage").then((module) => ({ default: module.GradingWorkbenchPage })));
const AdminGradingOperationsPage = lazy(() => import("../pages/AdminGradingOperationsPage").then((module) => ({ default: module.AdminGradingOperationsPage })));
const LearningReportsPage = lazy(() => import("../pages/LearningReportsPage").then((module) => ({ default: module.LearningReportsPage })));
const SubjectiveGradingBatchPage = lazy(() => import("../pages/SubjectiveGradingBatchPage").then((module) => ({ default: module.SubjectiveGradingBatchPage })));
const OrganizationSetupPage = lazy(() => import("../pages/OrganizationSetupPage").then((module) => ({ default: module.OrganizationSetupPage })));
const StudentManagementPage = lazy(() => import("../pages/StudentManagementPage").then((module) => ({ default: module.StudentManagementPage })));
const ClassManagementPage = lazy(() => import("../features/members/classes/ClassManagementPage").then((module) => ({ default: module.ClassManagementPage })));
const TeacherManagementPage = lazy(() => import("../features/members/teachers/TeacherManagementPage").then((module) => ({ default: module.TeacherManagementPage })));
const PlatformGettingStartedPage = lazy(() => import("../pages/PlatformGettingStartedPage").then((module) => ({ default: module.PlatformGettingStartedPage })));
const PlatformModelConfigPage = lazy(() => import("../pages/PlatformModelConfigPage").then((module) => ({ default: module.PlatformModelConfigPage })));
const SchoolAIChatPage = lazy(() => import("../pages/SchoolAIChatPage").then((module) => ({ default: module.SchoolAIChatPage })));
const SchoolMembershipPage = lazy(() => import("../pages/SchoolMembershipPage").then((module) => ({ default: module.SchoolMembershipPage })));
const ExamWorkspacePage = lazy(() => import("../pages/ExamWorkspacePage").then((module) => ({ default: module.ExamWorkspacePage })));
const AnswerSheetTemplatePage = lazy(() => import("../pages/AnswerSheetTemplatePage").then((module) => ({ default: module.AnswerSheetTemplatePage })));
const ExamCapturePage = lazy(() => import("../features/capture/ExamCapturePage").then((module) => ({ default: module.ExamCapturePage })));
const ExamStudentScopePage = lazy(() => import("../pages/ExamPreparationPage").then((module) => ({ default: module.ExamStudentScopePage })));
const ExamReadinessPage = lazy(() => import("../pages/ExamPreparationPage").then((module) => ({ default: module.ExamReadinessPage })));
const ModulePage = lazy(() => import("../pages/ModulePage").then((module) => ({ default: module.ModulePage })));
const PaperRubricPage = lazy(() => import("../pages/PaperRubricPage").then((module) => ({ default: module.PaperRubricPage })));
const QuestionBankPage = lazy(() => import("../features/question-bank/QuestionBankPage").then((module) => ({ default: module.QuestionBankPage })));
const QualityDashboardPage = lazy(() => import("../pages/QualityDashboardPage").then((module) => ({ default: module.QualityDashboardPage })));
const ScoreManagementPage = lazy(() => import("../pages/ScoreManagementPage").then((module) => ({ default: module.ScoreManagementPage })));
const SubmissionCapturePage = lazy(() => import("../pages/SubmissionCapturePage").then((module) => ({ default: module.SubmissionCapturePage })));
const SystemStatusPage = lazy(() => import("../pages/SystemStatusPage").then((module) => ({ default: module.SystemStatusPage })));
const AccountProfilePage = lazy(() => import("../pages/AccountProfilePage").then((module) => ({ default: module.AccountProfilePage })));

export interface AppRouteParams {
  route: AppRoute;
  path: string;
  experience: ProductExperience;
  navigationExperience: ProductExperience;
  examWorkspace: { examId: string; section: string } | null;
  navigate: (path: string) => void;
}

type ExamWorkspaceRouteParams = Pick<AppRouteParams, "path" | "experience" | "navigate"> & {
  examWorkspace: NonNullable<AppRouteParams["examWorkspace"]>;
};

function administratorPermissions(user: SessionUser, experience: ProductExperience) {
  return (permissions: string[]) => experience === "admin" && hasEveryPermission(user, permissions);
}

function renderGrading({ experience, navigate }: Readonly<Pick<AppRouteParams, "experience" | "navigate">>, user: SessionUser) {
  if (experience === "admin") return <AdminGradingOperationsPage canImport={hasEveryPermission(user, ["exam:manage", "capture:manage", "file:manage"])} onNavigate={navigate} />;
  // 教师总入口沿用任一阅卷权限；考试内工作区另按 review:work 判断，不能合并成同一组权限。
  return <GradingWorkbenchPage
          canWork={hasAnyPermission(user, ["review:manage", "review:work"])}
          canManageTasks={false}
          canViewOriginalImage={false}
          canGrade={false}
          canVerifyEvidence={false}
          canReturn={hasEveryPermission(user, ["review:work"])}
          currentUserId={user.id} currentTenantId={user.tenant}
          personalScope
        />;
}

export function useExamWorkspaceRenderer() {
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const readOnly = useExamWorkspaceReadOnly();

  return function renderExamWorkspaceModule({ path, experience, examWorkspace, navigate }: Readonly<ExamWorkspaceRouteParams>): ReactNode {
    const { examId, section } = examWorkspace;
    if (!hasExamWorkspaceSectionAccess(experience, section)) return undefined;
    const refreshWorkspace = () => void invalidateExamWorkspace(queryClient, examId);
    // 工作区投影决定是否只读，分区挂载后再取值。归档会关闭写入，不撤销原有的成绩和审计读取。
    const adminPermission = administratorPermissions(user, experience);
    const adminAllows = (permissions: string[]) => !readOnly && adminPermission(permissions);
    const writeAllows = (permissions: string[]) => !readOnly && hasEveryPermission(user, permissions);
    const renderPaper = () => {
      // 来源链接本身可以带问号，只切掉路径，保留后面的题目和定位参数。
      const searchIndex = path.indexOf("?");
      const query = new URLSearchParams(searchIndex < 0 ? "" : path.slice(searchIndex));
      const target = query.get("target");
      return <PaperRubricPage
        canManage={writeAllows(["exam:manage", "file:manage"])}
        canReadQuestionBank={hasEveryPermission(user, ["question_bank:read"])}
        canImportQuestionBank={writeAllows(["question_bank:read", "question_bank:create", "question_bank:edit"])}
        questionBankScope={`${user.tenant}:${user.id}`}
        canManageAssessment={adminAllows(["exam:manage"])}
        fixedExamId={examId}
        mode="embedded"
        initialView={section === "questions" ? "questions" : "materials"}
        initialQuestionId={query.get("question") ?? ""}
        initialQuestionTarget={target === "answer" || target === "score" ? target : "rubric"}
        onExamChanged={refreshWorkspace}
        onNavigate={navigate}
      />;
    };

    const renderSection: Record<ExamWorkspaceSection, () => ReactNode> = {
      overview: () => undefined,
      students: () => <ExamStudentScopePage
        examId={examId}
        canManage={writeAllows(["exam:manage", "org:manage"])}
        onExamChanged={refreshWorkspace}
      />,
      paper: renderPaper,
      questions: renderPaper,
      template: () => <AnswerSheetTemplatePage
        key={`${user.tenant}:${user.id}:${examId}`}
        scopeKey={`${user.tenant}:${user.id}`}
        examId={examId}
        canManage={adminAllows(["exam:manage", "file:manage"])}
        canCalibrate={adminAllows(["grading:manage"])}
        onExamChanged={refreshWorkspace}
      />,
      settings: () => <ExamReadinessPage
        examId={examId}
        canManage={writeAllows(["exam:manage"])}
        canManageAssessment={adminAllows(["exam:manage"])}
        onNavigate={navigate}
        onExamChanged={refreshWorkspace}
      />,
      capture: () => <ExamCapturePage
        key={`${user.tenant}:${user.id}:${examId}`}
        user={user}
        examId={examId}
        canManage={writeAllows(["capture:manage", "file:manage"])}
        canStart={writeAllows(["exam:manage"])}
        canReview={writeAllows(["review:manage"])}
        onNavigate={navigate}
      />,
      processing: () => <SubmissionCapturePage
        canManage={writeAllows(["submission:manage", "file:manage", "ocr:manage", "segment:manage"])}
        canManageProcessing={writeAllows(["capture:manage"])}
        canReadStudentNames={hasEveryPermission(user, ["org:manage"])}
        initialExamId={examId}
        onNavigate={navigate}
      />,
      grading: () => <GradingWorkbenchPage
        canWork={writeAllows(["review:work"])}
        canManageTasks={adminAllows(["review:manage"])}
        canViewOriginalImage={experience === "admin"}
        canGrade={adminAllows(["grading:manage"])}
        canVerifyEvidence={adminAllows(["evidence:manage"])}
        canReturn={writeAllows(["review:work"])}
        currentUserId={user.id}
        currentTenantId={user.tenant}
        initialExamId={examId}
        personalScope={experience === "teacher"}
        canManageScores={adminPermission(["score:manage", "exam:manage", "submission:manage"])}
        onNavigate={navigate}
      />,
      quality: () => <QualityDashboardPage
        examId={examId}
        canManage={adminAllows(["review:manage"])}
        canManageScores={adminAllows(["score:manage"])}
        currentUserId={user.id}
        onNavigate={navigate}
      />,
      scores: () => <ScoreManagementPage
        mode={experience}
        canManage={adminAllows(["score:manage", "exam:manage", "submission:manage"])}
        canReadStudentNames={adminPermission(["org:manage"])}
        canReadAudit={adminPermission(["audit:read"])}
        initialExamId={examId}
        onNavigate={navigate}
        canHandleCapture={hasEveryPermission(user, ["capture:manage", "file:manage"])}
        canHandleReview={hasAnyPermission(user, ["review:work", "review:manage"])}
        canHandleArbitration={hasAnyPermission(user, ["arbitration:work", "arbitration:manage"])}
      />,
      appeals: () => <AppealCenterPage
        key={`${user.tenant}:${user.id}:${examId}`}
        mode={experience}
        canRead={hasEveryPermission(user, ["appeal:read"])}
        canManage={adminAllows(["appeal:manage"])}
        canWork={!readOnly && canWorkTeacherAppeals(user, experience)}
        canReadQuestionAppeals={adminPermission(["appeal:manage"]) || canWorkTeacherAppeals(user, experience)}
        canManageScores={adminAllows(["score:manage"])}
        canReadIdentities={adminPermission(["org:manage"])}
        canReadExams={hasEveryPermission(user, ["exam:manage"])}
        currentUser={user}
        initialExamId={examId}
        onNavigate={navigate}
      />,
      reports: () => <LearningReportsPage
        canRead={hasEveryPermission(user, ["report:read"])}
        canExport={hasEveryPermission(user, ["report:export"])}
        initialExamId={examId}
      />,
    };
    return renderSection[section]();
  };
}

function ExamWorkspaceRouteModule(params: Readonly<ExamWorkspaceRouteParams>) {
  const renderExamWorkspaceModule = useExamWorkspaceRenderer();
  return renderExamWorkspaceModule(params);
}

export function renderExamWorkspace({ examWorkspace, path, experience, navigate }: Readonly<AppRouteParams>) {
  if (!examWorkspace) return <NotFoundState onBack={() => navigate("/dashboard")} />;
  // AppShell 已把旧 overview 链接归到学生范围。单独传入原始 overview 时仍保留工作台空分区。
  const moduleContent = examWorkspace.section === "overview" ? undefined
    : <ExamWorkspaceRouteModule examWorkspace={examWorkspace} path={path} experience={experience} navigate={navigate} />;
  return <ExamWorkspacePage examId={examWorkspace.examId} section={examWorkspace.section} experience={experience} moduleContent={moduleContent} onNavigate={navigate} />;
}

export function renderManagementExam(
  { kind, examId }: NonNullable<ReturnType<typeof managementExamFromPath>>,
  { navigate }: Readonly<AppRouteParams>,
  user: SessionUser
) {
  return <ManagementExamOverviewPage key={`${user.tenant}:${user.id}:${kind}:${examId}`} kind={kind} examId={examId} onNavigate={navigate} />;
}

function forbiddenRouteScope({ route, experience, examWorkspace }: Readonly<AppRouteParams>, user: SessionUser) {
  if (examWorkspace) return "exam";
  // 平台专用入口和旧别名按注册表识别。共用的审计入口按当前工作端职责提示联系人，不能只看账号角色。
  const platformOnly = Boolean(route.workspaces?.length && route.workspaces.every(workspace => workspace === "platform"))
    || Boolean(route.allowedRoles?.length && route.allowedRoles.every(role => role === "platform_admin"));
  const platformDuty = route.workspaces?.includes("platform") && workspacesForExperience(user, experience).includes("platform");
  return platformOnly || platformDuty ? "platform" : "school";
}

export function renderForbiddenPage(params: Readonly<AppRouteParams>, user: SessionUser) {
  return <ForbiddenState scope={forbiddenRouteScope(params, user)} feature={params.route.title} onBack={() => params.navigate("/dashboard")} />;
}

export type AppRouteRenderer = (params: Readonly<AppRouteParams>, user: SessionUser) => ReactNode;

const renderAccount: AppRouteRenderer = ({ navigate }, user) => (
  <AccountProfilePage key={`${user.tenant}:${user.id}`} onNavigate={navigate} />
);

const renderArbitration: AppRouteRenderer = ({ path, experience }, user) => {
  const adminAllows = administratorPermissions(user, experience);
  return <ArbitrationPage
    initialExamId={new URLSearchParams(path.split("?", 2)[1] ?? "").get("exam") ?? ""}
    canAssign={adminAllows(["arbitration:manage"])}
    canWork={hasAnyPermission(user, ["arbitration:manage", "arbitration:work"])}
    canReadAudit={adminAllows(["audit:read"])}
    canReadExams={hasEveryPermission(user, ["exam:manage"])}
    currentUser={user}
    personalScope={experience === "teacher"}
  />;
};

const renderScores: AppRouteRenderer = ({ experience, navigate }, user) => {
  const adminAllows = administratorPermissions(user, experience);
  const selectionScope = `${user.tenant}:${user.id}:${experience}`;
  return <ScoreManagementPage
    key={selectionScope}
    selectionScope={selectionScope}
    resetUnavailableRememberedSelection={user.roles.includes("school_admin") && !user.roles.some(role => ["platform_admin", "tenant_admin"].includes(role))}
    mode={experience}
    canManage={adminAllows(["score:manage", "exam:manage", "submission:manage"])}
    onNavigate={navigate}
    canHandleCapture={hasEveryPermission(user, ["capture:manage", "file:manage"])}
    canHandleReview={hasAnyPermission(user, ["review:work", "review:manage"])}
    canHandleArbitration={hasAnyPermission(user, ["arbitration:work", "arbitration:manage"])}
    canReadStudentNames={adminAllows(["org:manage"])}
    canReadAudit={adminAllows(["audit:read"])}
  />;
};

// 每一项在 appRouter 中各自注册子路由。旧书签沿用相同组件、参数和草稿键，权限仍由路由注册表判断。
export const staticPageRenderers = [
  ["/exams/new", ({ navigate }, user) => <CreateExamPage user={user} onNavigate={navigate} />],
  ["/organization/setup", ({ navigate }) => <OrganizationSetupPage onNavigate={navigate} />],
  ["/members/students", (_params, user) => <StudentManagementPage currentUser={user} />],
  ["/members/classes", (_params, user) => <ClassManagementPage currentUser={user} />],
  ["/members/teachers", (_params, user) => <TeacherManagementPage currentUser={user} />],
  ["/platform/getting-started", ({ navigate }) => <PlatformGettingStartedPage onNavigate={navigate} />],
  ["/platform/model-config", () => <PlatformModelConfigPage />],
  ["/ai-chat", (_params, user) => <SchoolAIChatPage key={`${user.tenant}:${user.id}`} user={user} />],
  ["/membership", (_params, user) => <SchoolMembershipPage key={`${user.tenant}:${user.id}`} school={user.school} />],
  ["/papers", ({ experience }, user) => <PaperRubricPage
    canManage={hasEveryPermission(user, ["exam:manage", "file:manage"])}
    canReadQuestionBank={hasEveryPermission(user, ["question_bank:read"])}
    canImportQuestionBank={hasEveryPermission(user, ["question_bank:read", "question_bank:create", "question_bank:edit"])}
    questionBankScope={`${user.tenant}:${user.id}`}
    canManageAssessment={administratorPermissions(user, experience)(["exam:manage"])}
  />],
  ["/question-bank", ({ path }, user) => <QuestionBankPage key={`${user.tenant}:${user.id}:${path}`} user={user} />],
  ["/capture", ({ navigate }, user) => <SubmissionCapturePage
    onNavigate={navigate}
    canManage={hasEveryPermission(user, ["submission:manage", "file:manage", "ocr:manage", "segment:manage"])}
    canManageProcessing={hasEveryPermission(user, ["capture:manage"])}
    canReadStudentNames={hasEveryPermission(user, ["org:manage"])}
  />],
  ["/grading", renderGrading],
  ["/arbitration", renderArbitration],
  ["/scores", renderScores],
  ["/reports", (_params, user) => <LearningReportsPage
    canRead={hasEveryPermission(user, ["report:read"])}
    canExport={hasEveryPermission(user, ["report:export"])}
  />],
  ["/system/status", () => <SystemStatusPage />],
  // 旧模型治理入口只要求 model:read。等 AppShell 替换地址并按目标权限复核后，才挂载模型管理页。
  ["/system/models", () => null],
  ["/account/sessions", renderAccount],
  ["/account/profile", renderAccount],
  ["/grading/subjective-batches", (_params, user) => <SubjectiveGradingBatchPage
    key={`${user.tenant}:${user.id}`} scopeKey={`${user.tenant}:${user.id}`}
  />]
] as const satisfies ReadonlyArray<readonly [path: `/${string}`, render: AppRouteRenderer]>;

const legacyPageRenderers = new Map<string, AppRouteRenderer>([
  ...staticPageRenderers,
  ["/dashboard", renderDashboard],
  ["/exams", renderExamList],
  ["/appeals", renderAppeals],
  // 旧入口等 AppShell 替换地址，列表只由新地址的子路由挂载，避免重复读取。
  ["/platform/schools", () => null],
  ["/audit", () => null]
]);

export function useAppRouteRenderer(matchedPage?: AppRouteRenderer) {
  const { user } = useAuth();
  return function renderAppRouteContent(params: Readonly<AppRouteParams>): ReactNode {
    // 子路由复核 beforeLoad 结果。旧地址、模拟页和解析失败的地址仍走下面的注册表校验。
    if (matchedPage) return matchedPage(params, user);
    const { route, path, experience, navigationExperience, examWorkspace, navigate } = params;
    // 未知地址先显示未找到；有效深链接还要检查产品身份、路由和考试分区，菜单可见性不能代替此边界。
    if (route === notFoundRoute) return <NotFoundState onBack={() => navigate("/dashboard")} />;
    if (!hasExperienceAccess(user, experience) || !hasRouteAccess(user, route, experience)) {
      return renderForbiddenPage(params, user);
    }
    if (examWorkspace && !hasExamWorkspaceSectionAccess(experience, examWorkspace.section)) {
      return <ForbiddenState scope="exam" feature={route.title} onBack={() => navigate("/dashboard")} />;
    }
    const managementExam = managementExamFromPath(path);
    // 旧书签由 AppShell 补工作端。等替换后的子路由挂载，避免旧地址先读取一次整场总览或学科投影。
    if ((managementExam || examWorkspace) && !experienceFromPath(path)) return null;
    if (managementExam) return renderManagementExam(managementExam, params, user);
    if (examWorkspace) return renderExamWorkspace(params);
    const renderPage = legacyPageRenderers.get(route.path);
    if (renderPage) return renderPage(params, user);
    return <ModulePage route={route} experience={navigationExperience} onNavigate={navigate} />;
  };
}
