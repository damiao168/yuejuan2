// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ConfigProvider } from "antd";
import { useEffect, type ComponentProps, type ReactNode } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { AuthUser } from "../api/auth";
import { SESSION_EXPIRED_EVENT } from "../api/client";
import type { ManagementExam } from "../api/exams";
import type { PlatformSchoolListFilter, PlatformSchoolListResponse, PlatformSchoolSummary } from "../api/platformSchools";
import type { CreateExamPage } from "../features/exams/create/CreateExamPage";
import type { ManagementExamOverviewPage } from "../features/exams/management/ManagementExamOverviewPage";
import type { AuditLogPage } from "../pages/AuditLogPage";
import type { ExamStudentScopePage } from "../pages/ExamPreparationPage";
import type { PaperRubricPage } from "../pages/PaperRubricPage";
import type { QuestionAppealCenterPage } from "../pages/QuestionAppealCenterPage";
import { appRouter, createAppRouter } from "./appRouter";
import { createRouteRegistry } from "./routes";

const state = vi.hoisted(() => ({
  currentUser: vi.fn(),
  dashboardMount: vi.fn(),
  accountModule: Promise.resolve(),
  appealsModule: Promise.resolve(),
  appealsMount: vi.fn(),
  auditMount: vi.fn(),
  modelConfigMount: vi.fn(),
  overviewModule: Promise.resolve(),
  overviewMount: vi.fn(),
  workspace: vi.fn(),
  examList: vi.fn(),
  examDetail: vi.fn(),
  schoolList: vi.fn<(filter: PlatformSchoolListFilter, signal: AbortSignal) => Promise<PlatformSchoolListResponse>>()
}));

vi.mock("../api/auth", () => ({ getCurrentUser: state.currentUser }));
vi.mock("../api/exams", async (original) => ({
  ...await original<typeof import("../api/exams")>(),
  listAllManagementExams: state.examList,
  getManagementExam: state.examDetail
}));
vi.mock("../api/org", () => ({
  listSchools: async () => ({ schools: [] }),
  listGrades: async () => ({ grades: [] }),
  listClasses: async () => ({ classes: [] })
}));
vi.mock("../api/platformSchools", () => ({ listPlatformSchools: state.schoolList }));
vi.mock("../features/platform/schools/SchoolSummaryTable", () => ({
  // 路由集成只读取列表交给表格的数据。真实表格交互由 SchoolSummaryTable.test.tsx 验证。
  SchoolSummaryTable: ({ schools }: { schools: PlatformSchoolSummary[] }) => (
    <ul>{schools.map((school) => <li key={school.tenant_id}>{school.name}</li>)}</ul>
  )
}));
vi.mock("../auth/FirstPasswordChange", () => ({ FirstPasswordChange: () => <p>首次登录请修改密码</p> }));
vi.mock("../auth/stepUpContext", async (original) => ({
  ...await original<typeof import("../auth/stepUpContext")>(),
  StepUpProvider: ({ children }: { children: ReactNode }) => children,
  useStepUp: () => ({})
}));
vi.mock("./layout/AppLayout", () => ({ AppLayout: ({ children }: { children: ReactNode }) => <main>{children}</main> }));
vi.mock("../features/business-commands/PendingBusinessCommands", () => ({ PendingBusinessCommands: () => null }));
vi.mock("../features/onboarding/OnboardingGate", () => ({ OnboardingGate: () => null }));
vi.mock("../features/school-assistant/SchoolAssistantProvider", () => ({
  SchoolAssistantProvider: ({ children }: { children: ReactNode }) => children
}));
vi.mock("../pages/LoginPage", () => ({ LoginPage: () => <p>登录表单</p> }));
vi.mock("../pages/ActivationPage", () => ({ ActivationPage: () => <p>激活账号</p> }));
vi.mock("../pages/RecoveryPage", () => ({ RecoveryPage: () => <p>找回账号</p> }));
vi.mock("../pages/DashboardPage", () => ({
  DashboardPage: function DashboardPage() {
    useEffect(() => { state.dashboardMount(); }, []);
    return <label>工作台草稿<input defaultValue="草稿" /></label>;
  }
}));
vi.mock("../pages/TeacherDashboardPage", () => ({ TeacherDashboardPage: () => <p>教师工作台内容</p> }));
vi.mock("../pages/AccountProfilePage", async () => {
  await state.accountModule;
  return { AccountProfilePage: () => <p>账户资料内容</p> };
});
vi.mock("../features/exams/create/CreateExamPage", () => ({
  CreateExamPage: ({ user }: ComponentProps<typeof CreateExamPage>) => <p>新建考试租户 {user.tenant}</p>
}));
vi.mock("../pages/PlatformModelConfigPage", () => ({
  PlatformModelConfigPage: function ModelConfigPage() {
    useEffect(() => { state.modelConfigMount(); }, []);
    return <p>模型配置内容</p>;
  }
}));
vi.mock("../pages/QuestionAppealCenterPage", async () => {
  await state.appealsModule;
  return {
    QuestionAppealCenterPage: function AppealPage(props: ComponentProps<typeof QuestionAppealCenterPage>) {
      useEffect(() => { state.appealsMount(); }, []);
      return <>
        <label>复核回复草稿<input defaultValue="复核草稿" /></label>
        {props.canWork ? <p>个人复核入口</p> : null}
        {props.canManage ? <p>复核管理入口</p> : null}
        {props.canReadIdentities ? <p>学生身份</p> : null}
        {props.canManageScores ? <p>管理成绩</p> : null}
      </>;
    }
  };
});
vi.mock("../pages/AuditLogPage", () => ({
  AuditLogPage: function AuditPage({ canRead, canExport, tenantName }: ComponentProps<typeof AuditLogPage>) {
    useEffect(() => { state.auditMount(); }, []);
    return <>
      <label>审计筛选<input /></label>
      {canRead ? <p>审计租户 {tenantName}</p> : null}
      {canExport ? <p>允许导出审计记录</p> : null}
    </>;
  }
}));
vi.mock("../features/exams/management/ManagementExamOverviewPage", async () => {
  await state.overviewModule;
  return {
    ManagementExamOverviewPage: function Overview({ kind, examId }: ComponentProps<typeof ManagementExamOverviewPage>) {
      useEffect(() => { state.overviewMount(kind, examId); }, [kind, examId]);
      return <p>考试总览 {examId}</p>;
    }
  };
});
vi.mock("../api/workspace", () => ({ getExamWorkspace: state.workspace }));
// 保留真实工作区查询和只读上下文，只替换布局和分区页面，观察实际收到的定位与权限。
vi.mock("../features/exams/workspace/ExamWorkspaceLayout", () => ({
  ExamWorkspaceLayout: ({ moduleContent }: { moduleContent?: ReactNode }) => moduleContent
}));
vi.mock("../pages/ExamPreparationPage", () => ({
  ExamStudentScopePage: ({ examId, canManage }: ComponentProps<typeof ExamStudentScopePage>) =>
    <p>学生范围 {examId} {canManage ? "可编辑" : "只读"}</p>
}));
vi.mock("../pages/PaperRubricPage", () => ({
  PaperRubricPage: (props: ComponentProps<typeof PaperRubricPage>) =>
    <p>{props.initialView} {props.fixedExamId} {props.initialQuestionId} {props.initialQuestionTarget} {props.canManage ? "可编辑" : "只读"}</p>
}));

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((complete) => { resolve = complete; });
  return { promise, resolve };
}

