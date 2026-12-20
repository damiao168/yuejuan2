// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { TableColumnsType, UploadProps } from "antd";
import type { ColumnType } from "antd/es/table";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiClientError } from "../../api/client";
import type { Exam } from "../../api/exams";
import type { Student } from "../../api/org";
import type { OcrTask, SubmissionPage } from "../../api/submissions";
import { AuthProvider } from "../../auth/AuthContext";
import type { SessionUser } from "../../auth/session";
import type { CapturePage, SubmissionView } from "./captureQueries";
import type { capturePageColumns, captureSubmissionColumns } from "./submissionColumns";
import { SubmissionCapturePage } from "./SubmissionCapturePage";

const mocks = vi.hoisted(() => ({
  exams: vi.fn(), capture: vi.fn(), next: vi.fn(), detail: vi.fn(),
  create: vi.fn(), upload: vi.fn(), addPage: vi.fn(), integrity: vi.fn(), quality: vi.fn(),
  download: vi.fn(), replaceUpload: vi.fn(), replace: vi.fn(), getSubmission: vi.fn(), ocrTasks: vi.fn(),
  uploadProps: vi.fn(), columns: vi.fn(), error: vi.fn(), success: vi.fn(), tableMount: vi.fn(),
}));

vi.mock("../../api/exams", () => ({ listExams: mocks.exams }));
vi.mock("../../api/files", () => ({
  downloadFileBlob: mocks.download, uploadFileWithProgress: mocks.upload, uploadFile: mocks.replaceUpload,
}));
vi.mock("../../api/capture", () => ({ runImageQualityCheck: mocks.quality }));
vi.mock("../../api/submissions", () => ({
  createSubmission: mocks.create, addSubmissionPage: mocks.addPage, runQualityCheck: mocks.integrity,
  getSubmission: mocks.getSubmission, listOcrTasks: mocks.ocrTasks, replaceSubmissionPage: mocks.replace,
}));
vi.mock("../../api/client", () => ({
  ApiClientError: class extends Error {
    constructor(readonly status: number, readonly code: string, message: string) { super(message); }
  },
  getUserErrorMessage: (error: unknown, fallback: string) => error instanceof Error ? error.message : fallback,
  getSafeUserText: (value: string, fallback: string) => value || fallback,
}));
vi.mock("./captureQueries", () => ({
  loadCapturePage: mocks.capture, loadNextCapturePage: mocks.next, buildSubmissionView: mocks.detail,
}));
vi.mock("../../router/query", () => ({ hashQueryParam: () => "" }));
vi.mock("../grading/workbench/components/OcrWorkerAlert", () => ({ OcrWorkerAlert: () => null }));
vi.mock("./processing/ProcessingOperationsPanel", () => ({ ProcessingOperationsPanel: () => null }));
vi.mock("./submissionColumns", async () => {
  const React = await import("react");
  return {
    captureSubmissionColumns: (options: Parameters<typeof captureSubmissionColumns>[0]) => {
      mocks.columns(options);
      return [{ render: (_value: unknown, row: SubmissionView) => React.createElement("div", null,
        React.createElement("button", { onClick: () => void options.openPages(row) }, `页面 ${row.submission.id}`),
        React.createElement("button", { onClick: () => void options.openOcrDrawer(row) }, `OCR ${row.submission.id}`)) }];
    },
    capturePageColumns: (options: Parameters<typeof capturePageColumns>[0]) => [{
      render: (_value: unknown, page: SubmissionPage) => React.createElement("div", null,
        React.createElement("button", { onClick: () => void options.previewPage(page) }, `预览 ${page.id}`),
        React.createElement("button", {
          disabled: !options.canWrite || Boolean(options.actioning),
          onClick: () => void options.replacePage(page, new File(["new"], "scan.png")),
        }, `重传 ${page.id}`)),
    }],
    captureOcrTaskColumns: () => [],
  };
});
vi.mock("../../components/common/PageState", async () => {
  const React = await import("react");
  return {
    LoadingState: ({ label }: { label: string }) => React.createElement("p", { "data-state": "loading" }, label),
    EmptyState: ({ title, description }: { title: string; description: string }) => React.createElement("div", { "data-state": "empty" }, title, description),
    ErrorState: ({ message, onRetry }: { message: string; onRetry?: () => void }) => React.createElement("div", { "data-state": "error" },
      message, onRetry ? React.createElement("button", { onClick: onRetry }, "重试") : null),
  };
});
vi.mock("@edugrade/ui", async () => {
  const React = await import("react");
  return {
    PageHeader: ({ title, actions }: { title: string; actions: ReactNode }) => React.createElement("header", null, title, actions),
    FilterBar: ({ children }: { children: ReactNode }) => React.createElement("div", null, children),
    DataTableShell: ({ title, description, children }: { title: string; description: string; children: ReactNode }) =>
      React.createElement("section", { "data-table-shell": true }, title, React.createElement("p", null, description), children),
  };
});
vi.mock("../../components/common/ResponsiveTable", async () => {
  const React = await import("react");
  function ResponsiveTable<T extends object>({ columns, dataSource = [], locale, rowClassName }: {
    columns: TableColumnsType<T>; dataSource?: T[]; locale?: { emptyText?: ReactNode }; rowClassName?: (row: T) => string;
  }) {
    const [instance] = React.useState(() => { mocks.tableMount(); return mocks.tableMount.mock.calls.length; });
    const flatColumns = columns.flatMap((column) => "children" in column ? column.children : [column]);
    const cell = (column: ColumnType<T>, row: T, index: number) => {
      const value = typeof column.dataIndex === "string" ? (row as Record<string, unknown>)[column.dataIndex] : undefined;
      const rendered = column.render?.(value, row, index);
      if (rendered && typeof rendered === "object" && "children" in rendered && "props" in rendered) return rendered.children;
      return rendered as ReactNode;
    };
    return React.createElement("div", { "data-table-instance": instance },
      dataSource.length === 0 ? locale?.emptyText : dataSource.map((row, index) => React.createElement("div", {
        key: index, "data-row-id": (row as { id?: string; submission?: { id: string } }).id ?? (row as { submission?: { id: string } }).submission?.id,
        className: rowClassName?.(row),
      }, flatColumns.map((column, columnIndex) => React.createElement("span", { key: columnIndex }, cell(column, row, index))))));
  }
  return { ResponsiveTable };
});
vi.mock("antd", async () => {
  const React = await import("react");
  const Wrap = ({ children, className }: { children: ReactNode; className?: string }) => React.createElement("div", { className }, children);
  const Descriptions = Object.assign(Wrap, { Item: ({ label, children }: { label: string; children: ReactNode }) => React.createElement("div", null, label, children) });
  const List = Object.assign(({ dataSource, renderItem, className }: {
    dataSource: { id: string }[]; renderItem: (item: { id: string }) => ReactNode; className?: string;
  }) => React.createElement("div", { className }, dataSource.map((item) => React.createElement(React.Fragment, { key: item.id }, renderItem(item)))), { Item: Wrap });
  return {
    App: { useApp: () => ({ message: { error: mocks.error, success: mocks.success } }) },
    Alert: ({ message, description }: { message: string; description: string }) => React.createElement("div", null, message, description),
    Button: ({ children, onClick, disabled, loading }: { children: ReactNode; onClick?: () => void; disabled?: boolean; loading?: boolean }) =>
      React.createElement("button", { onClick, disabled, "data-loading": String(Boolean(loading)) }, children),
    Drawer: ({ title, open, onClose, children }: { title: string; open: boolean; onClose: () => void; children: ReactNode }) =>
      open ? React.createElement("aside", { "data-drawer": title }, React.createElement("button", { onClick: onClose }, `关闭 ${title}`), children) : null,
    Input: ({ value, onChange, placeholder }: { value: string; onChange: React.ChangeEventHandler<HTMLInputElement>; placeholder: string }) =>
      React.createElement("input", { value, onChange, placeholder }),
    InputNumber: ({ value, onChange }: { value: number; onChange: (value: number) => void }) =>
      React.createElement("input", { type: "number", value, onChange: (event: React.ChangeEvent<HTMLInputElement>) => onChange(Number(event.target.value)) }),
    Select: ({ value, options, onChange, className }: { value?: string; options: { value: string; label: string }[]; onChange: (value: string) => void; className?: string }) =>
      React.createElement("select", { value: value ?? "", className, onChange: (event: React.ChangeEvent<HTMLSelectElement>) => onChange(event.target.value) },
        options.map((option) => React.createElement("option", { key: option.value, value: option.value }, option.label))),
    Upload: (props: UploadProps) => { mocks.uploadProps(props); return React.createElement("div", null, props.children); },
    Progress: ({ percent, status, className }: { percent: number; status?: string; className?: string }) => React.createElement("progress", { value: percent, max: 100, "data-status": status, className }),
    Descriptions, List, Space: Wrap, Tooltip: Wrap,
  };
});

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

