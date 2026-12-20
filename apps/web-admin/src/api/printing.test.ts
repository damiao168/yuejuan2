import { afterEach, describe, expect, it, vi } from "vitest";
import {
  confirmStudentPrintLayout, downloadStudentPrintPackage, getStudentPrintContext, issueStudentPrintBatch, reprintStudentSheet
} from "./printing";

const batchId = "batch-1";
const inlineRoute = `/api/v1/answer-sheet-print-batches/${batchId}/package.pdf`;
const jobsRoute = `/api/v1/answer-sheet-print-batches/${batchId}/package-jobs`;
const asyncRequired = () => Response.json({ error: { code: "print_package_async_required" } }, { status: 409 });
const pdf = () => new Response("%PDF-1.7", {
  headers: { "Content-Type": "application/pdf", "Content-Disposition": "attachment; filename=print.pdf" }
});
const job = (status: string, init?: ResponseInit) => Response.json({
  export_id: "job-1", status, page_count: 2000, download_url: "https://outside.example/print.pdf"
}, init);

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("答题卡打印 SDK 请求", () => {
  const layout = { source_sha256: "source-digest", pages: [{ page_no: 1, x: 0.1, y: 0.2, width: 0.3, height: 0.4 }] };

  it("保留发放与补打的正文键并为每次请求生成独立收据键", async () => {
    const response = { barcodes: { print_batch_id: "batch-1", students: [] } };
    const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(response));
    vi.stubGlobal("fetch", fetchMock);
    const issueBody = { student_ids: ["student-1"], idempotency_key: "issue-key" };
    const reprintBody = { reason: "答题卡破损", idempotency_key: "reprint-key", qr_layout: layout };

    await expect(issueStudentPrintBatch("template/a", ["student-1"], "issue-key")).resolves.toEqual(response);
    await expect(issueStudentPrintBatch("template/a", ["student-1"], "issue-key")).resolves.toEqual(response);
    await expect(reprintStudentSheet("sheet/a", "答题卡破损", "reprint-key", layout)).resolves.toEqual(response);

    const issuePath = "/api/v1/answer-sheet-templates/template%2Fa/student-barcodes";
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
      issuePath, issuePath, "/api/v1/answer-sheet-print-sheets/sheet%2Fa/reprint"
    ]);
    expect(fetchMock.mock.calls.map(([, request]) => request?.body)).toEqual([
      JSON.stringify(issueBody), JSON.stringify(issueBody), JSON.stringify(reprintBody)
    ]);
    const receiptKeys = fetchMock.mock.calls.map(([, request]) => {
      expect(request?.method).toBe("POST");
      const headers = new Headers(request?.headers);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      return headers.get("Idempotency-Key");
    });
    expect(receiptKeys).toEqual([expect.any(String), expect.any(String), expect.any(String)]);
    expect(new Set(receiptKeys).size).toBe(3);
    expect(receiptKeys).not.toContain("issue-key");
    expect(receiptKeys).not.toContain("reprint-key");
  });

  it("保持打开打印上下文及确认版式的响应结构", async () => {
    const context = { print_context: { candidates: [], batches: [] } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(context))
      .mockResolvedValueOnce(Response.json({ qr_layout: layout }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getStudentPrintContext("template/a")).resolves.toEqual(context);
    await expect(confirmStudentPrintLayout("batch/a", layout)).resolves.toEqual({ qr_layout: layout });

    expect(fetchMock).toHaveBeenNthCalledWith(1, "/api/v1/answer-sheet-templates/template%2Fa/print-context",
      expect.objectContaining({ method: "GET" }));
    expect(fetchMock).toHaveBeenNthCalledWith(2, "/api/v1/answer-sheet-print-batches/batch%2Fa/confirm-layout",
      expect.objectContaining({ method: "POST", body: JSON.stringify(layout) }));
    expect(new Headers(fetchMock.mock.calls[1][1]?.headers).get("Idempotency-Key")).toEqual(expect.any(String));
  });
});

describe("受控打印包下载", () => {
  it("保留即时下载和旧网关路径", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(pdf());
    vi.stubGlobal("fetch", fetchMock);
    const signal = new AbortController().signal;
    const result = await downloadStudentPrintPackage(batchId, signal);

    expect(result.filename).toBe("print.pdf");
    expect(await result.blob.text()).toBe("%PDF-1.7");
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(inlineRoute, expect.objectContaining({ method: "GET", signal }));
  });

  it("等待大批次生成后从受控路由下载", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(asyncRequired())
      .mockResolvedValueOnce(job("queued", { status: 202 }))
      .mockResolvedValueOnce(job("running"))
      .mockResolvedValueOnce(job("succeeded"))
      .mockResolvedValueOnce(pdf());
    vi.stubGlobal("fetch", fetchMock);
    const signal = new AbortController().signal;
    const printing = downloadStudentPrintPackage(batchId, signal);
    await vi.advanceTimersByTimeAsync(3000);
    const result = await printing;

    expect(await result.blob.text()).toBe("%PDF-1.7");
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
      inlineRoute, jobsRoute, `${jobsRoute}/job-1`, `${jobsRoute}/job-1`, `${jobsRoute}/job-1/download`
    ]);
    expect(fetchMock.mock.calls[1][1]).toMatchObject({ method: "POST", signal });
    expect(fetchMock.mock.calls[4][1]).toMatchObject({ signal, credentials: "include", redirect: "error" });
  });

  it("回执要求即时下载时回到同一批次", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(asyncRequired())
      .mockResolvedValueOnce(Response.json({ status: "inline", page_count: 100 }))
      .mockResolvedValueOnce(pdf());
    vi.stubGlobal("fetch", fetchMock);
    const result = await downloadStudentPrintPackage(batchId, new AbortController().signal);

    expect(result.filename).toBe("print.pdf");
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([inlineRoute, jobsRoute, inlineRoute]);
  });

  it("版式未确认时保留原错误并且不提交作业", async () => {
    const code = "student_print_layout_confirmation_required";
    const fetchMock = vi.fn().mockResolvedValueOnce(Response.json({ error: { code } }, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(downloadStudentPrintPackage(batchId, new AbortController().signal)).rejects.toMatchObject({ code });
    expect(fetchMock).toHaveBeenCalledOnce();
  });

  it("取消后不再查询已受理的打印任务", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValueOnce(asyncRequired()).mockResolvedValueOnce(job("queued", { status: 202 }));
    vi.stubGlobal("fetch", fetchMock);
    const controller = new AbortController();
    const printing = downloadStudentPrintPackage(batchId, controller.signal);
    const rejected = expect(printing).rejects.toMatchObject({ name: "AbortError" });
    await vi.advanceTimersByTimeAsync(0);
    controller.abort();
    await vi.advanceTimersByTimeAsync(1500);
    await rejected;

    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([inlineRoute, jobsRoute]);
  });
});
