// @vitest-environment jsdom
import { StrictMode, type ReactNode } from "react";
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DashboardSummary } from "../../api/dashboard";
import type { SessionUser } from "../../auth/session";
import { DashboardPage } from "./DashboardPage";

const api = vi.hoisted(() => ({ summary: vi.fn(), systemStatus: vi.fn() }));
vi.mock("../../api/dashboard", () => ({ getDashboardSummary: api.summary }));
vi.mock("../../api/system", () => ({ getSystemStatus: api.systemStatus }));
vi.mock("../onboarding/queries", () => ({ useOnboardingReadiness: () => ({ data: undefined }) }));
vi.mock("../onboarding/ReadinessBanner", () => ({ ReadinessBanner: () => null }));
vi.mock("./SchoolDashboard", () => ({ SchoolDashboard: ({ reviewTeachers, reviewTeacherSummary }: { reviewTeachers?: Array<{ display_name: string }>; reviewTeacherSummary?: { online_count: number } }) => <div>{reviewTeachers?.[0]?.display_name}{reviewTeacherSummary ? <span>在线 {reviewTeacherSummary.online_count}</span> : null}</div> }));
vi.mock("../../components/common/PageState", () => ({
  LoadingState: () => <p>读取中</p>, ErrorState: ({ message }: { message: string }) => <p>{message}</p>, EmptyState: () => <p>暂无数据</p>
}));
vi.mock("../../components/common/StatusTag", () => ({ StatusTag: ({ children }: { children: ReactNode }) => <span>{children}</span> }));
vi.mock("framer-motion", () => ({ motion: { section: ({ children }: { children: ReactNode }) => <section>{children}</section> } }));
vi.mock("antd", () => ({
  Alert: ({ message }: { message: string }) => <p>{message}</p>, Button: ({ children, onClick }: { children: ReactNode; onClick?: () => void }) => <button type="button" onClick={onClick}>{children}</button>, Space: ({ children }: { children: ReactNode }) => <div>{children}</div>
}));
const user = { id: "admin", tenant: "school", school: "示例学校", roles: ["school_admin"], permissions: [] } as unknown as SessionUser;
function summary(name = "王老师"): DashboardSummary {
  return { updated_at: "2026-10-30T00:00:00Z", statistics: {}, organization_statistics: {}, blocking_issues: [], active_exams: [], recent_activities: [], warnings: [], review_teachers: [{ display_name: name }], review_teacher_summary: { online_count: 1 } } as unknown as DashboardSummary;
}
function deferred<T>() { let resolve!: (value: T) => void; const promise = new Promise<T>(done => { resolve = done; }); return { resolve, promise }; }
beforeEach(() => { vi.clearAllMocks(); vi.useFakeTimers(); api.summary.mockResolvedValue(summary()); Object.defineProperty(document, "visibilityState", { configurable: true, value: "visible" }); });
afterEach(() => { cleanup(); vi.useRealTimers(); });

describe("按角色加载工作台", () => {
  it("学校工作台只请求学校统计，并将内部诊断替换为业务提示", async () => {
    api.summary.mockResolvedValueOnce({
      ...summary(), warnings: ["MinIO I/O failure", "PostgreSQL timeout", "dead_letter", "task id 0123", "lease expired", "部分考试进度暂时无法读取"]
    });
    render(<DashboardPage user={user} onNavigate={vi.fn()} />);
    await act(async () => {});

    expect(screen.getByRole("heading", { name: "考试工作台" })).toBeTruthy();
    expect(screen.getByText("王老师")).toBeTruthy();
    expect(screen.getByText("部分考试进度暂时无法读取")).toBeTruthy();
    expect(screen.getAllByText("部分统计暂时不可用")).toHaveLength(5);
    expect(screen.queryByText(/MinIO|PostgreSQL|dead_letter|task id|\blease\b/i)).toBeNull();
    expect(screen.queryByRole("heading", { name: "平台工作台" })).toBeNull();
    expect(api.summary).toHaveBeenCalledOnce();
    expect(api.systemStatus).not.toHaveBeenCalled();
  });

  it("平台工作台只请求平台状态并显示服务状态", async () => {
    api.systemStatus.mockResolvedValueOnce({ dependencies: [{ name: "postgres", status: "ok" }] });
    render(<DashboardPage user={{ ...user, roles: ["platform_admin"], permissions: ["system:read"] }} onNavigate={vi.fn()} />);
    await act(async () => {});

    expect(screen.getByRole("heading", { name: "平台工作台" })).toBeTruthy();
    expect(screen.getByText("服务状态")).toBeTruthy();
    expect(screen.getByText("数据库")).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "考试工作台" })).toBeNull();
    expect(api.systemStatus).toHaveBeenCalledOnce();
    expect(api.summary).not.toHaveBeenCalled();
  });
});