function exam(id = "exam-a"): Exam {
  return {
    id, tenant_id: "tenant-a", school_id: "school-a", name: id, subject: "mathematics", exam_type: "test",
    total_score: 100, status: "collecting", grading_mode: "ai_assisted", appeal_enabled: false,
    publish_policy: "manual", created_by: "teacher-a", class_ids: [], revision: 1,
  };
}

function row(id = "submission-a"): SubmissionView {
  return {
    submission: {
      id, tenant_id: "tenant-a", exam_id: "exam-a", student_id: "student-a", candidate_no: "考号甲",
      source_type: "image_upload", status: "created", expected_page_count: 1, actual_page_count: 1,
      quality_status: "unchecked", quality_issues: [], collected_by: "teacher-a", revision: 1, created_at: "2026-10-04T00:00:00Z",
    },
    pages: [{ id: "page-a", tenant_id: "tenant-a", submission_id: id, file_asset_id: "file-a", page_no: 1,
      status: "uploaded", quality_issues: [], created_at: "2026-10-04T00:00:00Z" }],
    ocrTasks: [], ocrNextCursor: "", ocrHasMore: false, segments: [],
  };
}

function task(id = "task-a"): OcrTask {
  return {
    id, tenant_id: "tenant-a", submission_id: "submission-a", status: "completed", engine: "ocr", engine_version: "v1",
    attempt_count: 1, min_confidence: 0.8, result_count: 1, requires_human_review: false, requested_by: "teacher-a", created_at: "2026-10-04T00:00:00Z",
    results: [{ id: "result-a", tenant_id: "tenant-a", ocr_task_id: id, submission_id: "submission-a", submission_page_id: "page-a",
      text: "识别文本", bbox: [0, 0, 10, 10], confidence: 0.956, ocr_engine: "ocr", ocr_version: "v1", created_at: "2026-10-04T00:00:00Z" }],
  };
}

