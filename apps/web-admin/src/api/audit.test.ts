import { afterEach, describe, expect, it, vi } from "vitest";
import { type AuditLogExportAttempt, AuditLogExportTerminalError, exportAuditLogs } from "./audit";

const collection = "/api/v1/audit-log-exports";
const receipt = (status: string, extra = {}) => Response.json({ export_id: "export-1", status, ...extra });
const routeMissing = () => Response.json({ error: { code: "route_not_found", message: "route not found" } }, { status: 404 });

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("操作记录后台导出", () => {
  it("提交已应用筛选和幂等键，等待成功后从网关下载", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(receipt("queued"))
      .mockResolvedValueOnce(receipt("leased"))
      .mockResolvedValueOnce(receipt("running"))
      .mockResolvedValueOnce(receipt("succeeded", { download_url: "https://outside.example/file.csv", file_id: "file-1" }))
      .mockResolvedValueOnce(new Response("id\n1\n", {
        headers: { "Content-Disposition": "attachment; filename=audit.csv", "X-EduGrade-Watermark": "audit-proof" }
      }));
    vi.stubGlobal("fetch", fetchMock);
    const attempt: AuditLogExportAttempt = { idempotencyKey: "stable-export-command" };
    const signal = new AbortController().signal;
    const exporting = exportAuditLogs({ q: "老师", limit: 200, cursor: "visible-page" }, attempt, signal);
    await vi.advanceTimersByTimeAsync(4500);
    const result = await exporting;
    expect(result).toMatchObject({ filename: "audit.csv", watermark: "audit-proof" });
    expect(await result.blob.text()).toBe("id\n1\n");
    expect(attempt.exportId).toBe("export-1");
    expect(fetchMock.mock.calls.map(([path]) => path)).toEqual([
      `${collection}?q=%E8%80%81%E5%B8%88&limit=200`, `${collection}/export-1`,
      `${collection}/export-1`, `${collection}/export-1`, `${collection}/export-1/download`
    ]);
    const start = fetchMock.mock.calls[0][1];
    expect(start).toMatchObject({ method: "POST", signal, credentials: "include" });
    expect(start.headers.get("Idempotency-Key")).toBe(attempt.idempotencyKey);
    expect(fetchMock.mock.calls[4][1]).toMatchObject({ signal, credentials: "include", redirect: "error" });
  });

  it("旧网关缺少提交路由时仍可用相同筛选同步导出", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(routeMissing()).mockResolvedValueOnce(new Response("legacy CSV"));
    vi.stubGlobal("fetch", fetchMock);
    const result = await exportAuditLogs({ action: "user.updated" }, { idempotencyKey: "key" }, new AbortController().signal);
    expect(await result.blob.text()).toBe("legacy CSV");
    const [path, init] = fetchMock.mock.calls[1];
    expect(path).toBe("/api/v1/audit-logs/export?action=user.updated");
    expect(init).toMatchObject({ method: "POST", credentials: "include" });
    expect(init.headers.has("Idempotency-Key")).toBe(false);
  });

  it.each([404, 403, 500])("提交业务错误 %s 时不会同步导出", async (status) => {
    const fetchMock = vi.fn().mockResolvedValueOnce(Response.json({ error: { code: "audit_forbidden" } }, { status }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(exportAuditLogs({}, { idempotencyKey: "key" }, new AbortController().signal)).rejects.toMatchObject({ status });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("已知任务编号后重试仅查询该任务，查询路由缺失也不回退", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(routeMissing());
    vi.stubGlobal("fetch", fetchMock);
    await expect(exportAuditLogs({}, { idempotencyKey: "key", exportId: "export-1" }, new AbortController().signal))
      .rejects.toMatchObject({ code: "route_not_found" });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${collection}/export-1`, expect.objectContaining({ method: "GET" }));
  });

  it.each(["failed", "cancelled", "expired"])("任务状态为 %s 时终止且不下载", async (status) => {
    const fetchMock = vi.fn().mockResolvedValueOnce(receipt(status));
    vi.stubGlobal("fetch", fetchMock);
    await expect(exportAuditLogs({}, { idempotencyKey: "key" }, new AbortController().signal)).rejects.toBeInstanceOf(AuditLogExportTerminalError);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("下载时文件已过期，提示重新发起导出", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(receipt("succeeded"))
      .mockResolvedValueOnce(new Response(null, { status: 410 }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(exportAuditLogs({}, { idempotencyKey: "key" }, new AbortController().signal)).rejects.toThrow("导出文件已过期");
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("任务查询返回不同任务时拒绝继续下载", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(receipt("succeeded", { export_id: "other-export" }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(exportAuditLogs({}, { idempotencyKey: "key", exportId: "export-1" }, new AbortController().signal))
      .rejects.toThrow("任务编号不匹配");
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("取消等待时停止轮询", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValueOnce(receipt("queued"));
    vi.stubGlobal("fetch", fetchMock);
    const controller = new AbortController();
    const exporting = exportAuditLogs({}, { idempotencyKey: "key" }, controller.signal);
    const rejected = expect(exporting).rejects.toMatchObject({ name: "AbortError" });
    await vi.advanceTimersByTimeAsync(0);
    controller.abort();
    await vi.advanceTimersByTimeAsync(1500);
    await rejected;
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
