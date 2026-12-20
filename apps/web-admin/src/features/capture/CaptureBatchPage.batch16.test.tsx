// @vitest-environment jsdom
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { UploadProps } from "antd";
import type { CaptureBatch, CaptureBatchWorkbench, CaptureFile, CapturePage, MatchingQueue, ProcessingSummary } from "../../api/capture";
import type { SessionUser } from "../../auth/session";
import type { CaptureCollectionSummary } from "../../api/captureCollection";
import { CaptureBatchPage } from "./CaptureBatchPage";
import { useCaptureBatchPage } from "./useCaptureBatchPage";
import { setBusinessCommandScope } from "../../api/businessCommand";
import { batchCreateCommandKey } from "./batchCreateCommand";

type CaptureBatchFixture = CaptureBatchWorkbench & { files: CaptureFile[]; pages: CapturePage[] };
const mocks = vi.hoisted(() => ({
  detail: undefined as CaptureBatchFixture | undefined, summaries: {} as Record<string, ProcessingSummary>,
  batches: undefined as CaptureBatch[] | undefined, detailError: undefined as string | undefined, detailLoading: false,
  matching: undefined as MatchingQueue | undefined, matchingLoading: false,
  loadBatches: vi.fn(), loadDetail: vi.fn(), loadMatching: vi.fn(), resetDetail: vi.fn(), mergeBatches: vi.fn(), setSelectedId: vi.fn(), setMatching: vi.fn(),
  upload: vi.fn(), confirm: vi.fn(), retry: vi.fn(), success: vi.fn(), error: vi.fn(), info: vi.fn(), matchingProps: vi.fn(),
  matchStudent: vi.fn(), markUnknown: vi.fn(), matchPage: vi.fn(), lifecycle: vi.fn(), split: vi.fn(), merge: vi.fn(),
  form: { validateFields: vi.fn(), resetFields: vi.fn(), setFieldsValue: vi.fn() },
  targets: vi.fn(), getBatch: vi.fn(),
  createBatch: vi.fn(), recoverBatch: vi.fn(), override: vi.fn(),
  readFiles: vi.fn(), readPages: vi.fn(), readSubmissions: vi.fn(), readGroups: vi.fn(), readProcessing: vi.fn(), qualityProps: vi.fn(),
  listLoading: false,
  uploading: false, uploadProps: undefined as UploadProps | undefined,
  collectionProps: vi.fn(), exclude: vi.fn(), reopen: vi.fn(),
  collectionSummary: undefined as CaptureCollectionSummary | undefined,
}));