describe("工作台在线教师刷新边界", () => {
  it("当前可见页30秒刷新，隐藏停止请求，返回可见立即刷新，离开页面停止", async () => {
    const page = render(<DashboardPage user={user} onNavigate={vi.fn()} />);
    await act(async () => {});
    expect(screen.getByText("王老师")).toBeTruthy();
    expect(screen.getByText("在线 1")).toBeTruthy();
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(api.summary).toHaveBeenCalledTimes(2);
    Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
    document.dispatchEvent(new Event("visibilitychange"));
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(api.summary).toHaveBeenCalledTimes(2);
    Object.defineProperty(document, "visibilityState", { configurable: true, value: "visible" });
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
    expect(api.summary).toHaveBeenCalledTimes(3);
    page.unmount();
    await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    expect(api.summary).toHaveBeenCalledTimes(3);
  });
  it("切换身份后旧学校响应不能覆盖新学校教师", async () => {
    const old = deferred<DashboardSummary>();
    api.summary.mockReturnValueOnce(old.promise).mockResolvedValueOnce(summary("新学校老师"));
    const page = render(<DashboardPage user={user} onNavigate={vi.fn()} />);
    page.rerender(<DashboardPage user={{ ...user, id: "next-admin", tenant: "next-school" }} onNavigate={vi.fn()} />);
    await act(async () => {});
    expect(screen.getByText("新学校老师")).toBeTruthy();
    await act(async () => { old.resolve(summary("旧学校老师")); });
    expect(screen.queryByText("旧学校老师")).toBeNull();
    expect(screen.getByText("新学校老师")).toBeTruthy();
  });

  it("同账号学校授权变化也清除旧工作台，迟到的校外统计不回填", async () => {
    const old = deferred<DashboardSummary>();
    api.summary.mockReturnValueOnce(old.promise).mockResolvedValueOnce(summary("本校老师"));
    const scope = { resolved: true, tenantWide: false, schoolIds: ["local", "foreign"], gradeIds: [], classIds: [] };
    const page = render(<DashboardPage user={{ ...user, organizationScope: scope }} onNavigate={vi.fn()} />);
    page.rerender(<DashboardPage user={{ ...user, organizationScope: { ...scope, schoolIds: ["local"] } }} onNavigate={vi.fn()} />);
    await act(async () => {});
    expect(screen.getByText("本校老师")).toBeTruthy();
    await act(async () => { old.resolve(summary("外校老师")); });
    expect(screen.queryByText("外校老师")).toBeNull();
    expect(screen.getByText("本校老师")).toBeTruthy();
  });
  it("机构管理员不显示学校教师看板，也不启用在线轮询", async () => {
    render(<DashboardPage user={{ ...user, roles: ["tenant_admin"] }} onNavigate={vi.fn()} />);
    await act(async () => {});
    expect(screen.queryByText("王老师")).toBeNull();
    expect(screen.queryByText("在线 1")).toBeNull();
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(api.summary).toHaveBeenCalledTimes(1);
  });
  it("严格模式重新挂载仍能读取结果，刷新进行中不重叠发起定时请求", async () => {
    const pending = deferred<DashboardSummary>();
    api.summary.mockReturnValue(pending.promise);
    render(<StrictMode><DashboardPage user={user} onNavigate={vi.fn()} /></StrictMode>);
    expect(api.summary).toHaveBeenCalledTimes(2);
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(api.summary).toHaveBeenCalledTimes(2);
    await act(async () => { pending.resolve(summary()); });
    expect(screen.getByText("王老师")).toBeTruthy();
  });
});