function actor(role = "school_admin", mustChangePassword = false): AuthUser {
  return {
    id: "actor", tenant_id: "school", tenant_code: "school", username: "actor", display_name: "Actor",
    status: "active", roles: [role], permissions: [], data_scope: {}, must_change_password: mustChangePassword
  };
}

function mount(path: string) {
  const history = createMemoryHistory({ initialEntries: [path] });
  const router = createAppRouter(history);
  const client = new QueryClient();
  render(<QueryClientProvider client={client}><RouterProvider router={router} /></QueryClientProvider>);
  return { router, history, client };
}

function exam(index: number, name = `期中联测 ${index}`): ManagementExam {
  return {
    id: `session-${index}`, kind: "session", school_id: "school", grade_id: "grade",
    name, exam_type: "midterm_exam", revision: 1, created_by: "actor", class_ids: [], default_class_ids: [],
    inherited_subject_ids: [], exams: [],
    progress: { status: "configured", label: "准备中", total_count: 0, ready_count: 0, published_count: 0, counts: {} },
    scope_complete: true, can_manage: true, can_edit: true, can_archive: false, can_restore: false
  };
}

describe("TanStack 管理端工作台子路由", () => {
  beforeEach(() => {
    vi.stubGlobal("scrollTo", vi.fn());
    state.currentUser.mockReset().mockRejectedValue(new Error("未登录"));
    state.dashboardMount.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("等待外壳恢复会话，查询变更保留草稿，账户模块未就绪时保留当前 DOM", async ({ onTestFinished }) => {
    const session = deferred<{ user: AuthUser }>();
    const account = deferred<void>();
    onTestFinished(() => account.resolve());
    state.currentUser.mockReturnValue(session.promise);
    state.accountModule = account.promise;
    const { router, history } = mount("/admin/dashboard?filter=one");

    expect(await screen.findByText("正在恢复登录状态")).toBeTruthy();
    expect(state.currentUser).toHaveBeenCalledTimes(1);
    expect(state.dashboardMount).not.toHaveBeenCalled();
    await act(async () => session.resolve({ user: actor() }));
    const draft = await screen.findByLabelText<HTMLInputElement>("工作台草稿");
    const currentStage = draft.closest(".route-content-stage");
    fireEvent.change(draft, { target: { value: "尚未提交" } });

    await act(async () => history.push("/admin/dashboard?filter=two"));
    await waitFor(() => expect(router.state.resolvedLocation?.searchStr).toBe("?filter=two"));
    expect(screen.getByLabelText("工作台草稿")).toBe(draft);
    expect(draft.value).toBe("尚未提交");
    expect(state.dashboardMount).toHaveBeenCalledTimes(1);

    await act(async () => history.push("/admin/account/profile"));
    await waitFor(() => expect(currentStage?.hasAttribute("inert")).toBe(true));
    expect(screen.getByLabelText("工作台草稿")).toBe(draft);
    expect(router.state.matches[1]?.routeId).toBe("/$experience/account/profile");
    expect(router.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));

    // 回退先取消候选页；模块稍后完成也不能重新换掉仍在编辑的工作台。
    await act(async () => history.back());
    await waitFor(() => expect(currentStage?.hasAttribute("inert")).toBe(false));
    await act(async () => account.resolve());
    expect(draft.value).toBe("尚未提交");
    expect(screen.getByLabelText("工作台草稿")).toBe(draft);
    expect(screen.queryByText("账户资料内容")).toBeNull();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/dashboard");

    await act(async () => history.push("/admin/account/profile"));
    expect(await screen.findByText("账户资料内容")).toBeTruthy();
    await waitFor(() => expect(screen.queryByLabelText("工作台草稿")).toBeNull());
  });

  it("教师的旧首页保留查询段并改为阅卷端地址，管理端直达继续显示权限提示", async () => {
    state.currentUser.mockResolvedValue({ user: actor("teacher") });
    const { router, history } = mount("/dashboard?source=bookmark");
    expect(await screen.findByText("教师工作台内容")).toBeTruthy();
    await waitFor(() => expect(router.state.resolvedLocation?.href).toBe("/teacher/dashboard?source=bookmark"));

    await act(async () => history.push("/admin/dashboard"));
    expect(await screen.findByText("暂时不能使用工作总览")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/dashboard");
    expect(state.dashboardMount).not.toHaveBeenCalled();
    expect(screen.queryByText("教师工作台内容")).toBeNull();
  });

  it.each([false, true])("直达管理端时仅展示会话要求的界面，首次改密状态 %s", async (mustChangePassword) => {
    if (mustChangePassword) state.currentUser.mockResolvedValue({ user: actor("school_admin", true) });
    const { router } = mount("/admin/dashboard");
    expect(await screen.findByText(mustChangePassword ? "首次登录请修改密码" : "登录表单")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/dashboard");
    expect(state.dashboardMount).not.toHaveBeenCalled();
  });
});

describe("TanStack 顶层业务子路由", () => {
  beforeEach(() => {
    vi.stubGlobal("scrollTo", vi.fn());
    state.currentUser.mockReset();
    state.modelConfigMount.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  // 用生产注册表枚举入口，避免漏掉无菜单的旧别名。直接加载匹配，先检查外壳重定向前的 beforeLoad 结果。
  it.each(createRouteRegistry(false))("$path 在各声明工作端都有具体子路由", async ({ path, experiences }) => {
    for (const experience of Object.keys(experiences)) {
      const href = `/${experience}${path}?source=direct`;
      const router = createAppRouter(createMemoryHistory({ initialEntries: [href] }));
      await router.load();
      const match = router.state.matches[1];
      expect(match?.routeId, href).toBe(`/$experience${path}`);
      expect(match?.context.pageRenderer, href).toEqual(expect.any(Function));
    }
  });

  it("无工作端的账户安全书签先由兼容入口匹配，再保留查询段打开同一账户页", async () => {
    const path = "/account/sessions?source=bookmark";
    const initial = createAppRouter(createMemoryHistory({ initialEntries: [path] }));
    await initial.load();
    expect(initial.state.matches[1]?.routeId).toBe("/$");
    expect(initial.state.matches[1]?.context.pageRenderer).toBeUndefined();

    state.currentUser.mockResolvedValue({ user: actor("teacher") });
    const { router, history } = mount(path);
    await waitFor(() => expect(router.state.resolvedLocation?.href).toBe(`/teacher${path}`));
    expect(await screen.findByText("账户资料内容")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/account/sessions");
    expect(history.length).toBe(1);
  });

  it("新建考试独立于列表和动态考试路径，双角色切到教师端后拒绝访问", async () => {
    state.currentUser.mockResolvedValue({ user: { ...actor(), roles: ["school_admin", "teacher"], permissions: ["exam:manage"] } });
    const { router, history } = mount("/admin/exams/new?source=list");
    expect(await screen.findByText("新建考试租户 school")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/exams/new");
    await act(async () => history.push("/teacher/exams/new"));
    expect(await screen.findByText("暂时不能使用新建考试")).toBeTruthy();
    expect(screen.queryByText("新建考试租户 school")).toBeNull();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/exams/new");
  });

  it.each([
    { permissions: ["model:read", "model:config:manage"], allowed: true },
    { permissions: ["model:read"], allowed: false }
  ])("模型治理旧入口替换为治理标签，目标权限决定是否挂载模型配置页 $allowed", async ({ permissions, allowed }) => {
    state.currentUser.mockResolvedValue({ user: { ...actor("platform_admin"), permissions } });
    const { router, history } = mount("/admin/system/models?tab=old");
    await waitFor(() => expect(router.state.resolvedLocation?.href).toBe("/admin/platform/model-config?tab=governance"));
    expect(await screen.findByText(allowed ? "模型配置内容" : "暂时不能使用模型管理")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/platform/model-config");
    expect(history.length).toBe(1);
    expect(state.modelConfigMount).toHaveBeenCalledTimes(allowed ? 1 : 0);
  });
});

describe("TanStack 成绩复核子路由", () => {
  beforeEach(() => {
    vi.stubGlobal("scrollTo", vi.fn());
    state.currentUser.mockReset();
    state.appealsMount.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("复核模块加载时可以返回工作台草稿，直接进入后查询和锚点变化保留回复草稿", async ({ onTestFinished }) => {
    const appeals = deferred<void>();
    // 懒模块在用例间复用。前面的断言失败时，也要解除后续教师入口的等待。
    onTestFinished(() => appeals.resolve());
    state.appealsModule = appeals.promise;
    state.currentUser.mockResolvedValue({ user: { ...actor(), permissions: ["appeal:read", "appeal:manage"] } });
    const { router, history } = mount("/admin/dashboard");
    const dashboardDraft = await screen.findByLabelText<HTMLInputElement>("工作台草稿");
    fireEvent.change(dashboardDraft, { target: { value: "准备中的工作" } });

    await act(async () => history.push("/admin/appeals?source=dashboard#reply"));
    await waitFor(() => expect(dashboardDraft.closest(".route-content-stage")?.hasAttribute("inert")).toBe(true));
    expect(router.state.matches[1]?.routeId).toBe("/$experience/appeals");
    expect(state.appealsMount).not.toHaveBeenCalled();
    await act(async () => history.back());
    await waitFor(() => expect(dashboardDraft.closest(".route-content-stage")?.hasAttribute("inert")).toBe(false));
    await act(async () => appeals.resolve());
    expect(screen.getByLabelText("工作台草稿")).toBe(dashboardDraft);
    expect(dashboardDraft.value).toBe("准备中的工作");

    await act(async () => history.push("/admin/appeals?source=dashboard#reply"));
    const appealDraft = await screen.findByLabelText<HTMLInputElement>("复核回复草稿");
    expect(screen.getByText("复核管理入口")).toBeTruthy();
    fireEvent.change(appealDraft, { target: { value: "尚未提交的回复" } });
    await act(async () => history.push("/admin/appeals?source=menu#records"));
    await waitFor(() => expect(router.state.resolvedLocation?.href).toBe("/admin/appeals?source=menu#records"));
    expect(screen.getByLabelText("复核回复草稿")).toBe(appealDraft);
    expect(appealDraft.value).toBe("尚未提交的回复");
    expect(state.appealsMount).toHaveBeenCalledTimes(1);
  });

  it("双角色账号在教师入口只获得教师权限，旧书签保留查询段并进入默认工作端", async () => {
    state.currentUser.mockResolvedValue({ user: {
      ...actor("teacher"), roles: ["school_admin", "teacher"],
      permissions: ["appeal:read", "appeal:work", "appeal:manage", "org:manage", "score:manage"]
    } });
    const { router, history } = mount("/teacher/appeals?source=bookmark");
    expect(await screen.findByText("个人复核入口")).toBeTruthy();
    expect(screen.queryByText("复核管理入口")).toBeNull();
    expect(screen.queryByText("学生身份")).toBeNull();
    expect(screen.queryByText("管理成绩")).toBeNull();
    expect(router.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));

    await act(async () => history.push("/appeals?source=legacy"));
    await waitFor(() => expect(router.state.resolvedLocation?.href).toBe("/admin/appeals?source=legacy"));
    expect(await screen.findByText("复核管理入口")).toBeTruthy();
  });

  it.each([
    { role: "school_admin", permissions: [], path: "/admin/appeals" },
    { role: "platform_admin", permissions: ["appeal:read"], path: "/admin/appeals" },
    { role: "teacher", permissions: ["appeal:read"], path: "/admin/appeals" }
  ])("账号 $role 缺少对应入口授权时不挂载复核页", async ({ role, permissions, path }) => {
    state.currentUser.mockResolvedValue({ user: { ...actor(role), permissions } });
    const { router } = mount(path);
    expect(await screen.findByText("暂时不能使用成绩复核")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/appeals");
    expect(state.appealsMount).not.toHaveBeenCalled();
  });
});

describe("TanStack 操作审计子路由", () => {
  beforeEach(() => {
    vi.stubGlobal("scrollTo", vi.fn());
    state.currentUser.mockReset();
    state.auditMount.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it.each([
    { role: "platform_admin", tenant: "platform", path: "/admin/audit", canExport: false },
    { role: "tenant_admin", tenant: "district", path: "/admin/audit", canExport: true },
    { role: "school_admin", tenant: "school", path: "/admin/audit", canExport: false },
    { role: "auditor", tenant: "school", path: "/auditor/audit", canExport: true }
  ])("$role 直达 $path 时按会话传递租户和导出权限，查询变化保留筛选", async ({ role, tenant, path, canExport }) => {
    const permissions = canExport ? ["audit:read", "audit:export"] : ["audit:read"];
    state.currentUser.mockResolvedValue({ user: { ...actor(role), tenant_id: tenant, tenant_code: tenant, permissions } });
    const { router, history } = mount(`${path}?tenant=other`);
    expect(await screen.findByText(`审计租户 ${tenant}`)).toBeTruthy();
    expect(Boolean(screen.queryByText("允许导出审计记录"))).toBe(canExport);
    expect(router.state.matches[1]?.routeId).toBe("/$experience/audit");
    expect(router.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));
    const draft = screen.getByLabelText<HTMLInputElement>("审计筛选");
    fireEvent.change(draft, { target: { value: "未应用的条件" } });
    await act(async () => history.push(`${path}?source=menu#logs`));
    await waitFor(() => expect(router.state.resolvedLocation?.href).toBe(`${path}?source=menu#logs`));
    expect(screen.getByLabelText("审计筛选")).toBe(draft);
    expect(draft.value).toBe("未应用的条件");
    expect(state.auditMount).toHaveBeenCalledTimes(1);
  });

  it.each([
    { roles: ["auditor"], path: "/auditor/audit" },
    { roles: ["auditor", "school_admin"], path: "/admin/audit" }
  ])("旧书签替换为默认工作端 $path，保留查询段且只挂载一次", async ({ roles, path }) => {
    state.currentUser.mockResolvedValue({ user: { ...actor(), roles, permissions: ["audit:read"] } });
    const { router, history } = mount("/audit?source=bookmark");
    expect(await screen.findByText("审计租户 school")).toBeTruthy();
    expect(router.state.resolvedLocation?.href).toBe(`${path}?source=bookmark`);
    expect(router.state.matches[1]?.routeId).toBe("/$experience/audit");
    expect(history.length).toBe(1);
    expect(state.auditMount).toHaveBeenCalledTimes(1);
  });

  it.each([
    { roles: ["platform_admin", "auditor"], path: "/admin/audit", permissions: [], contact: "平台负责人" },
    { roles: ["platform_admin", "auditor"], path: "/auditor/audit", permissions: [], contact: "学校管理员" },
    { roles: ["school_admin"], path: "/admin/audit", permissions: ["audit:export"], contact: "学校管理员" },
    { roles: ["teacher", "auditor"], path: "/teacher/audit", permissions: ["audit:read"], contact: "学校管理员" },
    { roles: ["student", "auditor"], path: "/student/audit", permissions: ["audit:read"], contact: "学校管理员" },
    { roles: ["auditor"], path: "/admin/audit", permissions: ["audit:read"], contact: "学校管理员" }
  ])("$roles 无权进入 $path 时提示联系$contact，审计页不挂载", async ({ roles, path, permissions, contact }) => {
    state.currentUser.mockResolvedValue({ user: { ...actor(), roles, permissions } });
    const { router } = mount(path);
    expect(await screen.findByText("暂时不能使用操作审计")).toBeTruthy();
    expect(screen.getByText(`请联系${contact}核对账号职责与权限。`, { exact: false })).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/audit");
    expect(state.auditMount).not.toHaveBeenCalled();
  });

  it("教师误入管理端审计时停留在拒绝页，返回按钮使用本人工作端", async () => {
    state.currentUser.mockResolvedValue({ user: { ...actor("teacher"), permissions: ["audit:read"] } });
    const { router } = mount("/admin/audit");
    expect(await screen.findByText("暂时不能使用操作审计")).toBeTruthy();
    expect(router.state.resolvedLocation?.href).toBe("/admin/audit");
    fireEvent.click(screen.getByRole("button", { name: "返回工作台" }));
    expect(await screen.findByText("教师工作台内容")).toBeTruthy();
    expect(router.state.resolvedLocation?.href).toBe("/teacher/dashboard");
    expect(state.auditMount).not.toHaveBeenCalled();
  });
});

describe("TanStack 考试列表子路由", () => {
  beforeEach(() => {
    vi.stubGlobal("scrollTo", vi.fn());
    vi.stubGlobal("matchMedia", () => ({
      matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}
    }));
    state.currentUser.mockReset();
    state.examList.mockReset();
    state.examDetail.mockReset();
  });

  afterEach(() => {
    cleanup();
    window.history.replaceState(null, "", "/");
    vi.unstubAllGlobals();
  });

  it("考试进度直达且候选总览加载时返回，保留真实列表分页、搜索与编辑草稿", async ({ onTestFinished }) => {
    const overview = deferred<void>();
    onTestFinished(() => overview.resolve());
    state.overviewModule = overview.promise;
    state.currentUser.mockResolvedValue({ user: { ...actor(), permissions: ["exam:manage"] } });
    state.examList.mockResolvedValue({ exams: [...Array.from({ length: 11 }, (_, index) => exam(index + 1)), exam(12, "另一期考试")] });
    state.examDetail.mockResolvedValue({ exam: exam(11) });

    // 列表的初始进度来自浏览器查询段，使用与生产一致的 Browser History。
    window.history.replaceState(window.history.state, "", "/admin/exams?status=active");
    const client = new QueryClient();
    // 保留真实表格和抽屉，跳过 Ant 的运行时样式生成，避免 jsdom 查询按钮角色时反复计算样式。
    render(
      <ConfigProvider theme={{ zeroRuntime: true }}>
        <QueryClientProvider client={client}><RouterProvider router={appRouter} /></QueryClientProvider>
      </ConfigProvider>
    );
    expect(await screen.findByRole("button", { name: "期中联测 1" }, { timeout: 8_000 })).toBeTruthy();
    expect(appRouter.state.matches[1]?.routeId).toBe("/$experience/exams");
    expect(appRouter.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));
    expect(state.examList).toHaveBeenCalledExactlyOnceWith({ school_id: undefined, status: "active", archive: "active" });
    const search = screen.getByPlaceholderText<HTMLInputElement>("搜索考试名称");
    fireEvent.change(search, { target: { value: "期中联测" } });
    fireEvent.click(screen.getByRole("button", { name: "Page 2" }));
    const row = await screen.findByRole("button", { name: "期中联测 11" });
    expect(screen.queryByRole("button", { name: "另一期考试" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "编辑期中联测 11" }));
    const draft = await screen.findByLabelText<HTMLInputElement>("考试名称");
    fireEvent.change(draft, { target: { value: "尚未提交的考试名称" } });
    const currentStage = search.closest(".route-content-stage");
    await act(async () => appRouter.history.push("/admin/exams/overview/session/session-11"));
    await waitFor(() => expect(currentStage?.hasAttribute("inert")).toBe(true));
    expect(appRouter.state.matches[1]?.routeId).toBe("/$experience/exams/overview/$kind/$examId");
    expect(appRouter.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));
    expect(draft.isConnected).toBe(true);
    await act(async () => appRouter.history.back());
    await waitFor(() => expect(currentStage?.hasAttribute("inert")).toBe(false));
    await act(async () => overview.resolve());

    expect(appRouter.state.resolvedLocation?.href).toBe("/admin/exams?status=active");
    expect(screen.getByPlaceholderText("搜索考试名称")).toBe(search);
    expect(search.value).toBe("期中联测");
    expect(screen.getByRole("button", { name: "期中联测 11" })).toBe(row);
    expect(screen.queryByRole("button", { name: "期中联测 1" })).toBeNull();
    expect(screen.getByLabelText("考试名称")).toBe(draft);
    expect(draft.value).toBe("尚未提交的考试名称");
    expect(screen.queryByText("考试总览 session-11")).toBeNull();
    expect(state.examList).toHaveBeenCalledTimes(1);
    expect(state.examDetail).toHaveBeenCalledExactlyOnceWith("session", "session-11");
  }, 25_000);

  it.each([
    { role: "school_admin", permissions: [], path: "/admin/exams" },
    { role: "platform_admin", permissions: ["exam:manage"], path: "/admin/exams" },
    { role: "teacher", permissions: ["exam:manage"], path: "/teacher/exams" }
  ])("账号 $role 缺少考试列表授权时不读取考试", async ({ role, permissions, path }) => {
    state.currentUser.mockResolvedValue({ user: { ...actor(role), permissions } });
    const { router } = mount(path);
    expect(await screen.findByText("暂时不能使用考试管理")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/exams");
    expect(state.examList).not.toHaveBeenCalled();
  });
});

describe("TanStack 考试动态子路由", () => {
  const workspaceRoute = "/$experience/exams/$examId/$section";
  const overviewRoute = "/$experience/exams/overview/$kind/$examId";

  beforeEach(() => {
    vi.stubGlobal("scrollTo", vi.fn());
    state.currentUser.mockReset().mockResolvedValue({ user: { ...actor(), permissions: ["exam:manage", "org:manage", "file:manage"] } });
    state.overviewMount.mockReset();
    state.workspace.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("学科旧概览进入学生范围，换考试后按新投影关闭试题写入并保留答案定位", async () => {
    state.workspace
      .mockResolvedValueOnce({ workspace: { exam_status: "grading" } })
      .mockResolvedValueOnce({ workspace: { exam_status: "archived" } });
    const { router, history } = mount("/exams/math%2F1/overview?source=bookmark");
    expect(await screen.findByText("学生范围 math/1 可编辑")).toBeTruthy();
    expect(router.state.resolvedLocation?.href).toBe("/admin/exams/math%2F1/overview?source=bookmark");
    expect(router.state.matches[1]?.routeId).toBe(workspaceRoute);
    expect(router.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));
    expect(history.length).toBe(1);
    expect(state.workspace).toHaveBeenCalledExactlyOnceWith("math/1");

    await act(async () => history.push("/admin/exams/math%2F2/questions?question=q%2F2&target=answer"));
    expect(await screen.findByText("questions math/2 q/2 answer 只读")).toBeTruthy();
    expect(screen.queryByText("学生范围 math/1 可编辑")).toBeNull();
    expect(state.workspace).toHaveBeenNthCalledWith(2, "math/2");
    expect(state.workspace).toHaveBeenCalledTimes(2);
  });

  it.each(["session", "standalone"])("整场总览旧书签 %s 保留查询，按考试类型和解码后的编号只挂载一次", async kind => {
    const path = `/exams/overview/${kind}/exam%2F1?source=bookmark`;
    const { router, history } = mount(path);
    expect(await screen.findByText("考试总览 exam/1")).toBeTruthy();
    expect(router.state.resolvedLocation?.href).toBe(`/admin${path}`);
    expect(history.length).toBe(1);
    expect(router.state.matches[1]?.routeId).toBe(overviewRoute);
    expect(router.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));
    expect(state.overviewMount).toHaveBeenCalledExactlyOnceWith(kind, "exam/1");
    expect(state.workspace).not.toHaveBeenCalled();
  });

  it.each([
    { path: "/admin/exams/e/constructor", route: workspaceRoute, roles: ["school_admin"], permissions: ["exam:manage"] },
    { path: "/teacher/exams/e/grading", route: workspaceRoute, roles: ["school_admin", "teacher"], permissions: ["exam:manage", "review:work"] },
    { path: "/admin/exams/e/overview", route: workspaceRoute, roles: ["school_admin"], permissions: [] },
    { path: "/admin/exams/overview/session/e", route: overviewRoute, roles: ["platform_admin"], permissions: ["exam:manage"] },
    { path: "/admin/exams/overview/standalone/e", route: overviewRoute, roles: ["school_admin"], permissions: [] }
  ])("无权进入 $path 时提示申请范围，且不读取考试", async ({ path, route, roles, permissions }) => {
    state.currentUser.mockResolvedValue({ user: { ...actor(), roles, permissions } });
    const { router } = mount(path);
    const workspace = route === workspaceRoute;
    expect(await screen.findByText(workspace ? "暂时不能使用考试工作区" : "暂时不能使用考试管理")).toBeTruthy();
    expect(screen.getByText(workspace ? /请联系本场考试负责人/ : /请联系学校管理员/)).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe(route);
    expect(router.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));
    expect(state.workspace).not.toHaveBeenCalled();
    expect(state.overviewMount).not.toHaveBeenCalled();
  });

  it("不支持的整场考试类型显示未找到，不回落到考试列表或工作区", async () => {
    const { router } = mount("/admin/exams/overview/unknown/e");
    expect(await screen.findByText("未找到")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe(overviewRoute);
    expect(router.state.matches[1]?.context.pageRenderer).toBeUndefined();
    expect(state.workspace).not.toHaveBeenCalled();
    expect(state.overviewMount).not.toHaveBeenCalled();
  });
});

function schoolPage(name: string, nextCursor = "", total = 1): PlatformSchoolListResponse {
  return {
    schools: [{
      tenant_id: name, school_id: name, name, code: "TEST", status: "active", created_at: "2026-10-01T00:00:00Z",
      administrator: { admin_count: 1 },
      members: { accounts: 1, active_accounts: 1, administrators: 1, teachers: 0, graders: 0, students: 0, classes: 0 },
      usage: { input_tokens: 0, output_tokens: 0, cached_input_tokens: 0, reasoning_tokens: 0, total_tokens: 0, requests: 0, arbitration_requests: 0, estimated_cost_microusd: 0, window_days: 1 },
      model_health: { status: "unconfigured" }, exam_count: 0, attention_reasons: []
    }],
    summary: { total, active: 1, disabled: 0 }, next_cursor: nextCursor, has_more: Boolean(nextCursor)
  };
}

describe("TanStack 平台学校子路由", () => {
  const platformAdmin = { ...actor("platform_admin"), tenant_id: "platform", tenant_code: "platform", permissions: ["tenant:manage"] };

  beforeAll(async () => {
    // 先等 Vitest 转换真实页面模块，避免首次加载耗时影响会话恢复和列表交互的断言。
    await import("../pages/PlatformSchoolsPage");
  }, 25_000);

  beforeEach(() => {
    vi.stubGlobal("scrollTo", vi.fn());
    vi.stubGlobal("matchMedia", () => ({
      matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}
    }));
    state.currentUser.mockReset().mockResolvedValue({ user: platformAdmin });
    state.schoolList.mockReset();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("会话恢复后读取已提交地址的筛选，刷新失败保留旧分页，成功只替换第一页", async () => {
    const session = deferred<{ user: AuthUser }>();
    state.currentUser.mockReturnValue(session.promise);
    state.schoolList
      .mockResolvedValueOnce(schoolPage("第一所学校", "school-next", 3))
      .mockResolvedValueOnce(schoolPage("第二所学校", "school-last"))
      .mockRejectedValueOnce(new Error("刷新暂不可用"))
      .mockResolvedValueOnce(schoolPage("刷新后的学校"));
    const { router } = mount("/admin/platform/schools?note=a?b&status=active&model_health=warning&limit=500&cursor=invalid");
    expect(await screen.findByText("正在恢复登录状态")).toBeTruthy();
    expect(state.schoolList).not.toHaveBeenCalled();

    await act(async () => session.resolve({ user: platformAdmin }));
    expect(await screen.findByText("第一所学校")).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/platform/schools");
    expect(router.state.matches[1]?.context.pageRenderer).toEqual(expect.any(Function));
    const criteria = { status: "active", model_health: "warning", usage_window: "30d", sort: "created_at", order: "desc", limit: 50 };
    expect(state.schoolList).toHaveBeenNthCalledWith(1, { ...criteria, cursor: undefined }, expect.any(AbortSignal));
    fireEvent.click(screen.getByRole("button", { name: "加载更多学校" }));
    expect(await screen.findByText("第二所学校")).toBeTruthy();
    expect(state.schoolList).toHaveBeenNthCalledWith(2, { ...criteria, cursor: "school-next" }, expect.any(AbortSignal));
    expect(screen.getByText("共 3 所学校 · 1 使用中 · 0 已停用")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "刷新" }));
    expect(await screen.findByText("学校列表加载失败")).toBeTruthy();
    expect(screen.getByText("第二所学校")).toBeTruthy();
    expect(screen.getByRole("button", { name: "加载更多学校" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "刷新" }));
    expect(await screen.findByText("刷新后的学校")).toBeTruthy();
    expect(screen.queryByText("第二所学校")).toBeNull();
    expect(screen.queryByRole("button", { name: "加载更多学校" })).toBeNull();
    expect(state.schoolList).toHaveBeenNthCalledWith(3, { ...criteria, cursor: undefined }, expect.any(AbortSignal));
    expect(state.schoolList).toHaveBeenNthCalledWith(4, { ...criteria, cursor: undefined }, expect.any(AbortSignal));
    expect(state.schoolList).toHaveBeenCalledTimes(4);
  }, 15_000);

  it("切换筛选与失效会话都取消旧请求，迟到的结果不回填查询缓存", async () => {
    const append = deferred<PlatformSchoolListResponse>();
    const filtered = deferred<PlatformSchoolListResponse>();
    state.schoolList
      .mockResolvedValueOnce(schoolPage("原筛选学校", "old-cursor"))
      .mockReturnValueOnce(append.promise)
      .mockReturnValueOnce(filtered.promise);
    const { client } = mount("/admin/platform/schools");
    expect(await screen.findByText("原筛选学校")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "加载更多学校" }));
    await waitFor(() => expect(state.schoolList).toHaveBeenCalledTimes(2));
    const oldPageSignal = state.schoolList.mock.calls[1][1];

    // 即使旧 API 忽略 AbortSignal 并返回，游标也不能带到新筛选，旧响应不能覆盖新查询。
    fireEvent.change(screen.getByPlaceholderText("搜索学校名称、代码或管理员"), { target: { value: "另一条件" } });
    await waitFor(() => expect(state.schoolList).toHaveBeenCalledTimes(3));
    expect(oldPageSignal.aborted).toBe(true);
    expect(state.schoolList).toHaveBeenNthCalledWith(3, expect.objectContaining({ q: "另一条件", cursor: undefined }), expect.any(AbortSignal));
    await act(async () => append.resolve(schoolPage("迟到的分页")));
    expect(screen.queryByText("迟到的分页")).toBeNull();

    await act(async () => window.dispatchEvent(new Event(SESSION_EXPIRED_EVENT)));
    expect(await screen.findByText("登录表单")).toBeTruthy();
    expect(state.schoolList.mock.calls[2][1].aborted).toBe(true);
    await act(async () => filtered.resolve(schoolPage("旧会话的结果")));
    expect(client.getQueriesData({ queryKey: ["platform-schools"] })).toEqual([]);
  }, 15_000);

  it("旧入口替换到子路由并保留有效筛选，只读一次列表", async () => {
    state.schoolList.mockResolvedValue(schoolPage("旧书签学校"));
    const { router } = mount("/platform/schools?status=disabled&model_health=invalid");
    expect(await screen.findByText("旧书签学校")).toBeTruthy();
    expect(router.state.resolvedLocation?.href).toBe("/admin/platform/schools?status=disabled&model_health=invalid");
    expect(state.schoolList).toHaveBeenCalledExactlyOnceWith({
      status: "disabled", usage_window: "30d", sort: "created_at", order: "desc", limit: 50, cursor: undefined
    }, expect.any(AbortSignal));
  }, 10_000);

  it.each([
    { role: "platform_admin", permissions: [], path: "/admin/platform/schools" },
    { role: "school_admin", permissions: ["tenant:manage"], path: "/admin/platform/schools" },
    { role: "platform_admin", permissions: ["tenant:manage"], path: "/teacher/platform/schools" }
  ])("$role 按产品端、角色及租户管理权限检查深链接", async ({ role, permissions, path }) => {
    state.currentUser.mockResolvedValue({ user: { ...platformAdmin, roles: [role], permissions } });
    const { router } = mount(path);
    expect(await screen.findByText("暂时不能使用学校管理")).toBeTruthy();
    expect(screen.getByText(/请联系平台负责人核对账号职责与权限/)).toBeTruthy();
    expect(router.state.matches[1]?.routeId).toBe("/$experience/platform/schools");
    expect(state.schoolList).not.toHaveBeenCalled();
  });
});