vi.mock("../../api/capture", () => ({
  createCaptureBatch: mocks.createBatch, recoverCaptureBatchCommand: mocks.recoverBatch, overrideCapturePageQuality: mocks.override,
  confirmRegistration: mocks.confirm, retryRegistration: mocks.retry, findCaptureTargets: mocks.targets, getCaptureBatchSummary: mocks.getBatch, reopenCaptureBatch: mocks.reopen,
  listCaptureBatchFiles: mocks.readFiles, listCaptureBatchPages: mocks.readPages, listCaptureBatchSubmissions: mocks.readSubmissions,
  listCaptureUploadGroups: mocks.readGroups, getProcessingSummary: mocks.readProcessing,
}));
vi.mock("../../api/captureCollection", () => ({ excludeCaptureFile: mocks.exclude }));
vi.mock("../../api/client", () => ({
  apiClient: {},
  ApiClientError: class extends Error {},
  getUserErrorMessage: (error: unknown, fallback: string) => error instanceof Error ? error.message : fallback,
}));
vi.mock("./useCaptureBatchList", () => ({ useCaptureBatchList: () => ({
  batches: mocks.batches ?? (mocks.detail ? [mocks.detail.batch] : []), selectedId: "batch-16", mergeBatches: mocks.mergeBatches, setSelectedId: mocks.setSelectedId,
  loading: mocks.listLoading, loadingMoreBatches: false, hasMoreBatches: false, error: null, loadBatches: mocks.loadBatches, loadMoreBatches: mocks.loadBatches,
}) }));
vi.mock("./useCaptureBatchDetail", () => ({ useCaptureBatchDetail: () => ({
  detail: mocks.detail, detailError: mocks.detailError, detailLoading: mocks.detailLoading, matching: mocks.matching, matchingLoading: mocks.matchingLoading, setMatching: mocks.setMatching,
  loadDetail: mocks.loadDetail, loadMatching: mocks.loadMatching, resetDetail: mocks.resetDetail,
}) }));
vi.mock("./useCaptureUpload", () => ({ useCaptureUpload: () => ({ uploading: mocks.uploading, uploadSources: mocks.upload, retryUpload: vi.fn(), discardUpload: vi.fn() }) }));
vi.mock("./useCaptureCollection", () => ({ useCaptureCollection: () => ({ summary: mocks.collectionSummary, loading: false, load: mocks.loadBatches, acceptSummary: vi.fn() }) }));
vi.mock("./CaptureCollectionPanel", () => ({ CaptureCollectionPanel: (props: object) => { mocks.collectionProps(props); return <section aria-label="本场学生答卷核对" />; } }));
vi.mock("./useCaptureMatchActions", () => ({ useCaptureMatchActions: () => ({
  matchStudent: mocks.matchStudent, markUnknown: mocks.markUnknown, matchPage: mocks.matchPage,
  changePageLifecycle: mocks.lifecycle, splitSubmission: mocks.split, mergeSubmissions: mocks.merge,
}) }));
vi.mock("./captureColumns", async (importOriginal) => ({
  ...await importOriginal<typeof import("./captureColumns")>(),
  captureFileColumns: () => [], capturePageColumns: () => [],
}));
vi.mock("./ImageQualityWorkspace", () => ({ ImageQualityWorkspace: (props: { pagination: ReactNode }) => { mocks.qualityProps(props); return <>{props.pagination}</>; } }));
vi.mock("./registration/RegistrationCorrectionWorkspace", () => ({ RegistrationCorrectionWorkspace: () => null }));
vi.mock("./MatchingWorkspace", () => ({ MatchingWorkspace: (props: { queue: MatchingQueue; canManage: boolean }) => {
  mocks.matchingProps(props);
  return <div data-matching="true">匹配 {props.queue.batch_id}</div>;
} }));
vi.mock("../../components/common/StatusTag", () => ({ StatusTag: ({ children }: { children: ReactNode }) => <span>{children}</span> }));
vi.mock("../../components/common/PageState", () => ({
  LoadingState: ({ label }: { label: string }) => <div data-loading="true">{label}</div>,
  ErrorState: ({ message, onRetry }: { message: string; onRetry?: () => void }) => <div data-error="true">{message}<button onClick={onRetry}>重试</button></div>,
}));
vi.mock("../../components/common/ResponsiveTable", () => ({ ResponsiveTable: ({ pagination }: { pagination: false | { pageSize: number } }) => <div data-page-size={pagination === false ? "none" : pagination.pageSize} /> }));
vi.mock("antd", () => {
  const Wrap = ({ children }: { children?: ReactNode }) => <div>{children}</div>;
  return {
    App: { useApp: () => ({ message: { success: mocks.success, error: mocks.error, info: mocks.info }, modal: { confirm: vi.fn() } }) },
    Form: Object.assign(Wrap, { Item: Wrap, useForm: () => [mocks.form] }),
    Button: ({ children, onClick, disabled, loading, "aria-label": label }: { children?: ReactNode; onClick?: () => void; disabled?: boolean; loading?: boolean; "aria-label"?: string }) => <button onClick={onClick} disabled={disabled} data-loading={String(Boolean(loading))} aria-label={label}>{children}</button>,
    Empty: Object.assign(({ description }: { description: ReactNode }) => <div>{description}</div>, { PRESENTED_IMAGE_SIMPLE: null }),
    Input: Object.assign(Wrap, { TextArea: Wrap }),
    Select: ({ options = [], onChange, disabled, value, "aria-label": label }: { options?: { value: string | number; label: string }[]; onChange?: (value: string | number) => void; disabled?: boolean; value?: string | number; "aria-label"?: string }) => <select aria-label={label} value={value ?? ""} disabled={disabled} onChange={event => onChange?.(options.find(option => String(option.value) === event.target.value)?.value ?? "")}><option value="">选择</option>{options.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}</select>,
    Alert: ({ message, description, action }: { message: ReactNode; description?: ReactNode; action?: ReactNode }) => <aside>{message}{description}{action}</aside>, Space: Wrap,
    Upload: (props: UploadProps) => { mocks.uploadProps = props; return <div>{props.children}</div>; },
    Modal: ({ open, children, onOk, okText, okButtonProps }: { open: boolean; children: ReactNode; onOk?: () => void; okText?: string; okButtonProps?: { disabled?: boolean } }) => open ? <div>{children}<button disabled={okButtonProps?.disabled} onClick={onOk}>{okText ?? "确认"}</button></div> : null,
    Progress: ({ percent }: { percent: number }) => <progress value={percent} max={100} />,
    Tabs: ({ items, className, activeKey, onChange }: { items: { key: string; label: ReactNode; children: ReactNode }[]; className?: string; activeKey: string; onChange: (key: string) => void }) => <div className={className}><div role="tablist">{items.map(item => <button key={item.key} role="tab" data-tab-trigger={item.key} aria-selected={activeKey === item.key} onClick={() => onChange(item.key)}>{item.label}</button>)}</div>{items.map((item) => <section key={item.key} data-tab={item.key}>{item.children}</section>)}</div>,
  };
});

function page(status = "processing"): CapturePage {
  return { id: "page-16", capture_batch_id: "batch-16", capture_file_id: "file-16", source_index: 1,
    submission_id: "submission-16", submission_page_id: "submission-page-16", sequence_no: 1, rotation_degrees: 0,
    decoded_file_asset_id: "decoded-16", status, revision: 3, page_identity: {}, match_candidates: [] };
}

function detail(status = "processing"): CaptureBatchFixture {
  return {
    batch: { id: "batch-16", tenant_id: "tenant-16", exam_id: "exam-16", name: "扫描批次", source_type: "web_upload", status: "needs_review",
      revision: 2, operator_id: "teacher-16", file_count: 1, page_count: 1, submission_count: 1, normal_count: 0, review_count: 1, failed_count: 0, created_at: "2026-10-05T00:00:00Z" },
    has_processable_files: false, quality_counts: { all: 1, attention: 0, passed: 0, pending: 1 },
    files: [], pages: [page(status)],
  };
}

function summary(action = "confirm_registration"): ProcessingSummary {
  return { submission_id: "submission-16", total_pages: 1, ready_pages: 0, blocked_pages: 1, pending_pages: 0, can_complete: false,
    blockers: [{ page_id: "page-16", page_no: 1, registration_run_id: "run-16", stage: "registration", code: "needs_review", action }] };
}

function file(status = "uploaded"): CaptureFile {
  return { id: "file-16", capture_batch_id: "batch-16", file_asset_id: "asset-16", original_name: "答卷.pdf", content_type: "application/pdf",
    sha256: "hash-16", byte_size: 10, page_count: 1, status, created_at: "2026-10-05T00:00:00Z" };
}

const windowEnd = { has_more: false, next_cursor: "" };

