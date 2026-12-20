// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { EduGradeApi } from "@edugrade/sdk";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { apiClient } from "../../api/client";
import { setBusinessCommandScope } from "../../api/businessCommand";
import { PendingBusinessCommands } from "./PendingBusinessCommands";

vi.mock("antd", async () => {
  const { createElement } = await import("react");
  return {
    Alert: ({ message, description }: { message: ReactNode; description: ReactNode }) => createElement("aside", null, message, description),
    Space: ({ children }: { children: ReactNode }) => createElement("div", null, children),
    Button: ({ children, disabled, onClick }: { children: ReactNode; disabled?: boolean; onClick: () => void }) => createElement("button", { disabled, onClick }, children),
  };
});

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((onResolve) => { resolve = onResolve; });
  return { promise, resolve };
}
const key = (actor: string) => `business-command:tenant:${actor}:score.publish:exam`;

describe("pending command UI session ownership", () => {
  let host: HTMLDivElement;
  let root: Root;
  beforeEach(() => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    window.localStorage.clear();
    setBusinessCommandScope("tenant", "A");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });
  afterEach(async () => { await act(async () => root.unmount()); host.remove(); vi.restoreAllMocks(); setBusinessCommandScope("", ""); });

  it("does not resend A's takeover receipt or alter B's recovery state after switching accounts", async () => {
    window.localStorage.setItem(key("A"), JSON.stringify({ id: "A-command" }));
    const response = deferred<unknown>();
    const newResponse = deferred<unknown>();
    const request = vi.spyOn(apiClient, "request").mockImplementationOnce(() => response.promise as Promise<never>).mockImplementationOnce(() => newResponse.promise as Promise<never>);
    await act(async () => root.render(<PendingBusinessCommands key="A" tenant="tenant" actor="A" />));
    await act(async () => host.querySelector("button")!.click());
    window.localStorage.setItem(key("B"), JSON.stringify({ id: "B-command" }));
    await act(async () => { setBusinessCommandScope("tenant", "B"); root.render(<PendingBusinessCommands key="B" tenant="tenant" actor="B" />); });
    await act(async () => response.resolve({ command_id: "A-command", status: "takeover_ready", payload: { reason: "frozen-A" } }));
    expect(request).toHaveBeenCalledTimes(2);
    expect(window.localStorage.getItem(key("A"))).toBe(JSON.stringify({ id: "A-command" }));
    expect(window.localStorage.getItem(key("B"))).toBe(JSON.stringify({ id: "B-command" }));
    expect(host.querySelector("button")?.disabled).toBe(true);
    await act(async () => newResponse.resolve({ command_id: "B-command", status: "processing" }));
    expect(host.textContent).toContain("正在处理");
    expect(host.textContent).not.toContain("失败");
  });

  it("keeps the new generation busy when an earlier recovery completes after lock and unlock", async () => {
    window.localStorage.setItem(key("A"), JSON.stringify({ id: "original" }));
    const oldResponse = deferred<unknown>();
    const currentResponse = deferred<unknown>();
    const request = vi.spyOn(apiClient, "request")
      .mockImplementationOnce(() => oldResponse.promise as Promise<never>)
      .mockImplementationOnce(() => currentResponse.promise as Promise<never>);
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
    await act(async () => host.querySelector("button")!.click());
    await act(async () => { setBusinessCommandScope("", ""); setBusinessCommandScope("tenant", "A"); });
    await act(async () => host.querySelector("button")!.click());
    expect(request).toHaveBeenCalledTimes(2);
    await act(async () => oldResponse.resolve({ command_id: "original", status: "succeeded", result: {} }));
    expect(host.querySelector("button")?.disabled).toBe(true);
    expect(window.localStorage.getItem(key("A"))).toBe(JSON.stringify({ id: "original" }));
    await act(async () => currentResponse.resolve({ command_id: "original", status: "succeeded", result: {} }));
    expect(window.localStorage.getItem(key("A"))).toBeNull();
    expect(host.textContent).toContain("操作结果已确认");
    expect(host.textContent).toContain("已完成");
    expect(host.querySelector("button")?.textContent).toBe("关闭已确认结果");
  });

  it.each([
    { operation: "review.submit", resource: "review-tasks", endpoint: "submit", body: {
      score: 0, auto_submit: false, rubric_selections: null, comments: "原评语", private_note: "原批注",
      student_feedback: "原反馈", expected_revision: 3, ai_adoption: { ai_grade_id: "ai-1", accepted: false },
    } },
    { operation: "review.arbitrate", resource: "arbitration-tasks", endpoint: "submit", body: {
      final_score: 8, student_feedback: "原反馈", expected_revision: 4,
    } },
    { operation: "score.confirm", resource: "exams", endpoint: "confirm-grades", body: {} },
    { operation: "score.publish", resource: "exams", endpoint: "publish", body: { expected_revision: 3 } },
  ])("$operation only sends the frozen content after an explicit continue", async ({ operation, resource, endpoint, body }) => {
    const target = "对象 /:甲";
    const targetPath = `/api/v1/${resource}/${encodeURIComponent(target)}`;
    const pendingKey = `business-command:tenant:A:${operation}:${target}`;
    const payload = { reason: "原提交说明", ...body };
    window.localStorage.setItem(pendingKey, JSON.stringify({ id: "original" }));
    const request = vi.spyOn(apiClient, "request").mockImplementation(async (path, init) => {
      if (path === `/api/v1/${operation.split(".")[0]}-commands/original`) return { command_id: "original", operation, target_id: target, status: "takeover_ready", payload } as never;
      if (path === targetPath) return { exam: { name: "对象名称" } } as never;
      if (init?.method === "POST") return {} as never;
      throw new Error(`unexpected ${path}`);
    });
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
    expect(host.textContent).toContain("对象名称"); expect(host.textContent).toContain("原提交说明");
    expect(request.mock.calls.filter(([, init]) => init?.method === "POST")).toHaveLength(0);
    const continueButton = [...host.querySelectorAll<HTMLButtonElement>("button")].find(button => button.textContent === "按原内容继续提交")!;
    await act(async () => { continueButton.click(); continueButton.click(); });
    const writes = request.mock.calls.filter(([, init]) => init?.method === "POST");
    expect(writes).toEqual([[`${targetPath}/${endpoint}`, { method: "POST", headers: { "Idempotency-Key": "original" }, body: JSON.stringify(payload) }]]);
    expect(host.textContent).toContain("已完成"); expect(localStorage.getItem(pendingKey)).toBeNull();
  });
  it("自动逐条读取队列且处理中只有限刷新，不续发命令", async () => {
    vi.useFakeTimers();
    try {
      localStorage.setItem(key("A"), JSON.stringify({ id: "original" }));
      const request = vi.spyOn(apiClient, "request").mockImplementation(async path => path === "/api/v1/score-commands/original"
        ? { command_id: "original", status: "processing" } as never : { exam: { name: "合成考试" } } as never);
      await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
      expect(request.mock.calls.filter(([path]) => path.includes("commands/"))).toHaveLength(1);
      for (let round = 0; round < 4; round++) await act(async () => { await vi.advanceTimersByTimeAsync(15000); });
      expect(request.mock.calls.filter(([path]) => path.includes("commands/"))).toHaveLength(3);
      expect(request.mock.calls.every(([, init]) => init?.method !== "POST")).toBe(true);
      expect(localStorage.getItem(key("A"))).not.toBeNull(); expect(host.textContent).toContain("正在处理");
    } finally { vi.useRealTimers(); }
  });
  it.each([
    { operation: "score.confirm", method: "getExam", resource: "exams" },
    { operation: "score.publish", method: "getExam", resource: "exams" },
    { operation: "report.export", method: "getExam", resource: "exams" },
    { operation: "review.submit", method: "getReviewTask", resource: "review-tasks" },
    { operation: "review.arbitrate", method: "getArbitrationTask", resource: "arbitration-tasks" },
  ] as const)("$operation 先核对回执，详情只用原始对象号调用 $method", async ({ operation, method, resource }) => {
    const target = "对象 /:甲%2F";
    const pendingKey = `business-command:tenant:A:${operation}:${target}`;
    localStorage.setItem(pendingKey, JSON.stringify({ id: "original" }));
    const receipt = deferred<unknown>();
    const detail = vi.spyOn(EduGradeApi.prototype, method);
    const request = vi.spyOn(apiClient, "request")
      .mockImplementationOnce(() => receipt.promise as Promise<never>)
      .mockRejectedValueOnce(new Error("没有读取名称的权限"));
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
    expect(request).toHaveBeenCalledExactlyOnceWith(`/api/v1/${operation.split(".")[0]}-commands/original`, expect.objectContaining({ method: "GET" }));
    expect(detail).not.toHaveBeenCalled();

    await act(async () => receipt.resolve({ command_id: "original", operation, target_id: target, status: "succeeded" }));
    expect(detail).toHaveBeenCalledExactlyOnceWith({ path: { id: target } });
    expect(request).toHaveBeenCalledTimes(2);
    expect(request).toHaveBeenLastCalledWith(`/api/v1/${resource}/${encodeURIComponent(target)}`, expect.objectContaining({ method: "GET" }));
    expect(host.textContent).toContain(`已完成 · 对象 ${target}`);
    expect(localStorage.getItem(pendingKey)).toBeNull();
  });

  it("本地记录缺少对象号时，SDK 的路径校验不能阻断成功回执的清理", async () => {
    const pendingKey = "business-command:tenant:A:score.publish:";
    localStorage.setItem(pendingKey, JSON.stringify({ id: "original" }));
    const request = vi.spyOn(apiClient, "request").mockResolvedValue({ command_id: "original", status: "succeeded" });
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
    expect(request).toHaveBeenCalledExactlyOnceWith("/api/v1/score-commands/original", expect.objectContaining({ method: "GET" }));
    expect(host.textContent).toContain("成绩发布已完成");
    expect(localStorage.getItem(pendingKey)).toBeNull();
  });

  it("锁屏再解锁后，旧详情不得覆盖同一账号同一命令的新名称", async () => {
    localStorage.setItem(key("A"), JSON.stringify({ id: "original" }));
    const oldName = deferred<unknown>();
    const receipt = { command_id: "original", status: "takeover_ready", payload: {} };
    const request = vi.spyOn(apiClient, "request")
      .mockResolvedValueOnce(receipt)
      .mockImplementationOnce(() => oldName.promise as Promise<never>)
      .mockResolvedValueOnce(receipt)
      .mockResolvedValueOnce({ exam: { name: "当前名称" } });
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
    expect(request).toHaveBeenCalledTimes(2);
    await act(async () => { setBusinessCommandScope("", ""); setBusinessCommandScope("tenant", "A"); });
    expect(host.textContent).toContain("当前名称");
    await act(async () => oldName.resolve({ exam: { name: "旧名称" } }));
    expect(host.textContent).toContain("当前名称");
    expect(host.textContent).not.toContain("旧名称");
    expect(request).toHaveBeenCalledTimes(4);
  });

  it("辅助名称接口悬挂也先确认成功并继续核对下一条回执", async () => {
    localStorage.setItem(key("A"), JSON.stringify({ id: "first" }));
    const secondKey = "business-command:tenant:A:score.confirm:second-exam";
    localStorage.setItem(secondKey, JSON.stringify({ id: "second" }));
    const name = deferred<unknown>();
    const request = vi.spyOn(apiClient, "request").mockImplementation(async path => {
      if (path.endsWith("commands/first")) return { command_id: "first", status: "succeeded" } as never;
      if (path.endsWith("commands/second")) return { command_id: "second", status: "processing" } as never;
      return name.promise as Promise<never>;
    });
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
    expect(localStorage.getItem(key("A"))).toBeNull();
    expect(request).toHaveBeenCalledWith("/api/v1/score-commands/second", expect.objectContaining({ method: "GET" }));
    expect(host.textContent).toContain("已完成"); expect(host.querySelector("button")?.disabled).toBe(false);
    await act(async () => name.resolve({ exam: { name: "合成考试" } }));
    expect(host.textContent).toContain("合成考试");
  });

  it.each([
    { operation: "review.submit", object: { task: { exam_name: "高一数学期中考试", question_no: "12", anonymous_code: "匿名023" } }, expected: "高一数学期中考试 · 第 12 题 · 答卷 匿名023", destination: "/grading?task=task-id" },
    { operation: "review.arbitrate", object: { arbitration_task: { question_no: "18", anonymous_code: "匿名045" } }, expected: "第 18 题 · 答卷 匿名045", destination: "/arbitration?task=task-id" }
  ])("$operation uses the actual object response and retains navigation after removing the pending key", async ({ operation, object, expected, destination }) => {
    const pendingKey = `business-command:tenant:A:${operation}:task-id`;
    localStorage.setItem(pendingKey, JSON.stringify({ id: "completed-command" }));
    const request = vi.spyOn(apiClient, "request").mockImplementation(async path => {
      if (path.endsWith("commands/completed-command")) return { command_id: "completed-command", status: "succeeded", result: { human_grade: { score: 0 } } } as never;
      return object as never;
    });
    const navigate = vi.fn();
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" onNavigate={navigate} />));
    expect(localStorage.getItem(pendingKey)).toBeNull();
    expect(host.textContent).toContain(expected);
    expect(host.textContent).not.toContain("对象 task-id");
    const returnButton = [...host.querySelectorAll<HTMLButtonElement>("button")].find(item => item.textContent === "返回已完成操作的业务页面")!;
    await act(async () => returnButton.click());
    expect(navigate).toHaveBeenCalledWith(destination);
    expect(request.mock.calls.every(([, init]) => init?.method !== "POST")).toBe(true);
  });

  it("存储属性读取被浏览器禁用时仍能挂载及刷新事件，不误报已完成命令", async () => {
    vi.spyOn(window, "localStorage", "get").mockImplementation(() => { throw new DOMException("storage blocked", "SecurityError"); });
    await act(async () => root.render(<PendingBusinessCommands tenant="tenant" actor="A" />));
    await act(async () => { window.dispatchEvent(new Event("storage")); window.dispatchEvent(new Event("business-command-changed")); });
    expect(host.textContent).toBe("");
  });
});
