// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useExamCaptureContext } from "./useExamCaptureContext";

const api = vi.hoisted(() => ({
  listCaptureBatches: vi.fn(), listExams: vi.fn(), getCaptureBatchProgress: vi.fn(),
  listCaptureBatchSubmissions: vi.fn(), listCaptureBatchFiles: vi.fn(), getCaptureScanContext: vi.fn()
}));
vi.mock("../../api/exams", () => api);
function submissions(ids: string[], cursor = "") {
  return { submissions: ids.map(id => ({ submission_id: id, page_count: 1 })), has_more: Boolean(cursor), next_cursor: cursor };
}
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => { resolve = done; });
  return { promise, resolve };
}

describe("exam capture context controller", () => {
  let root: Root;
  let container: HTMLDivElement;
  let current: ReturnType<typeof useExamCaptureContext>;
  beforeEach(() => {
    vi.resetAllMocks();
    api.getCaptureBatchProgress.mockImplementation((_client, id) => Promise.resolve({ batch: { id, exam_id: "exam-a", submission_count: 0 }, has_pending_files: false }));
    api.listCaptureBatchSubmissions.mockResolvedValue(submissions([]));
    api.getCaptureScanContext.mockImplementation((_client, id: string) => Promise.resolve({ batch: { id, exam_id: "exam-a" }, exam: { id: "exam-a", name: "英语月考" }, template_status: "missing" }));
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });
  afterEach(async () => {
    await act(async () => { root.unmount(); });
    container.remove();
    vi.useRealTimers();
  });
  async function mount() {
    // 同一次挂载保持依赖引用稳定，避免夹具每次渲染重新触发批次加载 effect。
    const client = {} as never;
    const logEvent = vi.fn().mockResolvedValue(undefined);
    function Probe() {
      current = useExamCaptureContext({
        client, token: "token", durableScopeKey: "test-session", workspace: "scan", logEvent
      });
      return null;
    }
    await act(async () => { root.render(<Probe />); });
  }

  it("ignores a previous exam's late batch response", async () => {
    const old = deferred<{ batches: Array<{ id: string; exam_id: string; status: string }> }>();
    api.listCaptureBatches.mockImplementation((_client, examId: string) =>
      examId === "exam-a" ? old.promise : Promise.resolve({
        batches: [{ id: "batch-b", exam_id: "exam-b", status: "open" }]
      }));
    await mount();
    await act(async () => { current.setSelectedExamId("exam-a"); });
    await act(async () => { current.setSelectedExamId("exam-b"); });
    expect(current.captureBatchId).toBe("batch-b");
    await act(async () => {
      old.resolve({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "open" }] });
    });
    expect(current.captureBatchId).toBe("batch-b");
    expect(current.captureBatches.map((batch) => batch.id)).toEqual(["batch-b"]);
  });

  it("invalidates an old batch request when exam selection is cleared", async () => {
    const old = deferred<{ batches: Array<{ id: string; status: string }> }>();
    api.listCaptureBatches.mockReturnValueOnce(old.promise);
    await mount();
    await act(async () => { current.setSelectedExamId("exam-a"); });
    await act(async () => { current.setSelectedExamId(""); });
    await act(async () => { old.resolve({ batches: [{ id: "batch-a", status: "open" }] }); });
    expect(current.captureBatches).toEqual([]);
    expect(current.captureBatchId).toBe("");
  });

  it("selects a checkable answer only from the real batch page association", async () => {
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "uploading" }] });
    api.getCaptureBatchProgress.mockResolvedValue({ batch: { id: "batch-a", exam_id: "exam-a", status: "processing", submission_count: 1 }, has_pending_files: false });
    api.listCaptureBatchSubmissions.mockResolvedValue(submissions(["real-answer"]));
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    await act(async () => { await current.handleRefreshProcessing(); });
    expect(current.scanSubmissionId).toBe("real-answer");
    expect(api.getCaptureBatchProgress).toHaveBeenCalledWith(expect.anything(), "batch-a");
    api.getCaptureBatchProgress.mockResolvedValue({ batch: { id: "batch-a", exam_id: "wrong-exam", submission_count: 1 }, has_pending_files: false });
    api.listCaptureBatchSubmissions.mockResolvedValue(submissions(["wrong-answer"]));
    await act(async () => { await current.handleRefreshProcessing(); });
    expect(current.scanSubmissionId).toBe(""); expect(current.processingDetail).toBeNull(); expect(current.processingError).toContain("不一致");
  });
  it("refreshes uploaded context, waits for real page association and ignores completions from another batch", async () => {
    vi.useFakeTimers();
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "uploading" }] });
    api.getCaptureBatchProgress.mockResolvedValue({ batch: { id: "batch-a", exam_id: "exam-a", status: "uploading", submission_count: 0 }, has_pending_files: true });
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    api.getCaptureBatchProgress.mockClear(); api.getCaptureScanContext.mockClear();
    await act(async () => current.handleUploadCompleted({ examId: "exam-a", captureBatchId: "other-batch" }));
    expect(api.getCaptureBatchProgress).not.toHaveBeenCalled();
    await act(async () => current.handleUploadCompleted({ examId: "exam-a", captureBatchId: "batch-a" }));
    expect(api.getCaptureBatchProgress).toHaveBeenCalledOnce(); expect(api.getCaptureScanContext).toHaveBeenCalledOnce(); expect(current.scanSubmissionId).toBe("");
    expect(api.listCaptureBatchSubmissions).not.toHaveBeenCalled();
    api.getCaptureBatchProgress.mockResolvedValue({ batch: { id: "batch-a", exam_id: "exam-a", submission_count: 1 }, has_pending_files: false });
    api.listCaptureBatchSubmissions.mockResolvedValue(submissions(["real-answer"]));
    await act(async () => vi.advanceTimersByTimeAsync(2000));
    expect(current.scanSubmissionId).toBe("real-answer"); expect(current.processingPending).toBe(false);
    const count = api.getCaptureBatchProgress.mock.calls.length; await act(async () => vi.advanceTimersByTimeAsync(6000));
    expect(api.getCaptureBatchProgress).toHaveBeenCalledTimes(count);
    expect(api.listCaptureBatchFiles).not.toHaveBeenCalled();
  });

  it("clears the previous answer immediately when another batch or exam is selected", async () => {
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "uploading" }, { id: "batch-b", exam_id: "exam-a", status: "uploading" }] });
    api.getCaptureBatchProgress.mockResolvedValue({ batch: { id: "batch-a", exam_id: "exam-a", submission_count: 1 }, has_pending_files: false });
    api.listCaptureBatchSubmissions.mockResolvedValue(submissions(["answer-a"]));
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    await act(async () => { await current.handleRefreshProcessing(); });
    expect(current.linkedSubmissionIds).toEqual(["answer-a"]);
    await act(async () => current.setCaptureBatchId("batch-b"));
    expect(current.scanSubmissionId).toBe(""); expect(current.linkedSubmissionIds).toEqual([]); expect(current.processingDetail).toBeNull();
    await act(async () => current.setSelectedExamId("exam-b"));
    expect(current.scanSubmissionId).toBe(""); expect(current.linkedSubmissionIds).toEqual([]);
  });

  it("pages linked answers and rechecks a manually selected answer outside the first page", async () => {
    const first = "30000000-0000-4000-8000-000000000001";
    const second = "30000000-0000-4000-8000-000000000002";
    const typed = "30000000-0000-4000-8000-00000000000a";
    const foreign = "30000000-0000-4000-8000-00000000000b";
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "completed" }] });
    api.getCaptureBatchProgress.mockResolvedValue({ batch: { id: "batch-a", exam_id: "exam-a", submission_count: 3 }, has_pending_files: false });
    api.listCaptureBatchSubmissions.mockImplementation((_client, _batch, filter = {}) => {
      if (filter.cursor === "next") return Promise.resolve(submissions([second, typed]));
      if (filter.submissionId) return Promise.resolve(submissions(filter.submissionId === typed ? [typed] : []));
      return Promise.resolve(submissions([first], "next"));
    });
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    expect(current.linkedSubmissionIds).toEqual([first]); expect(current.hasMoreSubmissions).toBe(true);
    await act(async () => current.setScanSubmissionId(typed.toUpperCase()));
    await act(async () => current.handleCheckTypedSubmission());
    expect(current.scanSubmissionId).toBe(typed); expect(current.linkedSubmissionIds).toEqual([first, typed]);
    await act(async () => current.handleCheckTypedSubmission());
    expect(current.linkedSubmissionIds).toContain(typed);
    await act(async () => current.handleLoadMoreSubmissions());
    expect(current.linkedSubmissionIds).toEqual([first, second, typed]); expect(current.hasMoreSubmissions).toBe(false);
    await act(async () => current.handleRefreshProcessing());
    expect(current.scanSubmissionId).toBe(typed);
    expect(api.listCaptureBatchSubmissions).toHaveBeenLastCalledWith(expect.anything(), "batch-a", { submissionId: typed });
    await act(async () => current.setScanSubmissionId(foreign));
    await act(async () => current.handleCheckTypedSubmission());
    expect(current.submissionLookupError).toContain("尚未关联"); expect(current.linkedSubmissionIds).not.toContain(foreign);
  });

  it("reads files only on request and discards a late file page after changing batches", async () => {
    const batches = ["a", "b"].map(id => ({ id, exam_id: "exam-a", status: "completed" }));
    api.listCaptureBatches.mockResolvedValue({ batches });
    api.listCaptureBatchFiles.mockResolvedValueOnce({ files: [{ id: "original-a" }], next_cursor: "next", has_more: true });
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    expect(api.listCaptureBatchFiles).not.toHaveBeenCalled();
    await act(async () => current.handleLoadProcessingFiles());
    expect(current.processingFiles).toEqual([{ id: "original-a" }]); expect(current.hasMoreProcessingFiles).toBe(true);
    const later = deferred<unknown>();
    api.listCaptureBatchFiles.mockReturnValueOnce(later.promise);
    let pending!: Promise<void>;
    await act(async () => { pending = current.handleLoadProcessingFiles(true); });
    expect(api.listCaptureBatchFiles).toHaveBeenLastCalledWith(expect.anything(), "a", "next");
    await act(async () => current.setCaptureBatchId("b"));
    await act(async () => { later.resolve({ files: [{ id: "stale" }], next_cursor: "", has_more: false }); await pending; });
    expect(current.processingFiles).toBeNull(); expect(current.hasMoreProcessingFiles).toBe(false);
    expect(current.loadingProcessingFiles).toBe(false);
  });

  it("rejects a late batch answer page after A to B to A even when the ids match again", async () => {
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "uploading" }, { id: "batch-b", exam_id: "exam-a", status: "uploading" }] });
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    const old = deferred<ReturnType<typeof submissions>>();
    api.getCaptureBatchProgress.mockResolvedValueOnce({ batch: { id: "batch-a", exam_id: "exam-a", submission_count: 1 }, has_pending_files: false });
    api.listCaptureBatchSubmissions.mockReturnValueOnce(old.promise);
    let pending!: Promise<void>; await act(async () => { pending = current.handleRefreshProcessing(); });
    await act(async () => current.setCaptureBatchId("batch-b"));
    await act(async () => current.setCaptureBatchId("batch-a"));
    await act(async () => { old.resolve(submissions(["stale-answer"])); await pending; });
    expect(current.scanSubmissionId).not.toBe("stale-answer"); expect(current.linkedSubmissionIds).not.toContain("stale-answer"); expect(current.processingError).toBeNull();
  });

  it("opens the queued exam's completed batch even when it is absent from the first list page", async () => {
    api.listExams.mockResolvedValue({ exams: [{ id: "exam-b", name: "物理月考" }] });
    api.listCaptureBatches.mockImplementation((_client, examId) => Promise.resolve({ batches: [{ id: `active-${examId}`, exam_id: examId, status: "uploading" }] }));
    api.getCaptureBatchProgress.mockResolvedValue({ batch: { id: "completed-batch", exam_id: "exam-b", name: "教务处旧批次", status: "completed", submission_count: 1 }, has_pending_files: false });
    api.listCaptureBatchSubmissions.mockResolvedValue(submissions(["answer-b"]));
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    await act(async () => current.handleOpenQueueContext("exam-b", "completed-batch"));
    expect(current.selectedExamId).toBe("exam-b"); expect(current.captureBatchId).toBe("completed-batch");
    expect(api.getCaptureBatchProgress).toHaveBeenCalledWith(expect.anything(), "completed-batch");
    expect(current.processingDetail?.batch.name).toBe("教务处旧批次"); expect(current.linkedSubmissionIds).toEqual(["answer-b"]);
    expect(current.captureBatches.find((batch) => batch.id === "completed-batch")?.status).toBe("completed");
    await act(async () => { await current.handleLoadCaptureBatches(); });
    expect(current.captureBatchId).toBe("completed-batch"); expect(current.captureBatches.some((batch) => batch.id === "completed-batch")).toBe(true);
  });

  it("does not replace an unreadable queued batch with an unrelated active batch", async () => {
    api.listExams.mockResolvedValue({ exams: [] });
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "other", exam_id: "exam-b", status: "uploading" }] });
    api.getCaptureBatchProgress.mockRejectedValue(new Error("无法读取原批次"));
    await mount(); await act(async () => current.handleOpenQueueContext("exam-b", "missing-batch"));
    expect(current.captureBatchId).toBe("missing-batch"); expect(current.processingDetail).toBeNull();
    expect(current.linkedSubmissionIds).toEqual([]); expect(current.processingError).toContain("无法读取原批次");
  });

  it("reads only the selected batch's template and ignores a late result from another batch", async () => {
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "uploading" }, { id: "batch-b", exam_id: "exam-a", status: "uploading" }] });
    const old = deferred<unknown>(); api.getCaptureScanContext.mockReturnValueOnce(old.promise);
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    expect(current.loadingScanContext).toBe(true);
    await act(async () => current.setCaptureBatchId("batch-b"));
    expect(current.scanContext?.batch.id).toBe("batch-b");
    await act(async () => old.resolve({ batch: { id: "batch-a", exam_id: "exam-a" }, exam: { id: "exam-a" }, template_status: "ready", template: { name: "过期模板" } }));
    expect(current.scanContext?.batch.id).toBe("batch-b"); expect(current.scanContext?.template).toBeUndefined();
  });

  it("shows template read failure and same-page retry without keeping an unverified previous template", async () => {
    api.listCaptureBatches.mockResolvedValue({ batches: [{ id: "batch-a", exam_id: "exam-a", status: "uploading" }] });
    api.getCaptureScanContext.mockRejectedValueOnce(new Error("模板读取失败"));
    await mount(); await act(async () => current.setSelectedExamId("exam-a"));
    expect(current.scanContext).toBeNull(); expect(current.scanContextError).toContain("模板读取失败"); expect(current.loadingScanContext).toBe(false);
    await act(async () => { await current.handleRefreshScanContext(); });
    expect(current.scanContext?.batch.id).toBe("batch-a"); expect(current.scanContextError).toBeNull();
    api.getCaptureScanContext.mockResolvedValueOnce({ batch: { id: "batch-a", exam_id: "another-exam" }, exam: { id: "another-exam" }, template_status: "ready" });
    await act(async () => { await current.handleRefreshScanContext(); });
    expect(current.scanContext).toBeNull(); expect(current.scanContextError).toContain("不一致");
  });
});