describe("采集批次页条件展示与对齐回读", () => {
  let root: Root;
  let host: HTMLDivElement;
  const user: SessionUser = { id: "teacher-16", username: "teacher-16", displayName: "教师", name: "教师", role: "school_admin", roles: ["school_admin"],
    tenant: "tenant-16", school: "school-16", currentExam: "exam-16", permissions: [], publicComputer: false,
    organizationScope: { resolved: true, tenantWide: false, schoolIds: ["school-16"], gradeIds: [], classIds: [] } };
  const props = { user, examId: "exam-16", canManage: true };

  beforeEach(() => {
    vi.clearAllMocks();
    setBusinessCommandScope(user.tenant, user.id);
    mocks.createBatch.mockReset(); mocks.recoverBatch.mockReset(); mocks.override.mockReset();
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    mocks.detail = detail(); mocks.summaries = {}; mocks.matching = undefined; mocks.matchingLoading = false;
    mocks.batches = undefined; mocks.detailError = undefined; mocks.detailLoading = false;
    mocks.listLoading = false;
    mocks.uploading = false; mocks.uploadProps = undefined;
    mocks.collectionSummary = undefined;
    mocks.loadDetail.mockResolvedValue(undefined); mocks.confirm.mockResolvedValue({}); mocks.retry.mockResolvedValue({});
    mocks.readFiles.mockImplementation(async (_id, filter) => ({ ...windowEnd,
      files: (mocks.detail?.files ?? []).filter(item => !filter.scope || item.status === "failed"),
    }));
    mocks.readPages.mockImplementation(async (_id, filter) => ({ ...windowEnd,
      pages: (mocks.detail?.pages ?? []).filter(item => (!filter.page_id || filter.page_id === item.id)
        && (!filter.submission_id || filter.submission_id === item.submission_id)
        && (filter.scope !== "issues" || ["needs_review", "quality_rejected", "failed"].includes(item.status))),
    }));
    mocks.readSubmissions.mockImplementation(async (_id, filter) => ({ ...windowEnd,
      submissions: (mocks.detail?.pages ?? []).filter(item => item.status !== "deleted" && item.submission_id && (!filter.submission_id || filter.submission_id === item.submission_id))
        .map(item => ({ submission_id: item.submission_id, page_count: 1, ready_page_count: Number(item.status === "ready"),
          grouping_blocked: Boolean(item.page_identity.grouping_status && item.page_identity.grouping_status !== "complete") })),
    }));
    mocks.readGroups.mockResolvedValue({ ...windowEnd, groups: [] });
    mocks.readProcessing.mockImplementation(async id => mocks.summaries[id]);
    localStorage.clear();
    location.hash = "";
    host = document.createElement("div"); document.body.append(host); root = createRoot(host);
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    setBusinessCommandScope("", "");
    localStorage.clear();
    host.remove(); location.hash = "";
  });

  async function renderPage(canManage = true, examStatus = "collecting") {
    await act(async () => root.render(<CaptureBatchPage {...props} canManage={canManage} examStatus={examStatus} />));
  }
  async function click(label: string) {
    const button = [...host.querySelectorAll<HTMLButtonElement>("button")].find((item) => item.textContent === label);
    expect(button).toBeDefined();
    await act(async () => button!.click());
  }
  async function openTab(key: string) {
    await act(async () => host.querySelector<HTMLButtonElement>(`[data-tab-trigger="${key}"]`)!.click());
  }
  async function choosePages(pages = 2) {
    const selector = host.querySelector<HTMLSelectElement>('select[aria-label="每名学生答题卡页数"]');
    await act(async () => { selector!.value = String(pages); selector!.dispatchEvent(new Event("change", { bubbles: true })); });
  }

  const pendingKey = batchCreateCommandKey(user.tenant, user.id, props.examId);
  function savePending(id: string) {
    const value = JSON.stringify({ version: 1, payload: { name: "数学批次", source_type: "web_upload", idempotency_key: id } });
    localStorage.setItem(pendingKey, value);
    return value;
  }
  it("锁屏时卸载采集内容，解锁后旧恢复响应不能借新会话创建批次", async () => {
    const pending = savePending("first");
    let finish!: (reply: unknown) => void;
    mocks.recoverBatch.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    await renderPage(); await click("导入答卷"); await click("继续确认原操作");
    expect(mocks.recoverBatch).toHaveBeenCalledExactlyOnceWith(props.examId, "first");
    await act(async () => setBusinessCommandScope("", ""));
    expect(host.textContent).toBe("");
    await act(async () => setBusinessCommandScope(user.tenant, user.id));
    expect(host.textContent).toContain("导入答卷");
    await act(async () => finish({ command: { command_id: "first", status: "not_accepted" } }));
    expect(mocks.createBatch).not.toHaveBeenCalled();
    expect(localStorage.getItem(pendingKey)).toBe(pending);
    expect(mocks.success).not.toHaveBeenCalled();
  });

  it("转只读保留当前标签，恢复查询结束后不能创建批次", async () => {
    const pending = savePending("first");
    let finish!: (reply: unknown) => void;
    mocks.recoverBatch.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    await renderPage(); await openTab("matching");
    await click("导入答卷"); await click("继续确认原操作");
    expect(mocks.recoverBatch).toHaveBeenCalledExactlyOnceWith(props.examId, "first");
    await renderPage(false);
    await act(async () => finish({ command: { command_id: "first", status: "not_accepted" } }));
    expect(host.querySelector('[data-tab-trigger="matching"]')?.getAttribute("aria-selected")).toBe("true");
    expect(mocks.createBatch).not.toHaveBeenCalled();
    expect(localStorage.getItem(pendingKey)).toBe(pending);
  });

  it("其他窗口已替换待恢复命令时，旧回执不能删除新记录或改选批次", async () => {
    savePending("first");
    let finish!: (reply: unknown) => void;
    mocks.recoverBatch.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    await renderPage(); await click("导入答卷"); await click("继续确认原操作");
    const next = savePending("second");
    await act(async () => finish({ command: { command_id: "first", status: "succeeded", batch: detail().batch } }));
    expect(localStorage.getItem(pendingKey)).toBe(next);
    expect(mocks.setSelectedId).not.toHaveBeenCalled();
    expect(mocks.createBatch).not.toHaveBeenCalled();
  });

  it("恢复未受理的命令只提交一次，使用原幂等键并清理已确认记录", async () => {
    savePending("first");
    mocks.recoverBatch.mockResolvedValueOnce({ command: { command_id: "first", status: "not_accepted" } });
    mocks.createBatch.mockResolvedValueOnce({ batch: detail().batch });
    await renderPage(); await click("导入答卷"); await click("继续确认原操作");
    expect(mocks.createBatch).toHaveBeenCalledExactlyOnceWith(props.examId, expect.objectContaining({ idempotency_key: "first" }));
    expect(localStorage.getItem(pendingKey)).toBeNull();
    expect(mocks.setSelectedId).toHaveBeenCalledWith("batch-16");
  });

  it("前一页放行回执不能关闭新打开的质量确认或清除原因", async () => {
    let controller!: ReturnType<typeof useCaptureBatchPage>;
    function Probe() { controller = useCaptureBatchPage(props); return null; }
    let finish!: (reply: unknown) => void;
    mocks.override.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    const first = { capture_batch_id: "batch-16", submission_page_id: "first" } as CapturePage;
    const next = { ...first, submission_page_id: "next" };
    await act(async () => root.render(<Probe />));
    await act(async () => { controller.setQualityOverridePage(first); controller.setQualityOverrideReason("首张答卷清晰可读"); });
    let saving!: Promise<void>;
    await act(async () => { saving = controller.confirmQualityOverride(); });
    expect(mocks.override).toHaveBeenCalledExactlyOnceWith("first", "首张答卷清晰可读");
    await act(async () => { controller.setQualityOverridePage(next); controller.setQualityOverrideReason("另一份确认理由"); });
    await act(async () => { finish({ registration_runs: [] }); await saving; });
    expect(controller.qualityOverridePage).toBe(next);
    expect(controller.qualityOverrideReason).toBe("另一份确认理由");
    expect(mocks.success).not.toHaveBeenCalled();
  });

  it("先显式选择学生页数，再将 antd 的整次选择只提交一次", async () => {
    await renderPage();
    const importButton = () => [...host.querySelectorAll("button")].find(button => button.textContent === "导入文件");
    expect(importButton()?.disabled).toBe(true);
    expect(mocks.uploadProps?.disabled).toBe(true);
    await choosePages();
    expect(importButton()?.disabled).toBe(false);
    const files = [new File(["front"], "front.png"), new File(["back"], "back.png")] as Parameters<NonNullable<UploadProps["beforeUpload"]>>[1];
    await act(async () => { for (const current of files) await mocks.uploadProps!.beforeUpload!(current, files); });
    expect(mocks.upload).not.toHaveBeenCalled();
    expect(host.textContent).toContain("第 1 份答卷，第 2 页");
    await click("确认导入并处理");
    expect(mocks.upload).toHaveBeenCalledExactlyOnceWith(files, 2);
    expect(host.textContent).toContain("每人2页，按学生连续排列；每次须选择完整答卷。");
    const groupingHelp = host.querySelector('[aria-label="页序与分组规则"]');
    expect(groupingHelp?.closest("details")).toBeNull();
    expect(groupingHelp?.textContent).toContain("不能跨两次选择补页");
  });

  it("上传期间冻结页数、批次选择和处理操作", async () => {
    await renderPage(); await choosePages();
    mocks.uploading = true; await renderPage();
    expect(host.querySelector<HTMLSelectElement>('select[aria-label="每名学生答题卡页数"]')?.disabled).toBe(true);
    expect(host.querySelector<HTMLButtonElement>(".capture-batch-row")?.disabled).toBe(true);
    expect(mocks.uploadProps?.disabled).toBe(true);
  });

  it("全场核对并入顶部同级标签，定位和上传仍可切回批次处理", async () => {
    await renderPage();
    const workspace = host.querySelector(".capture-records")!;
    const records = () => host.querySelector<HTMLElement>("#capture-processing-records")!;
    const roster = workspace.querySelector('[aria-label="本场学生答卷核对"]')!;
    expect(host.querySelector(".member-management-heading")).toBeNull();
    expect(workspace.querySelector(".capture-records-heading")?.textContent).toContain("导入答卷");
    expect(workspace.contains(records())).toBe(true);
    expect(roster.closest('[data-tab="students"]')).not.toBeNull();
    const navigation = workspace.querySelector('[role="tablist"]')!;
    expect(navigation.compareDocumentPosition(workspace.querySelector(".capture-batch-layout")!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    await click("全场学生核对");
    expect(workspace.querySelector('[role="tab"][aria-selected="true"]')?.textContent).toBe("全场学生核对");
    expect(records().hidden).toBe(false);
    expect(host.querySelector('[aria-controls="capture-processing-records"]')).toBeNull();
    mocks.getBatch.mockResolvedValue(detail());
    const collection = mocks.collectionProps.mock.lastCall![0] as { onLocate: (target: object) => void };
    await act(async () => collection.onLocate({ batchId: "batch-16", submissionId: "submission-16", tab: "matching" }));
    expect(records().hidden).toBe(false);
    mocks.uploading = true;
    await renderPage();
    expect(records().hidden).toBe(false);
  });

  it("阅卷阶段只开放补传批次写入，原批次保留查阅", async () => {
    await renderPage(true, "grading");
    await choosePages();
    expect([...host.querySelectorAll("button")].find(button => button.textContent === "补传答卷")?.disabled).toBe(false);
    expect(mocks.uploadProps?.disabled).toBe(true);
    mocks.detail!.batch.purpose = "supplement";
    await renderPage(true, "grading");
    expect(mocks.uploadProps?.disabled).toBe(false);
  });

  it("阅卷尚未结束导入时允许修复旧未完成批次，结束后旧批次不能重开", async () => {
    mocks.collectionSummary = { exam_id: "exam-16", exam_status: "grading", closed: false, pages_per_student: 2 } as CaptureCollectionSummary;
    await renderPage(true, "grading");
    expect(mocks.uploadProps?.disabled).toBe(false);
    mocks.detail!.batch.status = "completed";
    await renderPage(true, "grading");
    expect([...host.querySelectorAll("button")].some(button => button.textContent === "重开批次")).toBe(false);
    mocks.detail!.batch.purpose = "supplement";
    mocks.collectionSummary.closed = true;
    await renderPage(true, "grading");
    expect([...host.querySelectorAll("button")].some(button => button.textContent === "重开批次")).toBe(false);
  });

  it("已完成的收集批次在匹配区提供原因和显式重开入口，仍要求填写重开原因", async () => {
    mocks.detail!.batch.status = "completed";
    mocks.collectionSummary = { exam_id: "exam-16", exam_status: "collecting", closed: false } as CaptureCollectionSummary;
    mocks.matching = { exam_id: "exam-16", batch_id: "batch-16", candidates: [], submissions: [] };
    await renderPage();
    await openTab("matching");
    let matching = mocks.matchingProps.mock.lastCall![0];
    expect(matching.canManage).toBe(false);
    expect(matching.readOnlyReason).toContain("本批次已完成");
    expect(matching.onReopen).toBeTypeOf("function");
    await act(async () => matching.onReopen());
    expect([...host.querySelectorAll<HTMLButtonElement>("button")].find(button => button.textContent === "确认重开")?.disabled).toBe(true);
    expect(mocks.reopen).not.toHaveBeenCalled();
    mocks.collectionSummary.closed = true;
    await renderPage();
    matching = mocks.matchingProps.mock.lastCall![0];
    expect(matching.readOnlyReason).toContain("本场导入已结束");
    expect(matching.onReopen).toBeUndefined();
    mocks.collectionSummary = undefined;
    await renderPage(true, "published");
    matching = mocks.matchingProps.mock.lastCall![0];
    expect(matching.readOnlyReason).toContain("考试已定稿、发布或归档");
    expect(matching.onReopen).toBeUndefined();
  });

  it("模板页数晚到时补默认值，刷新保留用户选择，换场次不带旧页数", async () => {
    await renderPage();
    expect(host.querySelector<HTMLSelectElement>('select[aria-label="每名学生答题卡页数"]')?.value).toBe("");
    mocks.collectionSummary = { exam_id: "exam-16", exam_status: "collecting", closed: false, pages_per_student: 2 } as CaptureCollectionSummary;
    await renderPage();
    expect(host.querySelector<HTMLSelectElement>('select[aria-label="每名学生答题卡页数"]')?.value).toBe("2");
    await choosePages(3);
    mocks.collectionSummary = { ...mocks.collectionSummary, pages_per_student: 4 };
    await renderPage();
    expect(host.querySelector<HTMLSelectElement>('select[aria-label="每名学生答题卡页数"]')?.value).toBe("3");
    mocks.collectionSummary = undefined;
    await act(async () => root.render(<CaptureBatchPage {...props} examId="other-exam" />));
    expect(host.querySelector<HTMLSelectElement>('select[aria-label="每名学生答题卡页数"]')?.value).toBe("");
  });

  it.each(["file_failed", "upload_group_duplicate"])("%s 替代答卷完整登记后才绑定新组，重复组持续提示完整答卷边界", async code => {
    mocks.getBatch.mockResolvedValue(detail());
    mocks.exclude.mockResolvedValue({});
    await renderPage();
    const collection = mocks.collectionProps.mock.lastCall![0] as { onReplace: (issue: object, reason: string) => Promise<void> };
    await act(async () => collection.onReplace({ id: "old", kind: "file", code, name: "旧选择.pdf", batch_id: "batch-16", file_id: "old-file" }, "重新导出完整答卷"));
    await choosePages();
    if (code === "upload_group_duplicate") {
      expect(host.textContent).toContain("尚未成功导入的完整答卷，不能只补单页");
      expect(host.textContent).toContain("此前成功组的答卷不要再次选择");
    } else expect(host.textContent).toContain("原选择的全部文件及其答卷将退出有效输入");
    const files = [new File(["front"], "front.png"), new File(["back"], "back.png")] as Parameters<NonNullable<UploadProps["beforeUpload"]>>[1];
    await act(async () => { await mocks.uploadProps!.beforeUpload!(files[0], files); });
    expect(mocks.exclude).not.toHaveBeenCalled();
    await click("确认导入并处理");
    const onRegistered = mocks.upload.mock.lastCall![2] as (ids: string[]) => Promise<void>;
    await act(async () => onRegistered(["new-first", "new-second"]));
    expect(mocks.exclude).toHaveBeenCalledExactlyOnceWith("old-file", "重新导出完整答卷", "new-first");
  });

  it.each(["waiting_files", "incomplete_pages", "identity_conflict"])("分组 %s 阻止答卷进入后续页面处理", async status => {
    mocks.detail!.pages[0].page_identity = { grouping_status: status };
    // 组横跨多个文件分页。诊断使用服务端的组总数，当前文件页没有这些行。
    mocks.readGroups.mockResolvedValue({ ...windowEnd, groups: [{ upload_group_id: "group-16", expected_file_count: 41,
      registered_file_count: 41, decoded_page_count: 41, pages_per_student: 2, failed_file_count: 0, duplicate_file_count: 0,
      [status]: true }] });
    await renderPage();
    expect(host.textContent).not.toContain("文件尚未上传齐全");
    if (status === "incomplete_pages") expect(host.textContent).toContain("缺少 1 页");
    if (status === "identity_conflict") expect(host.textContent).toContain("学生身份冲突");
    await openTab("processing");
    const processButton = [...host.querySelectorAll("button")].find(button => button.textContent === "等待答卷完整分组");
    expect(processButton?.disabled).toBe(true);
  });

  it.each([
    [false, "首次读取失败", true, "error"],
    [false, undefined, false, "loading"],
    [false, undefined, true, "loading"],
    [true, undefined, true, "loading"],
    [true, "后台刷新失败", true, "loading"],
    [true, "后台刷新失败", false, "warning"],
    [true, undefined, false, "ready"],
  ] as const)("详情存在=%s、错误=%s、读取=%s 保留 %s 展示优先级", async (hasDetail, error, loading, mode) => {
    const current = detail();
    // 列表存在不代表详情已读到，首次失败也必须进入工作区的错误分支。
    mocks.batches = [current.batch]; mocks.detail = hasDetail ? current : undefined;
    mocks.detailError = error; mocks.detailLoading = loading;
    await renderPage();
    const workspace = host.querySelector('[data-tab="files"] .capture-batch-workspace')!;
    expect(workspace.querySelector('[data-error="true"]') !== null).toBe(mode === "error");
    expect(workspace.querySelector('[data-loading="true"]') !== null).toBe(mode === "loading");
    expect(workspace.querySelector(".capture-batch-header") !== null).toBe(mode === "ready" || mode === "warning");
    expect(host.querySelector('[role="tab"]') !== null).toBe(true);
    expect(host.querySelector('[data-tab="students"] [aria-label="本场学生答卷核对"]')).not.toBeNull();
    if (mode === "warning") {
      expect(workspace.textContent).toContain("后台刷新失败");
      expect([...workspace.querySelectorAll("button")].find(button => button.textContent === "导入文件")?.disabled).toBe(true);
    }
  });

  it.each([false, true])("有旧详情=%s 时重试当前批次的摘要", async (hasDetail) => {
    const current = detail(); mocks.batches = [current.batch]; mocks.detail = hasDetail ? current : undefined; mocks.detailError = "读取失败";
    await renderPage(); mocks.loadDetail.mockClear();
    await click(hasDetail ? "重试读取批次" : "重试");
    expect(mocks.loadDetail).toHaveBeenCalledTimes(1);
    expect(mocks.loadDetail).toHaveBeenCalledWith("batch-16", hasDetail);
  });

  it.each([
    ["ready", true, true, false],
    ["ready", false, false, false],
    ["completed", true, false, true],
    ["completed", false, false, false],
    ["cancelled", true, false, false],
    ["needs_review", true, true, false],
  ] as const)("批次 %s、管理权限 %s 保留写入/重开边界并移除逐批结束入口", async (status, canManage, writable, showReopen) => {
    mocks.detail!.batch.status = status; mocks.detail!.has_processable_files = true;
    await renderPage(canManage);
    if (writable) await choosePages();
    const findButton = (label: string) => [...host.querySelectorAll("button")].find(button => button.textContent === label);
    expect(findButton("导入文件")?.disabled).toBe(!writable);
    expect(findButton("开始处理")?.disabled).toBe(!writable);
    expect(findButton("完成批次")).toBeUndefined();
    if (status === "ready") expect(host.textContent).toContain("本批处理完成");
    expect(findButton("重开批次") !== undefined).toBe(showReopen);
  });

  it.each([["uploaded", "开始处理"], ["failed", "处理待办文件"]] as const)("%s 文件保留处理按钮文案 %s", async (status, label) => {
    mocks.detail!.has_processable_files = true;
    mocks.detail!.batch.failed_count = Number(status === "failed");
    await renderPage();
    expect([...host.querySelectorAll("button")].find(button => button.textContent === label)?.disabled).toBe(false);
  });

  it.each([
    ["ready", true, "已完成版面对齐与题目切分"],
    ["processing", true, "已完成 0 页 · 需人工处理 1 页 · 处理中 0 页"],
    ["processing", false, "等待版面对齐或人工确认"],
  ] as const)("%s 页面和汇总 %s 保留处理文字优先级", async (status, withSummary, label) => {
    mocks.detail = detail(status);
    if (withSummary) mocks.summaries = { "submission-16": summary() };
    await renderPage();
    expect(host.querySelector('[data-tab="files"] [data-page-size="none"]')).not.toBeNull();
    await openTab("processing");
    expect(mocks.readProcessing).not.toHaveBeenCalled();
    if (withSummary) await click("查看处理详情");
    expect(host.querySelector(".capture-processing-row span")?.textContent).toBe(`1 页 · ${label}`);
  });

  it("匹配读取优先于旧队列，成功后保留原对象和回调，缺失时显示空状态", async () => {
    const queue: MatchingQueue = { batch_id: "batch-16", exam_id: "exam-16", submissions: [], candidates: [] };
    mocks.matching = queue; mocks.matchingLoading = true;
    await renderPage();
    await openTab("matching");
    expect(host.querySelector('[data-tab="matching"] .capture-tab-content')?.textContent).toBe("正在加载匹配答卷");
    expect(mocks.matchingProps).not.toHaveBeenCalled();
    mocks.matchingLoading = false;
    await renderPage(false);
    const matchingProps = mocks.matchingProps.mock.calls[0][0];
    expect(matchingProps.queue).toBe(queue);
    expect(matchingProps.canManage).toBe(false);
    expect(matchingProps.onConfirmStudent).toBe(mocks.matchStudent);
    expect(matchingProps.onConfirmPage).toBe(mocks.matchPage);
    mocks.matching = undefined;
    await renderPage();
    expect(host.querySelector('[data-tab="matching"] .capture-tab-content')?.textContent).toBe("暂无匹配数据");
  });

  it.each([
    ["confirm_registration", "确认第 1 页对齐", "版面对齐已确认"],
    ["retry_registration", "重试第 1 页对齐", "已重新排队对齐"],
  ] as const)("%s 成功后都回读当前批次再提示", async (action, label, successText) => {
    mocks.summaries = { "submission-16": summary(action) };
    await renderPage();
    await openTab("processing");
    await click("查看处理详情");
    expect(mocks.readProcessing).toHaveBeenCalledExactlyOnceWith("submission-16", expect.any(AbortSignal));
    mocks.loadDetail.mockClear();
    await click(label);
    if (action === "confirm_registration") {
      expect(mocks.confirm).toHaveBeenCalledWith("run-16", "人工核对版面对齐边界与题目区域正确");
      expect(mocks.retry).not.toHaveBeenCalled();
      expect(mocks.confirm.mock.invocationCallOrder[0]).toBeLessThan(mocks.loadDetail.mock.invocationCallOrder[0]);
    } else {
      expect(mocks.retry).toHaveBeenCalledWith("run-16");
      expect(mocks.confirm).not.toHaveBeenCalled();
      expect(mocks.retry.mock.invocationCallOrder[0]).toBeLessThan(mocks.loadDetail.mock.invocationCallOrder[0]);
    }
    expect(mocks.loadDetail).toHaveBeenCalledWith("batch-16", true);
    expect(mocks.success).toHaveBeenCalledWith(successText);
    expect(mocks.loadDetail.mock.invocationCallOrder[0]).toBeLessThan(mocks.success.mock.invocationCallOrder[0]);
  });

  it("对齐操作失败时保留原错误提示，不回读或显示成功", async () => {
    mocks.summaries = { "submission-16": summary() }; mocks.confirm.mockRejectedValue(new Error("对齐确认失败"));
    await renderPage(); await openTab("processing"); await click("查看处理详情"); mocks.loadDetail.mockClear();
    await click("确认第 1 页对齐");
    expect(mocks.error).toHaveBeenCalledWith("对齐确认失败");
    expect(mocks.loadDetail).not.toHaveBeenCalled();
    expect(mocks.success).not.toHaveBeenCalled();
  });

  it("无问题保持空状态，失败文件仍可跳回文件页并提示原修复流程", async () => {
    await renderPage();
    await openTab("issues");
    expect(host.querySelector('[data-tab="issues"] .capture-tab-content')?.textContent).toBe("当前没有需要人工处理的页面");
    mocks.detail!.batch.failed_count = 1;
    mocks.detail!.files = [{ ...file("failed"), original_name: "待修复.pdf" }];
    await click("刷新");
    expect(host.querySelector(".capture-file-issue")?.textContent).toContain("待修复.pdf");
    await click("上传修复文件");
    expect(mocks.info).toHaveBeenCalledWith("请按学生页序一次选择完整答卷重新导入；新选择独立分组，系统会保留原失败记录");
  });

  it("整组退出后保留删除页查阅，但不再显示对应答卷的处理待办", async () => {
    mocks.detail!.pages[0].status = "deleted";
    await renderPage();
    expect(mocks.readPages).toHaveBeenCalledWith("batch-16", expect.objectContaining({ scope: "all" }), expect.any(AbortSignal));
    await openTab("processing");
    expect(host.querySelector(".capture-processing-row")).toBeNull();
    expect(host.querySelector('[data-tab="processing"]')?.textContent).toContain("当前没有答卷可处理");
  });

  it("名册定位读取分页外的真实批次，保留明确答卷对象", async () => {
    location.hash = "#/exams/exam-16/capture?submission=outside-submission&tab=image-quality";
    mocks.targets.mockResolvedValue({ targets: [{ batch_id: "outside-batch", submission_id: "outside-submission", candidate_no: "A012" }] });
    mocks.getBatch.mockResolvedValue({ ...detail(), batch: { ...detail().batch, id: "outside-batch", name: "后续扫描批次" } });
    mocks.matching = { batch_id: "batch-16", exam_id: "exam-16", submissions: [], candidates: [] };
    await renderPage();
    expect(mocks.targets).toHaveBeenCalledWith("exam-16", "outside-submission", "");
    expect(mocks.getBatch).toHaveBeenCalledWith("outside-batch");
    expect(mocks.mergeBatches).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: "outside-batch", exam_id: "exam-16" }));
    expect(mocks.setSelectedId).toHaveBeenCalledWith("outside-batch");
    expect(mocks.matchingProps).not.toHaveBeenCalled();
  });

  it("文件、异常与答卷切换只读取当前标签的窗口，翻页使用各自游标", async () => {
    mocks.readFiles.mockImplementation(async (_id, filter) => filter.cursor || filter.scope
      ? { ...windowEnd, files: [file()] }
      : { has_more: true, next_cursor: "files-next", files: [file()] });
    await renderPage();
    expect(mocks.readFiles).toHaveBeenCalledExactlyOnceWith("batch-16", expect.objectContaining({ limit: 20, cursor: "" }), expect.any(AbortSignal));
    expect(mocks.readPages).toHaveBeenCalledExactlyOnceWith("batch-16", expect.objectContaining({ limit: 20, scope: "all", order: "sequence" }), expect.any(AbortSignal));
    expect(mocks.readSubmissions).not.toHaveBeenCalled();
    expect(mocks.readProcessing).not.toHaveBeenCalled();
    expect(mocks.loadMatching).not.toHaveBeenCalled();
    await act(async () => host.querySelector<HTMLButtonElement>('[aria-label="文件下一页"]')!.click());
    expect(mocks.readFiles).toHaveBeenLastCalledWith("batch-16", expect.objectContaining({ cursor: "files-next" }), expect.any(AbortSignal));
    expect(mocks.readPages).toHaveBeenCalledTimes(1);
    await openTab("issues");
    expect(mocks.readFiles).toHaveBeenLastCalledWith("batch-16", expect.objectContaining({ scope: "failed", cursor: "" }), expect.any(AbortSignal));
    expect(mocks.readPages).toHaveBeenLastCalledWith("batch-16", expect.objectContaining({ scope: "issues", cursor: "" }), expect.any(AbortSignal));
    const pageReads = mocks.readPages.mock.calls.length;
    await openTab("processing");
    expect(mocks.readSubmissions).toHaveBeenCalledExactlyOnceWith("batch-16", expect.objectContaining({ limit: 20 }), expect.any(AbortSignal));
    expect(mocks.readPages).toHaveBeenCalledTimes(pageReads);
    expect(mocks.readProcessing).not.toHaveBeenCalled();
  });

  it("图像质检深链可直接读分页外的指定页，切回整批后按全批筛选", async () => {
    const target = { ...page("quality_rejected"), id: "outside-page", sequence_no: 83 };
    location.hash = "#/exams/exam-16/capture?batch=batch-16&submission=submission-16&page=outside-page&tab=image-quality";
    mocks.getBatch.mockResolvedValue(detail());
    mocks.detail!.quality_counts = { all: 100, attention: 2, passed: 80, pending: 18 };
    mocks.readPages.mockImplementation(async (_id, filter) => ({ ...windowEnd, pages: filter.page_id === target.id ? [target] : [] }));
    await renderPage();
    expect(mocks.readPages).toHaveBeenCalledExactlyOnceWith("batch-16", expect.objectContaining({ scope: "quality", quality: "all", page_id: "outside-page", submission_id: "submission-16" }), expect.any(AbortSignal));
    expect(mocks.qualityProps).toHaveBeenLastCalledWith(expect.objectContaining({ pages: [target], counts: mocks.detail!.quality_counts }));
    await click("查看整批");
    await act(async () => mocks.qualityProps.mock.lastCall![0].onFilterChange("attention"));
    expect(mocks.readPages).toHaveBeenLastCalledWith("batch-16", expect.objectContaining({ scope: "quality", quality: "attention", page_id: "", submission_id: "", cursor: "" }), expect.any(AbortSignal));
    expect(mocks.readFiles).not.toHaveBeenCalled();
    expect(mocks.readSubmissions).not.toHaveBeenCalled();
  });

  it("深链完成后刷新列表不重新选择原批次", async () => {
    mocks.listLoading = false;
    location.hash = "#/exams/exam-16/capture?batch=outside-batch";
    mocks.getBatch.mockResolvedValue({ ...detail(), batch: { ...detail().batch, id: "outside-batch" } });
    await renderPage();
    expect(mocks.getBatch).toHaveBeenCalledTimes(1);
    mocks.setSelectedId.mockClear();
    mocks.listLoading = true; await renderPage();
    mocks.listLoading = false; await renderPage();
    expect(mocks.getBatch).toHaveBeenCalledTimes(1);
    expect(mocks.setSelectedId).not.toHaveBeenCalled();
  });

  it("同一学生有两份采集答卷时先锁操作并明确选择，不能自动选第一份", async () => {
    location.hash = "#/exams/exam-16/capture?student=student-16";
    mocks.targets.mockResolvedValue({ targets: [{ batch_id: "batch-a", submission_id: "sub-a", candidate_no: "A012" }, { batch_id: "batch-b", submission_id: "sub-b", candidate_no: "A012" }] });
    mocks.getBatch.mockImplementation(async (id: string) => ({ ...detail(), batch: { ...detail().batch, id, name: id === "batch-a" ? "原扫描" : "补扫" } }));
    await renderPage();
    expect(mocks.setSelectedId).not.toHaveBeenCalledWith("batch-a");
    expect(host.textContent).toContain("定位到 2 份采集答卷");
    expect([...host.querySelectorAll("button")].find(button => button.textContent === "导入文件")?.disabled).toBe(true);
    const selector = host.querySelector<HTMLSelectElement>('select[aria-label="选择名册对应采集答卷"]');
    expect(selector?.textContent).toContain("补扫 · 考号 A012 · 答卷 2");
    await act(async () => { selector!.value = "batch-b:sub-b"; selector!.dispatchEvent(new Event("change", { bubbles: true })); });
    expect(mocks.setSelectedId).toHaveBeenLastCalledWith("batch-b");
  });

  it("跨考试定位材料被拒绝并显示内联重试", async () => {
    location.hash = "#/exams/exam-16/capture?batch=foreign-batch";
    mocks.getBatch.mockResolvedValue({ ...detail(), batch: { ...detail().batch, exam_id: "foreign-exam" } });
    await renderPage();
    expect(host.textContent).toContain("答卷不属于当前考试");
    expect(mocks.mergeBatches).not.toHaveBeenCalled();
    expect(mocks.setSelectedId).not.toHaveBeenCalledWith("foreign-batch");
    expect([...host.querySelectorAll("button")].find(button => button.textContent === "重试定位")).toBeDefined();
  });
});
