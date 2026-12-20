// @vitest-environment jsdom
import type { ReactNode } from "react";
import type { AIHumanDisagreement } from "@edugrade/sdk";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render as renderView, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setBusinessCommandScope } from "../../api/businessCommand";
import { AuthProvider } from "../../auth/AuthContext";
import type { SessionUser } from "../../auth/session";
import { createAppQueryClient } from "../../query/client";
import { DisagreementTaskSelector } from "./DisagreementTaskSelector";

const api = vi.hoisted(() => ({ list: vi.fn() }));
vi.mock("../../api/scoringAssurance", () => ({ listDisagreementReviewTasks: api.list }));
vi.mock("antd", () => ({
  Button: ({ children, disabled, onClick }: { children: ReactNode; disabled?: boolean; onClick: () => void }) => <button disabled={disabled} onClick={onClick}>{children}</button>,
  Alert: ({ message, action }: { message: string; action: ReactNode }) => <div role="alert">{message}{action}</div>,
  Select: ({ options, value, disabled, onChange, "aria-label": label }: { options: { value: string; label: string }[]; value: string; disabled: boolean; onChange: (id: string) => void; "aria-label": string }) => <select aria-label={label} value={value ?? ""} disabled={disabled} onChange={event => onChange(event.target.value)}><option value="" />{options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}</select>
}));
const source = { id: "difference-a", exam_id: "exam-a", question_id: "question-a", submission_id: "submission-a", answer_segment_id: "segment-a" } as AIHumanDisagreement;
const task = { ...source, id: "task-a", tenant_id: "school-a", question_no: "3", anonymous_code: "anonymous-a", exam_name: "数学期中" };
const operator: SessionUser = {
  id: "operator-a", username: "operator-a", displayName: "", name: "操作员",
  role: "platform_admin", roles: ["platform_admin"], tenant: "platform", school: "", currentExam: "",
  permissions: [], publicComputer: false, organizationScope: { resolved: true, tenantWide: true, schoolIds: [], gradeIds: [], classIds: [] }
};
let client: QueryClient;

beforeEach(() => {
  client = createAppQueryClient();
  setBusinessCommandScope(operator.tenant, operator.id);
});
afterEach(() => {
  cleanup();
  client.clear();
  setBusinessCommandScope("", "");
  vi.resetAllMocks();
});

function render(node: ReactNode, user = operator) {
  function withProviders(child: ReactNode, currentUser: SessionUser) {
    return <QueryClientProvider client={client}><AuthProvider user={currentUser} logout={() => undefined}>{child}</AuthProvider></QueryClientProvider>;
  }
  const view = renderView(withProviders(node, user));
  return { ...view, rerender: (next: ReactNode, currentUser = user) => view.rerender(withProviders(next, currentUser)) };
}

