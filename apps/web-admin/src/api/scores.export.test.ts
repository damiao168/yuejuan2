// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AsyncExportAttempt } from "./asyncExport";
import { setBusinessCommandScope } from "./businessCommand";
import { apiClient } from "./client";
import { exportPublishedExamGrades, exportPublishedExamGradesAsync } from "./scores";

const collection = "/api/v1/exams/exam%20%2F1/score-release-exports";
const legacyPath = "/api/v1/exams/exam%20%2F1/score-releases/export?format=xlsx";
const excelType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";
const receipt = (status: string) => Response.json({
  export_id: "export-1", status, download_url: "https://outside.example/file.xlsx"
});
const excel = () => new Response("xlsx", { headers: {
  "Content-Type": excelType, "Content-Disposition": "attachment; filename=teacher-scores.xlsx",
  "X-EduGrade-Watermark": "score-proof"
} });
const routeMissing = () => Response.json({ error: { code: "route_not_found" } }, { status: 404 });

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  setBusinessCommandScope("", "");
});

it("教师导出请求Excel并保留取消信号", async () => {
  const signal = new AbortController().signal;
  const request = vi.spyOn(apiClient, "requestBlob").mockResolvedValue({ blob: new Blob(), contentType: excelType, filename: undefined, watermark: undefined });
  await exportPublishedExamGrades("exam /1", signal);
  expect(request).toHaveBeenCalledExactlyOnceWith(legacyPath, { signal });
});

