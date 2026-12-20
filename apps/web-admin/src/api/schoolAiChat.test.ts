import { afterEach, expect, it, vi } from "vitest";
import { getSchoolChatModel, sendSchoolChat, type SchoolChatMessage } from "./schoolAiChat";

afterEach(() => vi.unstubAllGlobals());

it("保留学校可用模型和缺省模型的返回结构", async () => {
  const unavailable = { model: { available: false, message: "学校尚未开放对话模型" } };
  const available = { available: true, id: "model-1", display_name: "学校模型", context_window_tokens: 32_768 };
  const configured = { model: available, models: [available] };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(unavailable))
    .mockResolvedValueOnce(Response.json(configured));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getSchoolChatModel()).resolves.toEqual(unavailable);
  await expect(getSchoolChatModel()).resolves.toEqual(configured);
  expect(fetchMock.mock.calls.map(([path, init]) => [path, init?.method, init?.credentials])).toEqual([
    ["/api/v1/ai-chat/model", "GET", "include"],
    ["/api/v1/ai-chat/model", "GET", "include"],
  ]);
});

it("同步对话保留附件、JSON 结果和管理端写请求头", async () => {
  const messages: SchoolChatMessage[] = [
    { role: "assistant", content: "上轮回复", reasoning_content: "简要推理" },
    { role: "user", content: "请参考附件", attachments: [{ name: "sample.txt", media_type: "text/plain", content: "dGVzdA==", size: 4 }] },
  ];
  const result = { completion: {
    message: { role: "assistant", content: "已核对附件" },
    model_name: "model", display_name: "学校模型", provider_key: "provider", finish_reason: "stop",
    usage: { input_tokens: 10, cached_input_tokens: 2, output_tokens: 3, reasoning_tokens: 1, total_tokens: 13 },
  } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(result));
  vi.stubGlobal("fetch", fetchMock);

  await expect(sendSchoolChat(messages)).resolves.toEqual(result);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/ai-chat/completions", expect.objectContaining({
    method: "POST", credentials: "include", body: JSON.stringify({ messages }),
  }));
  const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
  expect(headers.get("Content-Type")).toBe("application/json");
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
});
