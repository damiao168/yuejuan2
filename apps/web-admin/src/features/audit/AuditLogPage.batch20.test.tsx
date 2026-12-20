// @vitest-environment jsdom
import { act, type HTMLAttributes, type MouseEventHandler, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent } from "@testing-library/react";
import type { AuditLog } from "../../api/audit";
import { ApiClientError } from "../../api/client";
import { AuthProvider } from "../../auth/AuthContext";
import { sessionFromAuthUser } from "../../auth/session";
import { AuditLogPage } from "./AuditLogPage";

const mocks = vi.hoisted(() => ({
  listLogs: vi.fn(), exportLogs: vi.fn(), listExams: vi.fn(), listUsers: vi.fn(),
  confirm: vi.fn(), success: vi.fn(), error: vi.fn()
}));
vi.mock("../../api/audit", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../api/audit")>(),
  listAuditLogs: mocks.listLogs,
  exportAuditLogs: mocks.exportLogs
}));
vi.mock("../../api/exams", () => ({ listExams: mocks.listExams }));
vi.mock("../../api/users", () => ({ listManagedUsers: mocks.listUsers }));
vi.mock("../../components/common/ResponsiveTable", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  return {
    ResponsiveTable: ({ dataSource, onRow }: { dataSource: AuditLog[]; onRow: (record: AuditLog) => HTMLAttributes<HTMLDivElement> }) =>
      React.createElement("div", { "data-table": "audit" }, dataSource.map((record) =>
        React.createElement("div", { ...onRow(record), "data-row": record.id, key: record.id }, record.id)
      ))
  };
});
vi.mock("../../components/common/PageState", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  return {
    LoadingState: ({ label }: { label: string }) => React.createElement("div", { "data-state": "loading" }, label),
    ErrorState: ({ message }: { message: string }) => React.createElement("div", { "data-state": "error" }, message),
    EmptyState: ({ title, description }: { title: string; description: string }) => React.createElement("div", { "data-state": "empty" }, title, description)
  };
});
vi.mock("antd", async () => {
  const React = await vi.importActual<typeof import("react")>("react");
  const wrapper = ({ children }: { children: ReactNode }) => React.createElement("div", null, children);
  const app = { message: { success: mocks.success, error: mocks.error }, modal: { confirm: mocks.confirm } };
  return {
    App: { useApp: () => app },
    Alert: ({ type, title, description }: { type: string; title: ReactNode; description: ReactNode }) => React.createElement("div", { "data-alert": type }, title, description),
    Button: ({ children, onClick, disabled }: { children: ReactNode; onClick?: MouseEventHandler<HTMLButtonElement>; disabled?: boolean }) => React.createElement("button", { onClick, disabled }, children),
    DatePicker: { RangePicker: () => React.createElement("div") },
    Descriptions: Object.assign(wrapper, { Item: ({ label, children }: { label: string; children: ReactNode }) => React.createElement("div", { "data-description": label }, children) }),
    // 保留关闭时的 children，只核对页面传入的详情分支，不覆盖 Ant Design 的挂载策略。
    Drawer: ({ children, open, onClose, title, size }: { children: ReactNode; open: boolean; onClose: () => void; title: string; size: number }) =>
      React.createElement("section", { "data-drawer-open": String(open), "data-drawer-width": size }, title, React.createElement("button", { onClick: onClose }, "关闭详情"), children),
    Input: ({ value, placeholder, className, onChange, onPressEnter, "aria-label": label }: { value: string; placeholder: string; className?: string; onChange?: React.ChangeEventHandler<HTMLInputElement>; onPressEnter?: () => void; "aria-label"?: string }) => React.createElement("input", { value, placeholder, className, onChange, "aria-label": label, onKeyDown: (event: React.KeyboardEvent) => { if (event.key === "Enter") onPressEnter?.(); } }),
    Select: ({ placeholder }: { placeholder: string }) => React.createElement("div", { "data-select": placeholder }),
    Space: wrapper,
    Tooltip: wrapper,
    Tag: ({ children }: { children: ReactNode }) => React.createElement("span", null, children)
  };
});

function log(overrides: Partial<AuditLog> = {}): AuditLog {
  return { id: "audit-1", tenant_id: "tenant-1", action: "auth.login_succeeded", target_type: "", created_at: "invalid-time", ...overrides };
}

