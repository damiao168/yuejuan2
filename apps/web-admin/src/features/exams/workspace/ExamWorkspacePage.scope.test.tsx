// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { ApiClientError } from "../../../api/client";
import { AuthProvider } from "../../../auth/AuthContext";
import { sessionAuthorizationKey, type SessionUser } from "../../../auth/session";
import { examWorkspaceKeys } from "../../../query/examWorkspace";
import { AuthenticatedRouteContent } from "../../../router/AuthenticatedRouteContent";
import { examWorkspaceFromPath, routeFromPath } from "../../../router/routes";
import { ExamWorkspacePage } from "./ExamWorkspacePage";

const api = vi.hoisted(() => ({ workspace: vi.fn() }));
vi.mock("../../../api/workspace", () => ({ getExamWorkspace: api.workspace }));
vi.mock("./ExamWorkspaceLayout", () => ({ ExamWorkspaceLayout: ({ moduleContent }: { moduleContent: React.ReactNode }) => <div>{moduleContent}</div> }));
vi.mock("../../../pages/ExamPreparationPage", () => ({
  ExamStudentScopePage: ({ canManage, onExamChanged }: { canManage: boolean; onExamChanged: () => void }) =>
    <button type="button" disabled={!canManage} onClick={onExamChanged}>保存学生范围</button>
}));
vi.mock("../../../components/common/PageState", () => ({ LoadingState: () => <p>加载授权考试</p>, ErrorState: () => <p>无权读取考试</p> }));
const user: SessionUser = { tenant: "tenant", id: "admin", username: "school-admin", displayName: "学校管理员", name: "学校管理员", role: "school_admin", school: "本校", currentExam: "未选择考试", roles: ["school_admin"], permissions: ["exam:manage"], organizationScope: {
  resolved: true, tenantWide: false, schoolIds: ["local", "foreign"], gradeIds: [], classIds: []
}, publicComputer: false };
afterEach(() => { cleanup(); vi.clearAllMocks(); });

it("同账号学校范围收紧后，不复用外校考试缓存，也不挂载业务模块", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 30_000 } } });
  client.setQueryData(examWorkspaceKeys.detail("foreign-exam", sessionAuthorizationKey(user)), { exam_status: "grading" });
  let reject!: (reason: unknown) => void;
  api.workspace.mockReturnValue(new Promise((_resolve, fail) => { reject = fail; }));
  const Module = vi.fn(() => <p>外校成绩模块</p>);
  const page = (currentUser: SessionUser) => <QueryClientProvider client={client}>
    <AuthProvider user={currentUser} logout={vi.fn()}>
      <ExamWorkspacePage examId="foreign-exam" section="scores" experience="admin" moduleContent={<Module />} onNavigate={vi.fn()} />
    </AuthProvider>
  </QueryClientProvider>;
  const view = render(page(user));
  expect(screen.getByText("外校成绩模块")).toBeTruthy();
  const localUser = { ...user, organizationScope: { ...user.organizationScope, schoolIds: ["local"] } };
  view.rerender(page(localUser));
  expect(screen.queryByText("外校成绩模块")).toBeNull();
  expect(Module).toHaveBeenCalledTimes(1);
  await act(async () => { reject(new ApiClientError(403, "resource_scope_forbidden", "forbidden")); });
  await screen.findByText("无权读取考试");
  expect(Module).toHaveBeenCalledTimes(1);
  client.clear();
});

it("重新读取被拒绝时，已有缓存不能继续展示或挂载业务模块", async () => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 30_000 } } });
  const key = examWorkspaceKeys.detail("exam", sessionAuthorizationKey(user));
  client.setQueryData(key, { exam_status: "grading" });
  api.workspace.mockRejectedValue(new ApiClientError(403, "resource_scope_forbidden", "forbidden"));
  render(<QueryClientProvider client={client}>
    <AuthProvider user={user} logout={vi.fn()}>
      <ExamWorkspacePage examId="exam" section="scores" experience="admin" moduleContent={<p>旧成绩模块</p>} onNavigate={vi.fn()} />
    </AuthProvider>
  </QueryClientProvider>);
  expect(screen.getByText("旧成绩模块")).toBeTruthy();
  await act(async () => { await client.invalidateQueries({ queryKey: key }); });
  await screen.findByText("无权读取考试");
  expect(screen.queryByText("旧成绩模块")).toBeNull();
  client.clear();
});

it.each([
  { exam_status: "archived", read_only: false },
  { exam_status: "grading", read_only: true }
])("学生范围保存后刷新同场投影，$exam_status / read_only=$read_only 时收回写权限", async (projection) => {
  const actor = { ...user, permissions: ["exam:manage", "org:manage"] };
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 30_000 } } });
  const path = "/admin/exams/exam%201/students";
  client.setQueryData(examWorkspaceKeys.detail("exam 1", sessionAuthorizationKey(actor)), { exam_status: "grading" });
  api.workspace.mockResolvedValue({ workspace: projection });
  render(<QueryClientProvider client={client}>
    <AuthProvider user={actor} logout={vi.fn()}>
      <AuthenticatedRouteContent path={path} route={routeFromPath(path)} examWorkspace={examWorkspaceFromPath(path)}
        experience="admin" navigationExperience="admin" navigate={vi.fn()} />
    </AuthProvider>
  </QueryClientProvider>);
  const save = await screen.findByRole<HTMLButtonElement>("button", { name: "保存学生范围" });
  expect(save.disabled).toBe(false);
  fireEvent.click(save);
  await vi.waitFor(() => expect(save.disabled).toBe(true));
  expect(api.workspace).toHaveBeenCalledExactlyOnceWith("exam 1");
  client.clear();
});
