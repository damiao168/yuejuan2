// @vitest-environment jsdom
import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AuthProvider } from "../../../auth/AuthContext";
import { sessionFromAuthUser } from "../../../auth/session";
import { ProcessingExceptionEvidence } from "./ProcessingExceptionEvidence";

const api = vi.hoisted(() => ({ context: vi.fn(), image: vi.fn() }));
vi.mock("../../../api/processing", () => ({ getProcessingExceptionContext: api.context, getProcessingExceptionImage: api.image }));
vi.mock("antd", () => ({
  Alert: ({ message, action }: { message: ReactNode; action?: ReactNode }) => <aside role="alert">{message}{action}</aside>,
  Button: ({ children, onClick }: { children: ReactNode; onClick?: () => void }) => <button onClick={onClick}>{children}</button>,
  Spin: () => <p>读取中</p>
}));

const user = sessionFromAuthUser({ id: "admin", tenant_id: "tenant", tenant_code: "school", username: "admin", display_name: "管理员", status: "active", roles: ["school_admin"], permissions: ["capture:manage"], data_scope: {} });
let client: QueryClient;
beforeEach(() => { vi.resetAllMocks(); client = new QueryClient(); });
afterEach(() => { cleanup(); client.clear(); vi.unstubAllGlobals(); });

function evidence(id: string, examId: string, onNavigate?: (path: string) => void) {
  return <AuthProvider user={user} logout={vi.fn()}><QueryClientProvider client={client}><ProcessingExceptionEvidence id={id} examId={examId} onNavigate={onNavigate} /></QueryClientProvider></AuthProvider>;
}

it("身份未匹配且原图失败时保留页面材料，并编码定位到匹配工作区", async () => {
  const examId = "exam/A?mode=1";
  api.context.mockResolvedValue({ exception_context: {
    exception: { id: "exception", exam_id: examId, page_id: "source-page", code: "BLOCKED_MISSING_IDENTITY" },
    submission_id: "sub/A?x=1", candidate_no: "", page_no: 4, capture_batch_id: "batch A&1"
  } });
  api.image.mockRejectedValue(new Error("原图暂不可读"));
  const navigate = vi.fn();

  // 上下文先成功、原图再失败；材料和缺页定位入口仍需可用，不能被图像错误遮蔽。
  render(evidence("exception", examId, navigate));
  await screen.findByText("原图暂不可读");
  expect(screen.getByText(/考号：尚未匹配.*第 4 页/)).toBeTruthy();
  expect(screen.getByText(/答卷：sub\/A\?x=1.*页面：source-page/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "打开本页处理工作区" }));
  expect(navigate).toHaveBeenCalledWith("/exams/exam%2FA%3Fmode%3D1/capture?batch=batch%20A%261&submission=sub%2FA%3Fx%3D1&page=&tab=matching");
});

it("换目标释放已展示的原图，取消旧读取且不为迟到响应创建地址", async () => {
  const create = vi.fn(() => "blob:one");
  const revoke = vi.fn();
  vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL: create, revokeObjectURL: revoke }));
  api.context.mockImplementation(async (id: string) => ({ exception_context: {
    exception: { id, exam_id: "exam", page_id: "source-page" }, page_no: 2, candidate_no: id,
  } }));
  let finish!: (value: { blob: Blob }) => void;
  const pending = new Promise<{ blob: Blob }>(resolve => { finish = resolve; });
  api.image.mockResolvedValueOnce({ blob: new Blob(["one"]) }).mockReturnValueOnce(pending).mockRejectedValueOnce(new Error("第三张不可读"));
  const view = render(evidence("one", "exam"));
  expect((await screen.findByAltText(/异常页原图/)).getAttribute("src")).toBe("blob:one");
  view.rerender(evidence("two", "exam"));
  await waitFor(() => expect(api.image).toHaveBeenCalledTimes(2));
  expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:one");
  const signal: AbortSignal = api.image.mock.calls[1][1];
  view.rerender(evidence("three", "exam"));
  await screen.findByText("第三张不可读");
  expect(signal.aborted).toBe(true);
  await act(async () => finish({ blob: new Blob(["two"]) }));
  expect(create).toHaveBeenCalledOnce();
  expect(screen.queryByAltText(/异常页原图/)).toBeNull();
});

it("原图解码失败立即释放地址，同事件的重试先核验材料再读取一次原图", async () => {
  const create = vi.fn().mockReturnValueOnce("blob:bad").mockReturnValueOnce("blob:ready");
  const revoke = vi.fn();
  vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL: create, revokeObjectURL: revoke }));
  const response = { exception_context: { exception: { id: "exception", exam_id: "exam", page_id: "page" }, candidate_no: "001", page_no: 2 } };
  let finish!: (value: typeof response) => void;
  const pending = new Promise<typeof response>(resolve => { finish = resolve; });
  api.context.mockResolvedValueOnce(response).mockReturnValueOnce(pending);
  api.image.mockResolvedValue({ blob: new Blob(["scan"]) });

  const view = render(evidence("exception", "exam"));
  fireEvent.error(await screen.findByAltText(/异常页原图/));
  expect(revoke).toHaveBeenCalledExactlyOnceWith("blob:bad");
  expect(screen.getByText("异常页原图显示失败，请重试")).toBeTruthy();

  const retry = screen.getByRole("button", { name: "重试页面材料" });
  await act(async () => { retry.click(); retry.click(); });
  expect(api.context).toHaveBeenCalledTimes(2);
  expect(api.image).toHaveBeenCalledOnce();
  await act(async () => finish(response));
  expect((await screen.findByAltText(/异常页原图/)).getAttribute("src")).toBe("blob:ready");
  expect(api.image).toHaveBeenCalledTimes(2);

  view.unmount();
  expect(revoke.mock.calls).toEqual([["blob:bad"], ["blob:ready"]]);
});