const administrator = sessionFromAuthUser({ id: "admin", tenant_id: "tenant-1", tenant_code: "school", username: "admin", display_name: "管理员", status: "active", roles: ["school_admin"], permissions: ["audit:read", "audit:export"], data_scope: {}, organization_scope: { tenant_wide: false, school_ids: ["school-a", "school-b"], grade_ids: [], class_ids: [] } });

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}

describe("操作记录页展示拆分回归", () => {
  let root: Root;
  let host: HTMLDivElement;
  let frame: FrameRequestCallback | null;
  let client: QueryClient;

  beforeEach(() => {
    vi.resetAllMocks();
    client = new QueryClient();
    notifyManager.setScheduler(queueMicrotask);
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    frame = null;
    vi.stubGlobal("requestAnimationFrame", vi.fn((callback: FrameRequestCallback) => { frame = callback; return 1; }));
    vi.stubGlobal("URL", { createObjectURL: vi.fn(() => "blob:audit"), revokeObjectURL: vi.fn() });
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    mocks.listLogs.mockResolvedValue({ audit_logs: [log()], next_cursor: "", has_more: false });
    mocks.listExams.mockResolvedValue({ exams: [] });
    mocks.listUsers.mockResolvedValue({ users: [] });
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    client.clear();
    notifyManager.setScheduler(callback => { setTimeout(callback, 0); });
    host.remove();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  async function render(user = administrator, canRead = true) {
    await act(async () => root.render(<AuthProvider user={user} logout={vi.fn()}><QueryClientProvider client={client}><AuditLogPage canRead={canRead} canExport tenantName="测试机构" /></QueryClientProvider></AuthProvider>));
  }

  async function click(label: string) {
    const button = [...host.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent === label);
    expect(button).toBeDefined();
    await act(async () => button!.click());
  }

  function drawer() {
    return host.querySelector<HTMLElement>("[data-drawer-open]")!;
  }

  function field(label: string) {
    return drawer().querySelector<HTMLElement>(`[data-description="${label}"]`)!;
  }

  it("关键词仅在应用后发给服务端，导出沿用相同条件且不在客户端过滤已加载记录", async () => {
    await render();
    const input = host.querySelector<HTMLInputElement>('[aria-label="搜索操作记录"]')!;
    await act(async () => fireEvent.change(input, { target: { value: " 老师 " } }));
    expect(host.querySelector('[data-row="audit-1"]')).not.toBeNull();
    expect(mocks.listLogs).toHaveBeenCalledTimes(1);
    mocks.exportLogs.mockResolvedValue({ blob: new Blob(["csv"]), filename: "audit.csv", watermark: "" });
    await click("导出 CSV");
    await act(async () => (mocks.confirm.mock.calls[0][0] as { onOk: () => Promise<void> }).onOk());
    expect(mocks.exportLogs).toHaveBeenLastCalledWith({ limit: 200 }, { idempotencyKey: expect.any(String) }, expect.any(AbortSignal));
    mocks.listLogs.mockResolvedValue({ audit_logs: [log({ id: "older-match" })], next_cursor: "", has_more: false });
    await click("应用筛选");
    expect(mocks.listLogs).toHaveBeenLastCalledWith(expect.objectContaining({ q: "老师" }), expect.any(AbortSignal));
    expect(host.querySelector('[data-row="older-match"]')).not.toBeNull();
    await act(async () => fireEvent.change(input, { target: { value: "未应用" } }));
    expect(host.querySelector('[data-row="older-match"]')).not.toBeNull();
    await click("导出 CSV");
    await act(async () => (mocks.confirm.mock.calls[1][0] as { onOk: () => Promise<void> }).onOk());
    expect(mocks.exportLogs).toHaveBeenLastCalledWith(expect.objectContaining({ q: "老师" }), { idempotencyKey: expect.any(String) }, expect.any(AbortSignal));
  });

  it("手动刷新取消旧分页，成功后只读取首页", async () => {
    const old = deferred<{ audit_logs: AuditLog[]; next_cursor: string; has_more: boolean }>();
    mocks.listLogs.mockResolvedValueOnce({ audit_logs: [log()], next_cursor: "next", has_more: true })
      .mockReturnValueOnce(old.promise)
      .mockResolvedValueOnce({ audit_logs: [log({ id: "fresh" })], next_cursor: "", has_more: false });
    await render();
    await click("加载更多操作记录");
    expect(mocks.listLogs).toHaveBeenLastCalledWith({ limit: 50, cursor: "next" }, expect.any(AbortSignal));
    const signal: AbortSignal = mocks.listLogs.mock.calls[1][1];
    await click("刷新");
    expect(signal.aborted).toBe(true);
    await act(async () => old.resolve({ audit_logs: [log({ id: "obsolete" })], next_cursor: "", has_more: false }));
    expect(mocks.listLogs.mock.calls.map(([query]) => query.cursor)).toEqual([undefined, "next", undefined]);
    expect(host.querySelector('[data-row="fresh"]')).not.toBeNull();
    expect(host.querySelector('[data-row="obsolete"]')).toBeNull();
  });

  it("分页合并重复行，普通刷新失败保留同筛选的已加载记录及上次时间", async () => {
    mocks.listLogs.mockResolvedValueOnce({ audit_logs: [log()], next_cursor: "next", has_more: true })
      .mockResolvedValueOnce({ audit_logs: [log(), log({ id: "older" })], next_cursor: "", has_more: false })
      .mockRejectedValueOnce(new Error("暂时无法刷新"));
    await render();
    await click("加载更多操作记录");
    expect(host.querySelectorAll('[data-row="audit-1"]')).toHaveLength(1);
    expect(host.querySelector('[data-row="older"]')).not.toBeNull();
    const panelText = host.querySelector(".audit-table-panel .panel-head")?.textContent;
    expect(panelText).toContain("最近成功读取：");
    await click("刷新");
    expect(host.querySelector('[data-row="older"]')).not.toBeNull();
    expect(host.querySelector(".audit-table-panel .panel-head")?.textContent).toBe(panelText);
    expect(host.textContent).toContain("暂时无法刷新");
    const exportButton = [...host.querySelectorAll<HTMLButtonElement>("button")].find(button => button.textContent === "导出 CSV");
    expect(exportButton?.disabled).toBe(true);
  });

  it("同账号学校范围缩小时，中止旧读并清除旧详情", async () => {
    const old = deferred<{ audit_logs: AuditLog[]; next_cursor: string; has_more: boolean }>();
    mocks.listLogs.mockResolvedValueOnce({ audit_logs: [log({ ip_address: "old-private-ip" })], next_cursor: "next", has_more: true })
      .mockReturnValueOnce(old.promise)
      .mockResolvedValue({ audit_logs: [log({ id: "restricted" })], next_cursor: "", has_more: false });
    await render();
    await act(async () => host.querySelector<HTMLElement>('[data-row="audit-1"]')!.click());
    expect(drawer().textContent).toContain("old-private-ip");
    await click("加载更多操作记录");
    const signal: AbortSignal = mocks.listLogs.mock.calls[1][1];
    await render({ ...administrator, organizationScope: { ...administrator.organizationScope, schoolIds: ["school-b"] } });
    expect(signal.aborted).toBe(true);
    await act(async () => old.resolve({ audit_logs: [log({ id: "obsolete" })], next_cursor: "", has_more: false }));
    expect(drawer().dataset.drawerOpen).toBe("false");
    expect(drawer().textContent).not.toContain("old-private-ip");
    expect(host.querySelector('[data-row="restricted"]')).not.toBeNull();
    expect(host.querySelector('[data-row="obsolete"]')).toBeNull();
  });

  it("续页返回 403 收起旧记录和详情，重试失败时也不恢复旧数据", async () => {
    const consoleWarn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    try {
      mocks.listLogs.mockResolvedValueOnce({ audit_logs: [log({ ip_address: "old-private-ip" })], next_cursor: "next", has_more: true })
        .mockRejectedValueOnce(new ApiClientError(403, "access_scope_forbidden", "denied"))
        .mockRejectedValueOnce(new Error("暂时无法重新读取"));
      await render();
      await act(async () => host.querySelector<HTMLElement>('[data-row="audit-1"]')!.click());
      await click("加载更多操作记录");
      expect(host.textContent).toContain("没有查看权限");
      expect(drawer().dataset.drawerOpen).toBe("false");
      expect(drawer().textContent).not.toContain("old-private-ip");
      await click("刷新");
      expect(host.textContent).toContain("暂时无法重新读取");
      expect(host.querySelector('[data-row="audit-1"]')).toBeNull();
    } finally { consoleWarn.mockRestore(); }
  });

  it("应用新筛选后，旧弹窗不能再确认导出", async () => {
    await render();
    await click("导出 CSV");
    const confirmation = mocks.confirm.mock.calls[0][0] as { onOk: () => Promise<void> };
    const input = host.querySelector<HTMLInputElement>('[aria-label="搜索操作记录"]')!;
    await act(async () => fireEvent.change(input, { target: { value: "新筛选" } }));
    await click("应用筛选");
    await act(async () => confirmation.onOk());
    expect(mocks.exportLogs).not.toHaveBeenCalled();
  });

  it("缺少查看权限不请求记录、人员或考试目录", async () => {
    await render(administrator, false);
    expect(host.textContent).toContain("没有查看权限");
    expect(mocks.listLogs).not.toHaveBeenCalled();
    expect(mocks.listUsers).not.toHaveBeenCalled();
    expect(mocks.listExams).not.toHaveBeenCalled();
  });

  it("导出请求失败后保留原幂等键，仅在成功后开始新任务", async () => {
    await render();
    const result = { blob: new Blob(["csv"]), filename: "audit.csv" };
    mocks.exportLogs.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValue(result);
    for (let index = 0; index < 3; index++) {
      await click("导出 CSV");
      await act(async () => (mocks.confirm.mock.calls[index][0] as { onOk: () => Promise<void> }).onOk());
    }
    const keys = mocks.exportLogs.mock.calls.map(([, attempt]) => attempt.idempotencyKey);
    expect(keys[1]).toBe(keys[0]);
    expect(keys[2]).not.toBe(keys[1]);
  });

  it("会话切换后取消查询并丢弃迟到的导出文件", async () => {
    await render();
    let finish: (result: { blob: Blob; watermark: string }) => void = () => undefined;
    mocks.exportLogs.mockReturnValue(new Promise(resolve => { finish = resolve; }));
    await click("导出 CSV");
    const confirm = mocks.confirm.mock.calls[0][0] as { onOk: () => Promise<void> };
    await act(async () => { void confirm.onOk(); });
    const signal = mocks.exportLogs.mock.calls[0][2] as AbortSignal;
    await act(async () => window.dispatchEvent(new Event("business-command-scope-changed")));
    await act(async () => finish({ blob: new Blob(["old CSV"]), watermark: "old-watermark" }));
    expect(signal.aborted).toBe(true);
    expect(URL.createObjectURL).not.toHaveBeenCalled();
    expect(mocks.success).not.toHaveBeenCalled();
    expect(host.querySelector(".audit-export-panel")?.textContent).not.toContain("old-watermark");
  });

  it("取消本地等待后仍可使用原编号继续下载", async () => {
    await render();
    mocks.exportLogs.mockImplementationOnce((_filter, attempt, signal: AbortSignal) => {
      attempt.exportId = "accepted-export";
      return new Promise((_resolve, reject) => {
        signal.addEventListener("abort", () => reject(signal.reason), { once: true });
      });
    }).mockResolvedValue({ blob: new Blob(["csv"]) });
    await click("导出 CSV");
    const confirm = mocks.confirm.mock.calls[0][0] as { onOk: () => Promise<void>; onCancel: () => void };
    await act(async () => { void confirm.onOk(); });
    await act(async () => confirm.onCancel());
    expect(mocks.error).not.toHaveBeenCalled();
    expect(URL.createObjectURL).not.toHaveBeenCalled();
    await click("导出 CSV");
    await act(async () => (mocks.confirm.mock.calls[1][0] as { onOk: () => Promise<void> }).onOk());
    expect(mocks.exportLogs.mock.calls[1][1]).toBe(mocks.exportLogs.mock.calls[0][1]);
    expect(mocks.exportLogs.mock.calls[1][1].exportId).toBe("accepted-export");
  });

  it.each([
    ["", "每次导出都会自动记录在操作日志中"],
    ["ABCDEFGHIJKL", "最近一次导出已记录（水印编号 ABCDEFGHIJKL）"],
    ["ABCDEFGHIJKLM", "最近一次导出已记录（水印编号 ABCDEFGHIJKL…）"]
  ])("保持水印 %s 的展示边界", async (watermark, expected) => {
    await render();
    expect(host.querySelector(".audit-export-panel span")?.textContent).toBe("每次导出都会自动记录在操作日志中");
    mocks.exportLogs.mockResolvedValue({ blob: new Blob(["csv"]), filename: "audit.csv", watermark });
    await click("导出 CSV");
    const confirm = mocks.confirm.mock.calls[0][0] as { onOk: () => Promise<void> };
    await act(async () => confirm.onOk());
    expect(host.querySelector(".audit-export-panel span")?.textContent).toBe(expected);
  });

  it("保持未选择记录和系统记录的字段兜底", async () => {
    await render();
    expect(drawer().dataset.drawerOpen).toBe("false");
    expect(drawer().textContent).toContain("未选择记录请选择一条操作记录查看详情。");
    await act(async () => host.querySelector<HTMLElement>('[data-row="audit-1"]')!.click());
    expect(drawer().dataset.drawerOpen).toBe("true");
    expect(drawer().dataset.drawerWidth).toBe("640");
    expect(field("操作人").textContent).toBe("系统自动处理");
    expect(field("操作人").querySelector("span")).toBeNull();
    expect(field("操作内容").textContent).toBe("登录成功");
    expect(field("操作内容").querySelector("span")?.title).toBe("auth.login_succeeded");
    expect(field("操作对象").textContent).toBe("系统");
    expect(field("操作对象").querySelector("span")?.title).toBe("");
    expect(["说明", "IP 地址", "浏览器", "请求编号"].map((label) => field(label).textContent)).toEqual(["-", "-", "-", "-"]);
    expect(field("时间").textContent).toBe("invalid-time");
    expect([...drawer().querySelectorAll("pre")].map((node) => node.textContent)).toEqual(["未记录", "未记录"]);
    expect(drawer().textContent).toContain("只读记录操作记录不可修改、不可删除；密码等敏感内容显示时已自动隐藏。");
  });

  it("保持操作人和对象编号及敏感字段的展示遮盖", async () => {
    const record = log({
      actor_id: "actor-123456789", target_type: "exam", target_id: "exam-123456789",
      reason: "password=reason-secret token=reason-token safe=ok", user_agent: "Bearer browser-secret",
      ip_address: "127.0.0.1", request_id: "request-1",
      before_value: { password: "before-secret", profile: { api_token: "before-token" }, entries: [{ credential: "before-credential" }, "Bearer before-bearer"], note: "password=before-query&safe=ok" },
      after_value: { authorization: "Bearer after-bearer", refresh_token: "after-token", normal: "kept" }
    });
    mocks.listLogs.mockResolvedValue({ audit_logs: [record], next_cursor: "", has_more: false });
    await render();
    await act(async () => host.querySelector<HTMLElement>('[data-row="audit-1"]')!.click());
    expect(field("操作人").textContent).toBe("操作人员（ID actor-12）");
    expect(field("操作人").querySelector("span")?.title).toBe(record.actor_id);
    expect(field("操作对象").textContent).toBe("考试（编号 exam-123）");
    expect(field("操作对象").querySelector("span")?.title).toBe("exam:exam-123456789");
    expect(field("说明").textContent).toBe("password=*** token=*** safe=ok");
    expect(field("浏览器").textContent).toBe("Bearer ***");
    expect(field("IP 地址").textContent).toBe("127.0.0.1");
    expect(field("请求编号").textContent).toBe("request-1");
    const values = [...drawer().querySelectorAll("pre")].map((node) => JSON.parse(node.textContent!));
    expect(values).toEqual([
      { password: "***", profile: { api_token: "***" }, entries: [{ credential: "***" }, "Bearer ***"], note: "password=***&safe=ok" },
      { authorization: "***", refresh_token: "***", normal: "kept" }
    ]);
  });

  it.each(["Enter", " "])("按 %s 打开详情，关闭后的下一帧恢复行焦点", async (key) => {
    await render();
    const row = host.querySelector<HTMLElement>('[data-row="audit-1"]')!;
    row.focus();
    const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true });
    await act(async () => { row.dispatchEvent(event); });
    expect(event.defaultPrevented).toBe(true);
    expect(drawer().dataset.drawerOpen).toBe("true");
    const close = [...drawer().querySelectorAll<HTMLButtonElement>("button")].find((button) => button.textContent === "关闭详情")!;
    close.focus();
    await click("关闭详情");
    expect(drawer().dataset.drawerOpen).toBe("false");
    expect(document.activeElement).toBe(close);
    expect(frame).not.toBeNull();
    await act(async () => { frame!(0); });
    expect(document.activeElement).toBe(row);
  });
});
