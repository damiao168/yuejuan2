// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ProcessingException } from "../../../api/processing";
import { ApiClientError } from "../../../api/client";
import { AuthProvider } from "../../../auth/AuthContext";
import type { SessionUser } from "../../../auth/session";
import { ProcessingOperationsPanel } from "./ProcessingOperationsPanel";

const mocks = vi.hoisted(() => ({ summary: vi.fn(), list: vi.fn(), actors: vi.fn(), context: vi.fn(), image: vi.fn(), assign: vi.fn(), resolve: vi.fn(), retry: vi.fn(), success: vi.fn(), error: vi.fn(), warning: vi.fn(), focus: "" }));
vi.mock("../../../api/processing", () => ({ getProcessingSummary: mocks.summary, listProcessingExceptions: mocks.list, getProcessingExceptionContext: mocks.context, getProcessingExceptionImage: mocks.image, assignProcessingException: mocks.assign, resolveProcessingException: mocks.resolve, retryProcessingException: mocks.retry }));
vi.mock("../../../router/query", () => ({ hashQueryParam: () => mocks.focus }));
vi.mock("../../../api/workflowActors", () => ({ listProcessingActors: mocks.actors }));
vi.mock("../../../components/common/PageState", () => ({ EmptyState: () => null }));
vi.mock("../../../components/common/StatusTag", () => ({ StatusTag: ({ children }: { children: ReactNode }) => <span>{children}</span> }));
vi.mock("../../../components/common/ResponsiveTable", () => ({ ResponsiveTable: ({ columns, dataSource }: { columns: Array<{ key?: string; dataIndex?: string; render?: (value: unknown, row: ProcessingException) => ReactNode }>; dataSource: ProcessingException[] }) => <div>{dataSource.map(row => <article key={row.id}>{columns.map((column, index) => <div key={column.key ?? column.dataIndex ?? index}>{column.render?.(column.dataIndex ? row[column.dataIndex as keyof ProcessingException] : undefined, row)}</div>)}</article>)}</div> }));
vi.mock("antd", () => {
  const passthrough = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return { App: { useApp: () => ({ message: { success: mocks.success, error: mocks.error, warning: mocks.warning } }) },
    Alert: ({ message, description, action }: { message: ReactNode; description: ReactNode; action?: ReactNode }) => <div>{message}{description}{action}</div>,
    Button: ({ children, onClick, disabled }: { children: ReactNode; onClick?: () => void; disabled?: boolean }) => <button type="button" onClick={onClick} disabled={disabled}>{children}</button>,
    Descriptions: Object.assign(passthrough, { Item: passthrough }),
    Input: { TextArea: ({ value, onChange, placeholder }: Pick<React.ComponentProps<"textarea">, "value" | "onChange" | "placeholder">) => <textarea value={value} onChange={onChange} placeholder={placeholder} /> },
    Modal: ({ title, open, onOk, onCancel, okText, children }: { title: string; open: boolean; onOk?: () => void; onCancel: () => void; okText: string; children: ReactNode }) => open ? <div role="dialog" aria-label={title}>{children}{onOk ? <button onClick={onOk}>{okText}</button> : null}<button onClick={onCancel}>取消</button></div> : null,
    Select: ({ placeholder, value, onChange, options }: { placeholder: string; value?: string; onChange: (id: string) => void; options: Array<{ value: string; label: string }> }) => <select aria-label={placeholder} value={value ?? ""} onChange={event => onChange(event.target.value)}><option value="">{placeholder}</option>{options.map(item => <option key={item.value} value={item.value}>{item.label}</option>)}</select>,
    Space: passthrough, Spin: () => <p>正在读取异常页面</p> };
});
let client: QueryClient;
afterEach(() => { cleanup(); client.clear(); });
beforeEach(() => { vi.resetAllMocks(); client = new QueryClient(); mocks.focus = ""; mocks.summary.mockResolvedValue({ summary: { total_pages: 1, ready_pages: 0, pending_pages: 0, blocked_pages: 1, by_stage: [] } }); mocks.image.mockRejectedValue(new Error("测试原图不可用")); });
const administrator: SessionUser = {
  id: "admin", tenant: "tenant", username: "admin", displayName: "管理员", name: "管理员", role: "school_admin", roles: ["school_admin"],
  school: "本校", currentExam: "考试", permissions: ["capture:manage"], publicComputer: false,
  organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school-a", "school-b"], gradeIds: [], classIds: [] }
};