describe("人机分歧的人工任务选择", () => {
  it("选择前给同题匿名号摘要，读取失败重试后必须重新核对选择", async () => {
    api.list.mockResolvedValueOnce({ tasks: [task], has_more: true, next_cursor: "page-2" }).mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce({ tasks: [task], has_more: false });
    const selected = vi.fn();
    render(<DisagreementTaskSelector tenantID="school-a" disagreement={source} disabled={false} onSelect={selected} />);
    const input = screen.getByRole<HTMLSelectElement>("combobox", { name: "关联人工阅卷任务" });
    await waitFor(() => expect(input.disabled).toBe(false));
    expect(screen.getByRole("option", { name: /第3题.*anonymous-a/ })).toBeTruthy();
    fireEvent.change(input, { target: { value: "task-a" } });
    expect(selected).toHaveBeenLastCalledWith(task);
    expect(screen.getByRole("status").textContent).toContain("匿名号 anonymous-a");
    fireEvent.click(screen.getByRole("button", { name: "继续查找本题任务" }));
    await screen.findByRole("alert");
    expect(selected).toHaveBeenLastCalledWith(undefined);
    expect(input.disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "重试任务目录" }));
    await waitFor(() => expect(input.disabled).toBe(false));
    expect(input.value).toBe("");
    expect(api.list.mock.calls.map(([, , cursor]) => cursor)).toEqual(["", "page-2", ""]);
  });
  it.each(["page-2", " "])("分页游标不可用 %j 时停止翻页并清除旧选择", async cursor => {
    api.list.mockResolvedValueOnce({ tasks: [task], has_more: true, next_cursor: "page-2" })
      .mockResolvedValueOnce({ tasks: [task], has_more: true, next_cursor: cursor });
    const selected = vi.fn();
    render(<DisagreementTaskSelector tenantID="school-a" disagreement={source} disabled={false} onSelect={selected} />);
    await screen.findByRole("option", { name: /anonymous-a/ });
    fireEvent.change(screen.getByRole("combobox"), { target: { value: task.id } });
    expect(selected).toHaveBeenLastCalledWith(task);
    fireEvent.click(screen.getByRole("button", { name: "继续查找本题任务" }));
    expect((await screen.findByRole("alert")).textContent).toContain("分页未能继续");
    expect(screen.queryByRole("option", { name: /anonymous-a/ })).toBeNull();
    expect(selected).toHaveBeenLastCalledWith(undefined);
    expect(api.list).toHaveBeenCalledTimes(2);
  });
  it("切换学校和分歧后迟到任务不能进入新选择器", async () => {
    let resolve!: (value: unknown) => void;
    api.list.mockImplementationOnce(() => new Promise(done => { resolve = done; })).mockResolvedValueOnce({ tasks: [], has_more: false });
    const selected = vi.fn();
    const view = render(<DisagreementTaskSelector tenantID="school-a" disagreement={source} disabled={false} onSelect={selected} />);
    await waitFor(() => expect(api.list).toHaveBeenCalledOnce());
    const signal = api.list.mock.calls[0][3];
    view.rerender(<DisagreementTaskSelector tenantID="school-b" disagreement={{ ...source, id: "difference-b" }} disabled={false} onSelect={selected} />);
    expect(signal.aborted).toBe(true);
    await act(async () => resolve({ tasks: [task], has_more: false }));
    expect(screen.queryByRole("option", { name: /anonymous-a/ })).toBeNull();
    expect(api.list).toHaveBeenCalledTimes(2);
    expect(selected.mock.calls.some(call => call[0]?.id === "task-a")).toBe(false);
  });

  it("分歧编号相同但题目变化时取消旧读，并保留新题目录", async () => {
    const nextSource = { ...source, question_id: "question-b" };
    const nextTask = { ...task, id: "task-b", question_id: "question-b", anonymous_code: "anonymous-b" };
    let resolveOld!: (value: unknown) => void;
    api.list.mockImplementationOnce(() => new Promise(done => { resolveOld = done; }))
      .mockResolvedValueOnce({ tasks: [nextTask], has_more: false });
    const selected = vi.fn();
    const view = render(<DisagreementTaskSelector tenantID="school-a" disagreement={source} disabled={false} onSelect={selected} />);
    await waitFor(() => expect(api.list).toHaveBeenCalledOnce());
    const oldSignal = api.list.mock.calls[0][3];

    view.rerender(<DisagreementTaskSelector tenantID="school-a" disagreement={nextSource} disabled={false} onSelect={selected} />);
    await screen.findByRole("option", { name: /anonymous-b/ });
    expect(oldSignal.aborted).toBe(true);
    await act(async () => resolveOld({ tasks: [task], has_more: false }));
    expect(screen.queryByRole("option", { name: /anonymous-a/ })).toBeNull();
    expect(screen.getByRole("option", { name: /anonymous-b/ })).toBeTruthy();
  });

  it("切换人员时废弃旧续页，锁定后停止读取，再登录时重查", async () => {
    let resolveOld!: (value: unknown) => void;
    const newUser = { ...operator, id: "operator-b" };
    const nextTask = { ...task, id: "task-b", anonymous_code: "anonymous-b" };
    api.list.mockResolvedValueOnce({ tasks: [task], has_more: true, next_cursor: "page-2" })
      .mockImplementationOnce(() => new Promise(done => { resolveOld = done; }))
      .mockResolvedValueOnce({ tasks: [nextTask], has_more: false });
    const selected = vi.fn();
    const node = <DisagreementTaskSelector tenantID="school-a" disagreement={source} disabled={false} onSelect={selected} />;
    const view = render(node);
    await screen.findByRole("option", { name: /anonymous-a/ });
    fireEvent.change(screen.getByRole("combobox"), { target: { value: "task-a" } });
    expect(selected).toHaveBeenLastCalledWith(task);
    fireEvent.click(screen.getByRole("button", { name: "继续查找本题任务" }));
    await waitFor(() => expect(api.list).toHaveBeenCalledTimes(2));
    const oldSignal = api.list.mock.calls[1][3];

    view.rerender(node, newUser);
    expect(oldSignal.aborted).toBe(true);
    expect(selected).toHaveBeenLastCalledWith(undefined);
    expect(screen.queryByRole("option", { name: /anonymous-a/ })).toBeNull();
    expect(api.list).toHaveBeenCalledTimes(2);
    await act(async () => setBusinessCommandScope("", ""));
    expect(api.list).toHaveBeenCalledTimes(2);
    await act(async () => setBusinessCommandScope(newUser.tenant, newUser.id));
    await screen.findByRole("option", { name: /anonymous-b/ });
    await act(async () => resolveOld({ tasks: [task], has_more: false }));
    expect(screen.queryByRole("option", { name: /anonymous-a/ })).toBeNull();
    expect(screen.getByRole("option", { name: /anonymous-b/ })).toBeTruthy();
    expect(api.list.mock.calls.map(([, , cursor]) => cursor)).toEqual(["", "page-2", ""]);
  });
});
