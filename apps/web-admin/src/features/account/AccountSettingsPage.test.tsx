// @vitest-environment jsdom
import { App } from "antd";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionUser } from "../../auth/session";
import { AuthProvider } from "../../auth/AuthContext";
import { ApiClientError } from "../../api/client";
import { AccountProfilePage } from "./AccountProfilePage";
import { SessionManagementPage } from "./SessionManagementPage";

const mocks = vi.hoisted(() => ({ profile: vi.fn(), update: vi.fn(), sessions: vi.fn(), events: vi.fn(), password: vi.fn(), revoke: vi.fn(), all: vi.fn() }));
vi.mock("../../api/auth", () => ({
  getAccountProfile: mocks.profile, updateAccountProfile: mocks.update, listSessions: mocks.sessions, listSecurityEvents: mocks.events,
  changePassword: mocks.password, revokeSession: mocks.revoke, logoutAll: mocks.all,
}));
const teacher: SessionUser = {
  id: "self", username: "grader-self", displayName: "本人教师", name: "本人教师", role: "grader", roles: ["grader"],
  tenant: "self-school", school: "本校", currentExam: "", permissions: [], publicComputer: false,
  organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school-self"], gradeIds: [], classIds: [] },
};

const profile = { id: "self", username: "grader-self", display_name: "本人教师", phone_masked: "138****8000", employee_no: "T-001", school_id: "school-self", teaching_subjects: ["mathematics"], roles: ["grader"] };

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("matchMedia", () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {} }));
  const computedStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation(element => computedStyle(element));
  mocks.profile.mockResolvedValue({ profile });
  mocks.update.mockReset();
  mocks.sessions.mockResolvedValue({ sessions: [] });
  mocks.events.mockResolvedValue({ events: [] });
  mocks.password.mockResolvedValue({});
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