describe("教师成绩表异步导出", () => {
  beforeEach(() => setBusinessCommandScope("school", "admin"));

  it("无正文提交后轮询任务，从固定网关路由下载并保留文件名和水印", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(receipt("queued"))
      .mockResolvedValueOnce(receipt("leased"))
      .mockResolvedValueOnce(receipt("running"))
      .mockResolvedValueOnce(receipt("succeeded"))
      .mockResolvedValueOnce(excel());
    vi.stubGlobal("fetch", fetchMock);
    const signal = new AbortController().signal;
    const attempt: AsyncExportAttempt = { idempotencyKey: "stable-key" };
    const exporting = exportPublishedExamGradesAsync("exam /1", attempt, signal);
    await vi.advanceTimersByTimeAsync(4500);
    await expect(exporting).resolves.toMatchObject({ contentType: excelType, filename: "teacher-scores.xlsx", watermark: "score-proof" });
    expect(attempt.exportId).toBe("export-1");
    expect(fetchMock.mock.calls.map(([path, options]) => [path, options.method])).toEqual([
      [collection, "POST"], [`${collection}/export-1`, "GET"], [`${collection}/export-1`, "GET"],
      [`${collection}/export-1`, "GET"], [`${collection}/export-1/download`, "GET"]
    ]);
    const submit = fetchMock.mock.calls[0][1];
    expect(submit.body).toBeUndefined();
    expect(submit.headers.get("Content-Type")).toBeNull();
    expect(submit.headers.get("Idempotency-Key")).toBe("stable-key");
    for (const [, options] of fetchMock.mock.calls) {
      expect(options).toMatchObject({ signal, cache: "no-store", redirect: "error" });
    }
  });

  it("提交回包丢失时复用幂等键，下载中断后继续查询同一任务", async () => {
    const fetchMock = vi.fn()
      .mockRejectedValueOnce(new Error("提交回包丢失"))
      .mockResolvedValueOnce(receipt("succeeded"))
      .mockRejectedValueOnce(new Error("下载中断"))
      .mockResolvedValueOnce(receipt("succeeded"))
      .mockResolvedValueOnce(excel());
    vi.stubGlobal("fetch", fetchMock);
    const attempt: AsyncExportAttempt = { idempotencyKey: "stable-key" };
    const retry = () => exportPublishedExamGradesAsync("exam /1", attempt, new AbortController().signal);
    await expect(retry()).rejects.toThrow("提交回包丢失");
    expect(attempt.exportId).toBeUndefined();
    await expect(retry()).rejects.toThrow("下载中断");
    expect(attempt.exportId).toBe("export-1");
    await expect(retry()).resolves.toMatchObject({ filename: "teacher-scores.xlsx" });
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
      collection, collection, `${collection}/export-1/download`, `${collection}/export-1`, `${collection}/export-1/download`
    ]);
    expect(fetchMock.mock.calls.slice(0, 2).map(([, options]) => options.headers.get("Idempotency-Key"))).toEqual(["stable-key", "stable-key"]);
  });

  it.each([404, 405])("异步回包丢失后遇到旧网关 %s，继续重试原任务而不发起同步下载", async (status) => {
    const fetchMock = vi.fn()
      .mockRejectedValueOnce(new Error("异步回包丢失"))
      .mockResolvedValueOnce(status === 404 ? routeMissing() : new Response(null, { status }))
      .mockResolvedValueOnce(receipt("succeeded"))
      .mockResolvedValueOnce(excel());
    vi.stubGlobal("fetch", fetchMock);
    const attempt: AsyncExportAttempt = { idempotencyKey: "stable-key" };
    const retry = () => exportPublishedExamGradesAsync("exam /1", attempt, new AbortController().signal);

    await expect(retry()).rejects.toThrow("异步回包丢失");
    await expect(retry()).rejects.toMatchObject({ status });
    await expect(retry()).resolves.toMatchObject({ filename: "teacher-scores.xlsx" });
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
      collection, collection, collection, `${collection}/export-1/download`
    ]);
    expect(fetchMock.mock.calls.slice(0, 3).map(([, options]) => options.headers.get("Idempotency-Key")))
      .toEqual(["stable-key", "stable-key", "stable-key"]);
  });

  it("首次明确回退后，同步回包中断仍重试同步入口", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(routeMissing())
      .mockRejectedValueOnce(new Error("同步回包丢失"))
      .mockResolvedValueOnce(excel());
    vi.stubGlobal("fetch", fetchMock);
    const attempt: AsyncExportAttempt = { idempotencyKey: "stable-key" };
    const retry = () => exportPublishedExamGradesAsync("exam /1", attempt, new AbortController().signal);

    await expect(retry()).rejects.toThrow("同步回包丢失");
    await expect(retry()).resolves.toMatchObject({ filename: "teacher-scores.xlsx" });
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([collection, legacyPath, legacyPath]);
  });

  it("首次提交晚到的缺路由回执不能让重叠提交切回同步入口", async () => {
    let resolveFirst!: (response: Response) => void;
    const firstResponse = new Promise<Response>(resolve => { resolveFirst = resolve; });
    const fetchMock = vi.fn()
      .mockReturnValueOnce(firstResponse)
      .mockResolvedValueOnce(receipt("succeeded"))
      .mockResolvedValueOnce(excel());
    vi.stubGlobal("fetch", fetchMock);
    const attempt: AsyncExportAttempt = { idempotencyKey: "stable-key" };
    const retry = () => exportPublishedExamGradesAsync("exam /1", attempt, new AbortController().signal);

    const first = expect(retry()).rejects.toMatchObject({ status: 404 });
    // 第二份请求先拿到同一幂等尝试的回执，第一份请求才收到旧网关响应。
    await expect(retry()).resolves.toMatchObject({ filename: "teacher-scores.xlsx" });
    resolveFirst(routeMissing());
    await first;
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
      collection, collection, `${collection}/export-1/download`
    ]);
  });

  it.each([404, 405])("提交路由明确不可用（%s）时回退同步 Excel", async (status) => {
    const fetchMock = vi.fn().mockResolvedValueOnce(status === 404 ? routeMissing() : new Response(null, { status }))
      .mockResolvedValueOnce(excel());
    vi.stubGlobal("fetch", fetchMock);
    const signal = new AbortController().signal;
    await expect(exportPublishedExamGradesAsync("exam /1", { idempotencyKey: "key" }, signal))
      .resolves.toMatchObject({ filename: "teacher-scores.xlsx", watermark: "score-proof" });
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([collection, legacyPath]);
    expect(fetchMock.mock.calls[1][1]).toMatchObject({ signal });
  });

  it.each([403, 404, 409, 500])("提交业务错误（%s）时保留失败结果", async (status) => {
    const fetchMock = vi.fn().mockResolvedValueOnce(Response.json({ error: { code: "score_release_export_unavailable" } }, { status }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(exportPublishedExamGradesAsync("exam /1", { idempotencyKey: "key" }, new AbortController().signal))
      .rejects.toMatchObject({ status });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it.each(["查询", "下载"])("已受理任务的%s路由缺失时保留原任务，不回退", async (phase) => {
    const fetchMock = vi.fn();
    if (phase === "下载") fetchMock.mockResolvedValueOnce(receipt("succeeded"));
    fetchMock.mockResolvedValueOnce(routeMissing());
    vi.stubGlobal("fetch", fetchMock);
    const attempt = { idempotencyKey: "key", exportId: "export-1" };
    await expect(exportPublishedExamGradesAsync("exam /1", attempt, new AbortController().signal))
      .rejects.toMatchObject({ status: 404 });
    expect(attempt.exportId).toBe("export-1");
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual(phase === "查询" ?
      [`${collection}/export-1`] : [`${collection}/export-1`, `${collection}/export-1/download`]);
  });

  it("回执返回前切换会话时停止处理，不用新会话下载旧文件", async () => {
    const fetchMock = vi.fn(async () => {
      setBusinessCommandScope("school", "another-admin");
      return receipt("succeeded");
    });
    vi.stubGlobal("fetch", fetchMock);
    await expect(exportPublishedExamGradesAsync("exam /1", { idempotencyKey: "key" }, new AbortController().signal))
      .rejects.toThrow("登录状态已变化");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