function panel(examId = "exam", canManage = false, user = administrator) {
  return <AuthProvider user={user} logout={vi.fn()}><QueryClientProvider client={client}><ProcessingOperationsPanel examId={examId} canManage={canManage} /></QueryClientProvider></AuthProvider>;
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}
const exception: ProcessingException = { id: "exception", exam_id: "exam", page_id: "raw-page-uuid", source_type: "quality", source_id: "quality", code: "BLOCKED_LOW_IMAGE_QUALITY", severity: "P1", blocking: true, status: "assigned", assigned_to: "raw-user-uuid", details: {}, created_at: "2026-10-09", updated_at: "2026-10-09" };

describe("异常列表使用受限业务摘要", () => {
  it("用处理优先级替代工程分级，接口仍沿用原枚举", async () => {
    mocks.list.mockResolvedValue({ exceptions: [exception, { ...exception, id: "p0", severity: "P0" }, { ...exception, id: "p2", severity: "P2" }, { ...exception, id: "p3", severity: "P3" }] });
    render(panel());
    expect(await screen.findByText("立即处理")).toBeTruthy(); expect(screen.getByText("优先处理")).toBeTruthy(); expect(screen.getByText("常规处理")).toBeTruthy(); expect(screen.getByText("稍后处理")).toBeTruthy();
    expect(document.body.textContent).not.toMatch(/P[0-3]/);
  });
  it("游标后页可继续读取并保留首屏记录", async () => {
    mocks.list.mockImplementation(({ cursor }: { cursor?: string }) => Promise.resolve(cursor ? { exceptions: [{ ...exception, id: "older", candidate_no: "OLD", page_no: 2 }], has_more: false, next_cursor: "" } : { exceptions: [{ ...exception, candidate_no: "FIRST", page_no: 1 }], has_more: true, next_cursor: "next" }));
    render(panel());
    fireEvent.click(await screen.findByRole("button", { name: "加载更多异常" }));
    expect(await screen.findByText("考号 OLD · 第 2 页")).toBeTruthy();
    expect(screen.getByText("考号 FIRST · 第 1 页")).toBeTruthy();
    expect(mocks.list).toHaveBeenLastCalledWith(expect.objectContaining({ cursor: "next" }), expect.any(AbortSignal));
    expect(screen.queryByRole("button", { name: "加载更多异常" })).toBeNull();
  });

  it("深链目标按ID读取且不受当前首屏截断，外考试目标不展示", async () => {
    mocks.focus = "target";
    mocks.list.mockResolvedValue({ exceptions: [] });
    mocks.context.mockResolvedValue({ exception_context: { exception: { ...exception, id: "target", candidate_no: "TARGET", page_no: 3 }, candidate_no: "TARGET", page_no: 3 } });
    const view = render(panel());
    expect(await screen.findByText("考号 TARGET · 第 3 页")).toBeTruthy();
    expect(await screen.findByText(/考号：TARGET/)).toBeTruthy();
    expect(mocks.context).toHaveBeenCalledExactlyOnceWith("target", expect.any(AbortSignal));
    view.rerender(panel("another-exam"));
    expect(await screen.findByText(/该异常不属于当前考试，请核对入口/)).toBeTruthy();
    expect(screen.queryByText("考号 TARGET · 第 3 页")).toBeNull();
  });
  it("只读用户直接看到同校处理人、考号与页号，不请求人员目录", async () => {
    mocks.list.mockResolvedValue({ exceptions: [{ ...exception, assigned_to_name: "张老师", assigned_to_username: "zhang", candidate_no: "00123", page_no: 2 }] });
    render(panel());
    expect(await screen.findByText("张老师（zhang）")).toBeTruthy();
    expect(screen.getByText("考号 00123 · 第 2 页")).toBeTruthy();
    expect(document.body.textContent).not.toContain("raw-user-uuid"); expect(document.body.textContent).not.toContain("raw-page-uuid");
    expect(mocks.actors).not.toHaveBeenCalled();
  });
  it("历史缺资料仍区别已指派与未指派，不用UUID冒充姓名", async () => {
    mocks.list.mockResolvedValue({ exceptions: [exception, { ...exception, id: "unassigned", assigned_to: "" }] });
    render(panel());
    expect(await screen.findByText("已指派，人员资料暂不可用")).toBeTruthy();
    expect(screen.getByText("未指派")).toBeTruthy(); expect(screen.getAllByText(/页号待核对/)).toHaveLength(2);
    expect(mocks.actors).not.toHaveBeenCalled();
  });
  it("处理人摘要去除空白并按姓名、用户名、缺资料的顺序回退", async () => {
    mocks.list.mockResolvedValue({ exceptions: [
      { ...exception, id: "full", assigned_to_name: " 张老师 ", assigned_to_username: " zhang " },
      { ...exception, id: "name", assigned_to_name: " 李老师 ", assigned_to_username: " " },
      { ...exception, id: "username", assigned_to_name: " ", assigned_to_username: " wang " },
      { ...exception, id: "unassigned", assigned_to: "", assigned_to_name: "过期姓名" }
    ] });
    render(panel());
    expect(await screen.findByText("张老师（zhang）")).toBeTruthy();
    expect(screen.getByText("李老师")).toBeTruthy();
    expect(screen.getByText("wang")).toBeTruthy();
    expect(screen.getByText("未指派")).toBeTruthy();
    expect(document.body.textContent).not.toContain("过期姓名");
    expect(mocks.actors).not.toHaveBeenCalled();
  });

  it("刷新取消在途分页并从第一页重载，汇总与列表各刷新一次", async () => {
    const pending = deferred<{ exceptions: ProcessingException[] }>();
    mocks.list.mockResolvedValueOnce({ exceptions: [{ ...exception, candidate_no: "FIRST" }], has_more: true, next_cursor: "next" })
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValueOnce({ exceptions: [{ ...exception, candidate_no: "FRESH" }] });
    render(panel());
    fireEvent.click(await screen.findByRole("button", { name: "加载更多异常" }));
    await waitFor(() => expect(mocks.list).toHaveBeenCalledTimes(2));
    const signal: AbortSignal = mocks.list.mock.calls[1][1];
    expect(mocks.summary).toHaveBeenCalledOnce();
    fireEvent.click(screen.getByRole("button", { name: "刷新" }));
    await screen.findByText(/考号 FRESH/);
    expect(signal.aborted).toBe(true);
    expect(mocks.summary).toHaveBeenCalledTimes(2);
    await act(async () => pending.resolve({ exceptions: [{ ...exception, id: "obsolete", candidate_no: "OBSOLETE" }] }));
    expect(screen.queryByText(/考号 OBSOLETE/)).toBeNull();
  });

  it("同账号学校范围收紧时中断旧人员目录，清空证据和分派窗口", async () => {
    const pending = deferred<Array<{ id: string; username: string }>>();
    mocks.list.mockResolvedValueOnce({ exceptions: [{ ...exception, assigned_to_name: "旧校处理人" }] }).mockResolvedValue({ exceptions: [] });
    mocks.actors.mockReturnValue(pending.promise);
    const view = render(panel("exam", true));
    fireEvent.click(await screen.findByRole("button", { name: "指派" }));
    await waitFor(() => expect(mocks.actors).toHaveBeenCalledOnce());
    const signal: AbortSignal = mocks.actors.mock.calls[0][1];
    expect(screen.getByRole("dialog", { name: "指派处理人" })).toBeTruthy();
    view.rerender(panel("exam", true, { ...administrator, organizationScope: { ...administrator.organizationScope, schoolIds: ["school-b"] } }));
    await waitFor(() => expect(signal.aborted).toBe(true));
    await act(async () => pending.resolve([{ id: "previous", username: "旧名单" }]));
    expect(screen.queryByText("旧校处理人")).toBeNull();
    expect(screen.queryByRole("dialog", { name: "指派处理人" })).toBeNull();
    expect(screen.queryByText("旧名单")).toBeNull();
    expect(mocks.assign).not.toHaveBeenCalled();
  });

  it("同一异常重复点击只提交一次，完成后刷新当前筛选", async () => {
    const pending = deferred<unknown>();
    mocks.retry.mockReturnValue(pending.promise);
    mocks.list.mockImplementation(({ status }: { status?: string }) => Promise.resolve({ exceptions: status === "open" ? [{ ...exception, retry_source_id: "job" }] : [] }));
    render(panel("exam", true));
    const retry = await screen.findByRole("button", { name: "重试" });
    await act(async () => { retry.click(); retry.click(); });
    expect(mocks.retry).toHaveBeenCalledExactlyOnceWith("exception");
    fireEvent.change(screen.getByRole("combobox", { name: "全部状态" }), { target: { value: "resolved" } });
    await waitFor(() => expect(mocks.list).toHaveBeenCalledTimes(2));
    await act(async () => pending.resolve({}));
    await waitFor(() => expect(mocks.list).toHaveBeenCalledTimes(3));
    expect(mocks.list.mock.calls.map(([filter]) => filter.status)).toEqual(["open", "resolved", "resolved"]);
    expect(mocks.success).toHaveBeenCalledExactlyOnceWith("已重新进入处理队列");
  });

  it("切换考试后旧解决回执不刷新新考试，也不关闭新说明窗口", async () => {
    const pending = deferred<unknown>();
    mocks.resolve.mockReturnValue(pending.promise);
    mocks.list.mockImplementation(({ examId }: { examId: string }) => Promise.resolve({ exceptions: [{ ...exception, exam_id: examId, id: examId + "-exception" }] }));
    const view = render(panel("exam", true));
    fireEvent.click(await screen.findByRole("button", { name: "解决" }));
    const old = screen.getByRole("dialog", { name: "确认解决异常" });
    fireEvent.change(within(old).getByRole("textbox"), { target: { value: " 审核旧考试 " } });
    fireEvent.click(within(old).getByRole("button", { name: "确认解决" }));
    await waitFor(() => expect(mocks.resolve).toHaveBeenCalledExactlyOnceWith("exam-exception", "审核旧考试"));
    view.rerender(panel("new-exam", true));
    fireEvent.click(await screen.findByRole("button", { name: "解决" }));
    const current = screen.getByRole("dialog", { name: "确认解决异常" });
    fireEvent.change(within(current).getByRole("textbox"), { target: { value: "新的说明" } });
    await act(async () => pending.resolve({}));
    expect(mocks.list).toHaveBeenCalledTimes(2);
    expect(mocks.success).not.toHaveBeenCalled();
    expect((within(current).getByRole("textbox") as HTMLTextAreaElement).value).toBe("新的说明");
  });

  it("分页被拒时关闭深链证据、丢弃在途原图并隐藏旧信息", async () => {
    const pending = deferred<{ blob: Blob }>();
    mocks.focus = exception.id;
    const revealed = { ...exception, candidate_no: "SECRET", page_no: 1 };
    mocks.list.mockResolvedValueOnce({ exceptions: [revealed], has_more: true, next_cursor: "next" })
      .mockRejectedValueOnce(new ApiClientError(403, "resource_scope_forbidden", "forbidden"));
    mocks.context.mockResolvedValue({ exception_context: { exception: revealed, candidate_no: "SECRET", page_no: 1 } });
    mocks.image.mockReturnValue(pending.promise);
    render(panel());
    await waitFor(() => expect(mocks.image).toHaveBeenCalledOnce());
    const signal: AbortSignal = mocks.image.mock.calls[0][1];
    fireEvent.click(await screen.findByRole("button", { name: "加载更多异常" }));
    await waitFor(() => expect(signal.aborted).toBe(true));
    await act(async () => pending.resolve({ blob: new Blob(["old"]) }));
    expect(screen.queryByRole("dialog", { name: "异常页面材料" })).toBeNull();
    expect(screen.queryByText(/SECRET/)).toBeNull();
  });
});