// 并行运行时，真实 AntD 账户表单的渲染和可访问名称查询可能超过默认测试时限。
describe("unified account settings", { timeout: 15_000 }, () => {
  it("shows profile, teaching subjects and password controls on one page with a single heading", async () => {
    const view = render(<App><AuthProvider user={teacher} logout={vi.fn()}><AccountProfilePage onNavigate={vi.fn()} /></AuthProvider></App>);
    await screen.findByText("数学");
    await screen.findByRole("button", { name: "更新密码" });
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("个人信息与账户安全");
    expect(view.container.querySelectorAll('input[type="password"]')).toHaveLength(3);
    expect(screen.getAllByRole("button", { name: "刷新" })).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "刷新" }));
    await waitFor(() => expect(mocks.profile).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(mocks.sessions).toHaveBeenCalledTimes(2));
    expect(mocks.events).toHaveBeenCalledTimes(2);
  });

  it("基本资料只允许编辑姓名、教职工号和手机号，旧乱码按原值校验，空手机号不覆盖原号", async () => {
    const saved = vi.fn();
    const administrator = { ...teacher, roles: ["school_admin"] };
    mocks.profile.mockResolvedValue({ profile: { ...profile, display_name: "??????", roles: administrator.roles } });
    mocks.update.mockResolvedValue({ profile: { ...profile, display_name: "赵老师", roles: administrator.roles }, login_identity_changed: false });
    render(<App><AuthProvider user={administrator} logout={vi.fn()} onProfileSaved={saved}><AccountProfilePage onNavigate={vi.fn()} /></AuthProvider></App>);
    fireEvent.click(await screen.findByRole("button", { name: "编辑资料" }));
    const form = within(screen.getByRole("form", { name: "编辑基本资料" }));
    expect(form.getByText("grader-self")).toBeTruthy();
    expect(form.getByText("本校")).toBeTruthy();
    expect(form.getAllByRole("textbox").map(field => (field as HTMLInputElement).value)).toEqual(["", "T-001", ""]);
    expect((screen.getByRole("button", { name: "刷新" }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.change(form.getByLabelText("姓名"), { target: { value: " 赵老师 " } });
    fireEvent.click(form.getByRole("button", { name: "保存资料" }));
    await screen.findByText("赵老师");
    expect(mocks.update).toHaveBeenCalledExactlyOnceWith({
      display_name: "赵老师", employee_no: "T-001", expected_display_name: "??????",
      expected_employee_no: "T-001", expected_phone_masked: "138****8000",
    });
    expect(saved).toHaveBeenCalledExactlyOnceWith("赵老师", false);
    expect(screen.queryByRole("form", { name: "编辑基本资料" })).toBeNull();
  });

  it("号码校验失败不提交，清空工号和换号只提交一次，依据服务端结果提示重新登录", async () => {
    const saved = vi.fn();
    let resolveSave!: (value: unknown) => void;
    mocks.update.mockReturnValueOnce(new Promise(resolve => { resolveSave = resolve; }));
    render(<App><AuthProvider user={teacher} logout={vi.fn()} onProfileSaved={saved}><AccountProfilePage onNavigate={vi.fn()} /></AuthProvider></App>);
    fireEvent.click(await screen.findByRole("button", { name: "编辑资料" }));
    const form = screen.getByRole("form", { name: "编辑基本资料" });
    fireEvent.change(screen.getByLabelText("手机号"), { target: { value: "138****8000" } });
    fireEvent.submit(form);
    expect(screen.getByText("请输入有效的中国大陆手机号。")).toBeTruthy();
    expect(mocks.update).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("教职工号"), { target: { value: "" } });
    fireEvent.change(screen.getByLabelText("手机号"), { target: { value: "13900001001" } });
    expect(screen.getByText("登录信息变更后，所有设备都需要重新登录。")).toBeTruthy();
    fireEvent.submit(form);
    fireEvent.submit(form);
    expect(mocks.update).toHaveBeenCalledExactlyOnceWith({
      display_name: "本人教师", employee_no: "", phone: "13900001001",
      expected_display_name: "本人教师", expected_employee_no: "T-001", expected_phone_masked: "138****8000",
    });
    expect(saved).not.toHaveBeenCalled();
    await act(async () => resolveSave({ profile: { ...profile, employee_no: "", phone_masked: "139****1001" }, login_identity_changed: true }));
    expect(saved).toHaveBeenCalledExactlyOnceWith("本人教师", true);
    expect(screen.getByText("139****1001")).toBeTruthy();
  });

  it("学生身份不能自行设置教职工号，修改显示名时保留已有绑定", async () => {
    const student = { ...teacher, roles: ["student"] };
    mocks.profile.mockResolvedValueOnce({ profile: { ...profile, roles: student.roles } });
    mocks.update.mockResolvedValueOnce({ profile: { ...profile, roles: student.roles, display_name: "同学甲" }, login_identity_changed: false });
    render(<App><AuthProvider user={student} logout={vi.fn()}><AccountProfilePage onNavigate={vi.fn()} /></AuthProvider></App>);
    fireEvent.click(await screen.findByRole("button", { name: "编辑资料" }));
    expect(screen.queryByLabelText("教职工号")).toBeNull();
    fireEvent.change(screen.getByLabelText("姓名"), { target: { value: "同学甲" } });
    fireEvent.submit(screen.getByRole("form", { name: "编辑基本资料" }));
    await screen.findByText("同学甲");
    expect(mocks.update).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ employee_no: "T-001", expected_employee_no: "T-001" }));
  });

  it("拒绝空姓名，冲突时保留输入，取消后仍显示原始资料", async () => {
    const saved = vi.fn();
    mocks.update.mockRejectedValueOnce(new ApiClientError(409, "managed_user_profile_conflict", "conflict"));
    render(<App><AuthProvider user={teacher} logout={vi.fn()} onProfileSaved={saved}><AccountProfilePage onNavigate={vi.fn()} /></AuthProvider></App>);
    fireEvent.click(await screen.findByRole("button", { name: "编辑资料" }));
    const form = screen.getByRole("form", { name: "编辑基本资料" });
    fireEvent.change(screen.getByLabelText("姓名"), { target: { value: "   " } });
    fireEvent.submit(form);
    expect(screen.getByText("请输入有效的姓名。")).toBeTruthy();
    expect(mocks.update).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText("姓名"), { target: { value: "新姓名" } });
    fireEvent.submit(form);
    await screen.findByText(/资料已被更新/);
    expect(screen.getByDisplayValue("新姓名")).toBeTruthy();
    expect(saved).not.toHaveBeenCalled();
    fireEvent.click(within(form).getByRole("button", { name: /取\s*消/ }));
    expect(screen.getByText("本人教师")).toBeTruthy();
    expect(screen.queryByDisplayValue("新姓名")).toBeNull();
    expect(mocks.update).toHaveBeenCalledOnce();
  });

  it("keeps same-page password changes and the logout callback wired to the original API", async () => {
    const logout = vi.fn();
    render(<App><AuthProvider user={teacher} logout={logout}><AccountProfilePage onNavigate={vi.fn()} /></AuthProvider></App>);
    await screen.findByRole("button", { name: "更新密码" });
    fireEvent.change(screen.getByLabelText("当前密码"), { target: { value: "synthetic-current-password" } });
    fireEvent.change(screen.getByLabelText("新密码", { exact: true }), { target: { value: "synthetic-next-password" } });
    fireEvent.change(screen.getByLabelText("确认新密码"), { target: { value: "synthetic-next-password" } });
    fireEvent.click(screen.getByRole("button", { name: "更新密码" }));
    await waitFor(() => expect(mocks.password).toHaveBeenCalledWith({ current_password: "synthetic-current-password", new_password: "synthetic-next-password" }));
    expect(logout).toHaveBeenCalledTimes(1);
  });

  it("ignores a superseded security refresh and keeps the newest device result", async () => {
    let resolveFirst!: (value: unknown) => void;
    mocks.sessions.mockReturnValueOnce(new Promise(resolve => { resolveFirst = resolve; }));
    mocks.sessions.mockResolvedValueOnce({ sessions: [{ id: "new", device_name: "最新设备", current: true, session_type: "browser", last_seen_at: "2026-11-02T00:00:00Z", expires_at: "2026-11-03T00:00:00Z" }] });
    const view = render(<App><SessionManagementPage embedded refreshVersion={0} onLoggedOut={vi.fn()} /></App>);
    view.rerender(<App><SessionManagementPage embedded refreshVersion={1} onLoggedOut={vi.fn()} /></App>);
    fireEvent.click(await screen.findByRole("button", { name: "展开安全活动" }));
    await screen.findByText("最新设备");
    await act(async () => resolveFirst({ sessions: [{ id: "old", device_name: "过期设备", current: false, session_type: "browser", last_seen_at: "2026-11-01T00:00:00Z", expires_at: "2026-11-03T00:00:00Z" }] }));
    await waitFor(() => expect(screen.queryByText("过期设备")).toBeNull());
    expect(screen.getByText("最新设备")).toBeTruthy();
  });
});