const student: Student = { id: "student-a", tenant_id: "tenant-a", school_id: "school-a", class_id: "class-a", student_no: "0001", name: "学生甲", status: "active" };
const administrator: SessionUser = {
  id: "teacher-a", tenant: "tenant-a", username: "school-admin", displayName: "学校管理员", name: "学校管理员",
  role: "school_admin", roles: ["school_admin"], school: "本校", currentExam: "考试",
  permissions: ["capture:manage", "org:manage"], publicComputer: false,
  organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school-a", "school-b"], gradeIds: [], classIds: [] }
};
function capture(rows = [row()]): CapturePage {
  return { rows, students: [student], nextCursor: "", hasMore: false };
}

describe("答题卡采集页面重构边界", () => {
  let root: Root;
  let host: HTMLDivElement;
  let props: Parameters<typeof SubmissionCapturePage>[0];
  let events: string[];
  let queryClient: QueryClient;

  beforeEach(() => {
    vi.resetAllMocks();
    queryClient = new QueryClient();
    notifyManager.setScheduler(queueMicrotask);
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    window.location.hash = "";
    props = { canManage: true, canReadStudentNames: true, initialExamId: "exam-a" };
    events = [];
    mocks.exams.mockResolvedValue({ exams: [exam(), exam("exam-b")] });
    mocks.capture.mockImplementation(async () => { events.push("refresh"); return capture(); });
    mocks.next.mockResolvedValue(capture([]));
    mocks.detail.mockResolvedValue(row());
    mocks.create.mockImplementation(async () => { events.push("create"); return { submission: row().submission }; });
    mocks.upload.mockImplementation(async (_file, _owner, progress: (percent: number) => void) => { events.push("upload"); progress(100); return { file: { id: "uploaded-file" } }; });
    mocks.addPage.mockImplementation(async () => { events.push("associate"); return {}; });
    mocks.integrity.mockImplementation(async () => { events.push("integrity"); return { result: { valid: true, issues: [] } }; });
    mocks.quality.mockImplementation(async () => { events.push("quality"); return {}; });
    mocks.ocrTasks.mockResolvedValue({ tasks: [], next_cursor: "", has_more: false });
    vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL: vi.fn(() => "blob:preview"), revokeObjectURL: vi.fn() }));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(async () => {
    await act(async () => { root.unmount(); });
    queryClient.clear();
    notifyManager.setScheduler(callback => { setTimeout(callback, 0); });
    host.remove();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  async function renderPage(next: Partial<typeof props> = {}, user = administrator) {
    props = { ...props, ...next };
    await act(async () => { root.render(<AuthProvider user={user} logout={vi.fn()}><QueryClientProvider client={queryClient}><SubmissionCapturePage {...props} /></QueryClientProvider></AuthProvider>); });
  }

  function button(label: string) {
    const target = [...host.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent === label);
    expect(target).toBeDefined();
    return target!;
  }

  async function click(label: string) {
    await act(async () => { button(label).click(); });
  }

  it("OCR详情关闭或切换答卷后丢弃迟到结果", async () => {
    const old = deferred<SubmissionView>();
    mocks.capture.mockResolvedValue(capture([row("A"), row("B")]));
    mocks.detail.mockImplementation((submission: { id: string }) => submission.id === "A" ? old.promise : Promise.resolve({ ...row("B"), ocrTasks: [task("B-task")] }));
    await renderPage();
    await act(async () => { button("OCR A").click(); button("OCR A").click(); });
    expect(mocks.detail).toHaveBeenCalledOnce();
    await click("关闭 文字识别详情");
    await click("OCR B");
    await act(async () => old.resolve({ ...row("A"), ocrTasks: [task("A-task")] }));
    const drawer = host.querySelector('[data-drawer="文字识别详情"]');
    expect(drawer?.querySelector('[data-row-id="B-task"]')).not.toBeNull();
    expect(drawer?.querySelector('[data-row-id="A-task"]')).toBeNull();
    await click("关闭 文字识别详情");
    expect(host.querySelector('[data-drawer="文字识别详情"]')).toBeNull();
  });

  it("切换考试后迟到的OCR详情不能重开旧考试抽屉", async () => {
    const old = deferred<SubmissionView>();
    mocks.detail.mockReturnValue(old.promise);
    await renderPage();
    await click("OCR submission-a");
    await renderPage({ initialExamId: "exam-b" });
    await act(async () => old.resolve({ ...row(), ocrTasks: [task("old-exam-task")] }));
    expect(host.querySelector('[data-drawer="文字识别详情"]')).toBeNull();
    expect(host.querySelector('[data-row-id="old-exam-task"]')).toBeNull();
  });

  it("考试列表加载先于采集错误，成功后再显示采集失败", async () => {
    const pending = deferred<{ exams: Exam[] }>();
    mocks.exams.mockReturnValue(pending.promise);
    mocks.capture.mockRejectedValue(new Error("采集读取失败"));
    await renderPage();
    expect(host.querySelector('[data-state="loading"]')?.textContent).toBe("正在读取考试列表");
    expect(host.querySelector('[data-state="error"]')).toBeNull();
    await act(async () => { pending.resolve({ exams: [exam()] }); });
    expect(host.querySelector('[data-state="error"]')?.textContent).toContain("采集读取失败");
  });

  it("考试列表失败可重试，空考试列表不展示残留采集记录", async () => {
    mocks.exams.mockRejectedValueOnce(new Error("考试读取失败")).mockResolvedValueOnce({ exams: [] });
    await renderPage();
    expect(host.querySelector('[data-state="error"]')?.textContent).toContain("考试读取失败");
    await click("重试");
    expect(host.querySelector('[data-state="empty"]')?.textContent).toContain("暂无考试");
    expect(host.querySelector("[data-table-shell]")).toBeNull();
  });

  it("采集加载完成后保留过滤数、失败后缀和详情警告", async () => {
    const pending = deferred<CapturePage>();
    mocks.capture.mockReturnValue(pending.promise);
    await renderPage();
    expect(host.querySelector('[data-state="loading"]')?.textContent).toBe("正在读取答题卡记录");
    const failed = row("failed-row");
    failed.submission.quality_status = "failed";
    failed.detailError = "详情读取失败";
    await act(async () => { pending.resolve(capture([row(), failed])); });
    expect(host.querySelector("[data-table-shell] p")?.textContent).toBe("2 / 2 条记录，已完成 0 份；1 份需核对，请查看原因后前往批次处理");
    expect(host.querySelector('[data-row-id="failed-row"]')?.className).toBe("row-with-warning");
  });

  it("考试切换后迟到的列表结果不能覆盖新考试", async () => {
    const pending = deferred<CapturePage>();
    mocks.capture.mockImplementation((id: string) => id === "exam-a" ? pending.promise : Promise.resolve(capture([row("new-row")])));
    await renderPage();
    await renderPage({ initialExamId: "exam-b" });
    expect(host.querySelector('[data-row-id="new-row"]')).not.toBeNull();
    await act(async () => { pending.resolve(capture([row("old-row")])); });
    expect(host.querySelector('[data-row-id="old-row"]')).toBeNull();
    expect(host.querySelector('[data-row-id="new-row"]')).not.toBeNull();
  });

  it("学校授权收紧后，中止旧答卷详情并清除学生姓名", async () => {
    const pending = deferred<SubmissionView>();
    mocks.detail.mockReturnValue(pending.promise);
    await renderPage();
    await click("页面 submission-a");
    expect(host.textContent).toContain("学生甲");
    await click("OCR submission-a");
    const signal: AbortSignal = mocks.detail.mock.calls[0][3];
    mocks.exams.mockResolvedValue({ exams: [] });
    const restricted = { ...administrator, organizationScope: { ...administrator.organizationScope, schoolIds: ["school-b"] } };
    await renderPage({ canReadStudentNames: false }, restricted);
    expect(signal.aborted).toBe(true);
    expect(mocks.capture).toHaveBeenCalledTimes(1);
    await act(async () => pending.resolve({ ...row(), ocrTasks: [task("old-ocr")] }));
    expect(host.textContent).not.toContain("学生甲");
    expect(host.querySelector('[data-drawer="文字识别详情"]')).toBeNull();
    expect(host.querySelector('[data-row-id="old-ocr"]')).toBeNull();
  });

  it("打开另一份答卷后，旧页面详情不能替换当前抽屉", async () => {
    const previous = { ...row("old"), pages: [] };
    const next = row("new");
    next.pages[0].id = "new-page";
    const pending = deferred<SubmissionView>();
    mocks.capture.mockResolvedValue(capture([previous, next]));
    mocks.detail.mockReturnValue(pending.promise);
    await renderPage();
    await click("页面 old");
    const signal: AbortSignal = mocks.detail.mock.calls[0][3];
    await click("页面 new");
    expect(signal.aborted).toBe(true);
    await act(async () => pending.resolve(row("old")));
    expect(host.querySelector('[data-drawer="答题卡页面"] [data-row-id="new-page"]')).not.toBeNull();
    expect(host.querySelector('[data-drawer="答题卡页面"] [data-row-id="page-a"]')).toBeNull();
  });

  it("刷新中止旧分页，从第一页重载并保留当前搜索", async () => {
    mocks.capture.mockResolvedValueOnce({ ...capture(), nextCursor: "next", hasMore: true }).mockResolvedValueOnce(capture([row("refreshed")]));
    const oldPage = deferred<CapturePage>();
    mocks.next.mockReturnValue(oldPage.promise);
    await renderPage();
    await click("加载更多答题卡");
    const signal: AbortSignal = mocks.next.mock.calls[0][4];
    expect(mocks.next).toHaveBeenCalledExactlyOnceWith("exam-a", "next", true, undefined, signal);
    const input = host.querySelector<HTMLInputElement>('input[placeholder="搜索学生或准考证号"]')!;
    input.focus();
    await click("刷新");
    expect(signal.aborted).toBe(true);
    await act(async () => oldPage.resolve(capture([row("obsolete")])));
    expect(host.querySelector('[data-row-id="refreshed"]')).not.toBeNull();
    expect(host.querySelector('[data-row-id="obsolete"]')).toBeNull();
    expect(document.activeElement).toBe(input);
  });

  it("分页返回权限错误会隐藏已显示答卷并关闭详情", async () => {
    mocks.capture.mockResolvedValue({ ...capture(), nextCursor: "next", hasMore: true });
    mocks.next.mockRejectedValue(new ApiClientError(403, "resource_scope_forbidden", "权限已变化"));
    vi.spyOn(console, "error").mockImplementation(() => {});
    await renderPage();
    await click("页面 submission-a");
    expect(host.textContent).toContain("学生甲");
    await click("加载更多答题卡");
    expect(host.querySelector('[data-state="error"]')?.textContent).toContain("权限已变化");
    expect(host.querySelector('[data-drawer="答题卡页面"]')).toBeNull();
    expect(host.querySelector('[data-row-id="submission-a"]')).toBeNull();
    expect(host.textContent).not.toContain("学生甲");
  });

  it("同一替换只上传一次，离开后返回原考试不能继续关联", async () => {
    const upload = deferred<{ file: { id: string } }>();
    mocks.replaceUpload.mockReturnValue(upload.promise);
    await renderPage();
    await click("页面 submission-a");
    await act(async () => { button("重传 page-a").click(); button("重传 page-a").click(); });
    expect(mocks.replaceUpload).toHaveBeenCalledOnce();
    await renderPage({ initialExamId: "exam-b" });
    await renderPage({ initialExamId: "exam-a" });
    await act(async () => upload.resolve({ file: { id: "new-asset" } }));
    expect(mocks.replace).not.toHaveBeenCalled();
    expect(mocks.getSubmission).not.toHaveBeenCalled();
    expect(mocks.success).not.toHaveBeenCalled();
  });

  it("替换入库后主动重读原答卷，展示服务端新修订", async () => {
    mocks.replaceUpload.mockResolvedValue({ file: { id: "new-asset" } });
    mocks.replace.mockResolvedValue({});
    const detail = row();
    detail.submission.revision = 2;
    detail.pages[0].id = "new-page";
    mocks.getSubmission.mockResolvedValue({ submission: detail.submission });
    mocks.detail.mockResolvedValue(detail);
    await renderPage();
    await click("页面 submission-a");
    await click("重传 page-a");
    expect(mocks.replace).toHaveBeenCalledExactlyOnceWith("submission-a", 1, "new-asset");
    expect(mocks.getSubmission).toHaveBeenCalledExactlyOnceWith("submission-a", expect.any(AbortSignal));
    expect(host.querySelector('[data-drawer="答题卡页面"] [data-row-id="new-page"]')).not.toBeNull();
    expect(mocks.success).toHaveBeenCalledOnce();
  });

  it("历史页不再新建旧上传链，正常处理转当前已授权考试批次", async () => {
    const navigate = vi.fn(); await renderPage({ onNavigate: navigate });
    expect(host.textContent).toContain("历史答卷");
    expect([...host.querySelectorAll("button")].map(item => item.textContent).join("、")).not.toMatch(/转入待识别|开始识别|生成题目区域|上传答题卡/);
    expect(mocks.uploadProps).not.toHaveBeenCalled();
    await click("前往批次导入与处理"); expect(navigate).toHaveBeenCalledExactlyOnceWith("/exams/exam-a/capture");
    for (const write of [mocks.create, mocks.upload, mocks.addPage, mocks.integrity, mocks.quality]) expect(write).not.toHaveBeenCalled();
  });

  it("无已授权考试或未提供导航时不能进入任意批次", async () => {
    const navigate = vi.fn(); mocks.exams.mockResolvedValue({ exams: [] });
    await renderPage({ onNavigate: navigate }); expect(button("前往批次导入与处理").disabled).toBe(true);
    expect(navigate).not.toHaveBeenCalled(); expect(mocks.create).not.toHaveBeenCalled();
  });

  it("只读权限重渲染保留搜索焦点和表格，采集能力按真实权限展示", async () => {
    await renderPage();
    const input = host.querySelector<HTMLInputElement>('input[placeholder="搜索学生或准考证号"]')!;
    input.focus();
    const table = host.querySelector("[data-table-instance]");
    await renderPage({ canManage: false, canManageProcessing: false });
    expect(document.activeElement).toBe(input);
    expect(host.querySelector("[data-table-instance]")).toBe(table);
    expect(host.querySelectorAll(".upload-queue-item")).toHaveLength(0);
    expect(host.textContent).toContain("新增导入或继续处理需要采集权限");
    await renderPage({ canReadStudentNames: false });
    expect(mocks.capture).toHaveBeenLastCalledWith("exam-a", false, undefined, expect.any(AbortSignal));
    await click("页面 submission-a");
    expect(host.querySelector('[data-drawer="答题卡页面"]')?.textContent).toContain("无姓名权限");
    expect(host.querySelector('[data-drawer="答题卡页面"]')?.textContent).not.toContain("学生甲");
  });

  it.each([
    { contentType: "image/png", label: "扫描图片", selector: ".page-preview img" },
    { contentType: "application/pdf", label: "PDF 文档", selector: ".page-preview iframe" },
    { contentType: "application/octet-stream", label: "其他文件", selector: ".page-preview" },
  ])("$contentType 预览保留内容分类及新窗口参数", async ({ contentType, label, selector }) => {
    mocks.download.mockResolvedValue({ blob: new Blob(["data"]), contentType });
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    await renderPage();
    await click("页面 submission-a");
    await click("预览 page-a");
    expect(host.querySelector(".page-preview p")?.textContent).toBe(label);
    expect(host.querySelector(selector)).not.toBeNull();
    if (contentType === "application/octet-stream") {
      expect(host.querySelector(".page-preview")?.textContent).toContain("该文件类型不支持内嵌预览");
      expect(host.querySelector(".page-preview img, .page-preview iframe")).toBeNull();
    }
    await click("新窗口打开");
    expect(open).toHaveBeenCalledWith("blob:preview", "_blank", "noopener,noreferrer");
  });

  it("关闭抽屉后迟到的下载不能创建或回填预览地址", async () => {
    const pending = deferred<{ blob: Blob; contentType: string }>();
    mocks.download.mockReturnValue(pending.promise);
    await renderPage();
    await click("页面 submission-a");
    await click("预览 page-a");
    await click("关闭 答题卡页面");
    await act(async () => { pending.resolve({ blob: new Blob(["data"]), contentType: "image/png" }); });
    expect(URL.createObjectURL).not.toHaveBeenCalled();
    expect(host.querySelector(".page-preview")).toBeNull();
  });

  it("OCR 加载后展示结果并按页面编号和百分比显示，不因普通重渲染丢失抽屉", async () => {
    const pending = deferred<SubmissionView>();
    mocks.detail.mockReturnValue(pending.promise);
    await renderPage();
    await click("OCR submission-a");
    expect(host.querySelector('[data-drawer="文字识别详情"]')?.textContent).toContain("正在读取识别详情");
    await act(async () => { pending.resolve({ ...row(), ocrTasks: [task()] }); });
    const result = host.querySelector(".ocr-result-block");
    expect(result?.textContent).toContain("第 1 页");
    expect(result?.textContent).toContain("96%");
    await renderPage({ canManage: false });
    expect(host.querySelector(".ocr-result-block")).toBe(result);
  });

  it("OCR 详情失败显示错误，重新打开空任务时显示空结果", async () => {
    mocks.detail.mockRejectedValueOnce(new Error("OCR 详情读取失败")).mockResolvedValueOnce(row());
    await renderPage();
    await click("OCR submission-a");
    expect(host.querySelector('[data-drawer="文字识别详情"] [data-state="error"]')?.textContent).toContain("OCR 详情读取失败");
    await click("关闭 文字识别详情");
    await click("OCR submission-a");
    expect(host.querySelector('[data-drawer="文字识别详情"]')?.textContent).toContain("暂无识别结果");
    expect(host.querySelector(".ocr-result-list")).toBeNull();
  });
  it("切换考试后批次入口只定位当前实际考试",async()=>{
    mocks.exams.mockResolvedValue({exams:[exam("exam-a"),exam("exam-b")]});
    mocks.capture.mockImplementation(async(id:string)=>{ const value=row(`${id}-row`); value.submission.exam_id=id; return capture([value]); });
    const navigate=vi.fn(); await renderPage({onNavigate:navigate});
    const picker=host.querySelector<HTMLSelectElement>("select.exam-picker")!;
    await act(async()=>{picker.value="exam-b";picker.dispatchEvent(new Event("change",{bubbles:true}));});
    expect(picker.value).toBe("exam-b"); expect(host.querySelector('[data-row-id="exam-b-row"]')).not.toBeNull();
    await click("前往批次导入与处理");
    expect(navigate).toHaveBeenCalledExactlyOnceWith("/exams/exam-b/capture");
    expect(mocks.create).not.toHaveBeenCalled();
    expect(mocks.capture).toHaveBeenLastCalledWith("exam-b", true, undefined, expect.any(AbortSignal));
    expect(picker.value).toBe("exam-b");
    expect(host.querySelector('[data-row-id="exam-a-row"]')).toBeNull();
    expect(host.querySelector('[data-row-id="exam-b-row"]')).not.toBeNull();
  });

});
