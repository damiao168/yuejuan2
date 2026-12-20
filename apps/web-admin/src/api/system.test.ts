import { afterEach, expect, it, vi } from "vitest";
import { getAIGradingStatus, getOcrAvailability, type AIGradingRuntimeStatus, type OcrAvailability } from "./system";

afterEach(() => {
  vi.unstubAllGlobals();
});

it("OCR 查询退出后能通过 SDK 取消传输", async () => {
  const controller = new AbortController();
  const fetchMock = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, options) => {
    const signal = options?.signal;
    if (!signal) throw new Error("missing abort signal");
    return new Promise<Response>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal("fetch", fetchMock);
  const request = getOcrAvailability(controller.signal);
  const result = expect(request).rejects.toMatchObject({ name: "AbortError" });
  controller.abort();
  await result;
  expect(fetchMock).toHaveBeenCalledOnce();
});

it("OCR 指标不可用时保留队列和处理建议，缺少心跳时间仍能读取", async () => {
  const response = {
    generated_at: "2026-12-12T08:00:00Z",
    worker: {
      name: "ocr_worker", worker_service: "ocr-worker", queue_name: "ocr", status: "error", availability: "unavailable",
      automation_available: false, fresh_instances: 0, stale_instances: 0, stale_after_sec: 30, queued_tasks: 0,
      in_flight_tasks: 0, dead_letter_tasks: 0, failed_last_hour: 0, impact_code: "worker_status_unavailable",
      impact: "暂时无法读取文字识别运行状态", action: "检查 API 与任务存储连接后重试"
    }
  } satisfies OcrAvailability;
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getOcrAvailability()).resolves.toEqual(response);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/ocr/availability", expect.objectContaining({ method: "GET", credentials: "include" }));
  expect(new Headers(fetchMock.mock.calls[0][1]?.headers).has("Idempotency-Key")).toBe(false);
});

it.each([
  { enabled: true, available: true, mode: "custom" },
  { enabled: true, available: false, mode: "real", error_code: "ai_service_not_configured", model_version: "model-1", prompt_version: "prompt-1" }
] satisfies AIGradingRuntimeStatus[])("AI 阅卷保留 $mode 适配器提供的可选错误和版本字段", async (ai_grading) => {
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json({ ai_grading }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getAIGradingStatus()).resolves.toEqual({ ai_grading });
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/ai-grading/status", expect.objectContaining({ method: "GET", credentials: "include" }));
});

it.each([
  { name: "OCR", readStatus: getOcrAvailability },
  { name: "AI 阅卷", readStatus: getAIGradingStatus }
])("$name 状态查询透传权限错误，不回退到完整系统诊断", async ({ readStatus }) => {
  const failure = { request_id: "status-read", error: { code: "forbidden", message: "permission denied" } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(failure, { status: 403 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(readStatus()).rejects.toMatchObject({ status: 403, code: failure.error.code, requestId: failure.request_id, payload: failure });
  expect(fetchMock).toHaveBeenCalledOnce();
});
