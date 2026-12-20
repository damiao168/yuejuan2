import { afterEach, expect, it, vi } from "vitest";
import { listGradingQualityIncidents } from "./graderDrift";

afterEach(() => vi.unstubAllGlobals());

it("评分质量事件查询保留默认筛选和分页，并能中止正在传输的请求", async () => {
  const controller = new AbortController();
  const fetchMock = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, { signal } = {}) => {
    if (signal !== controller.signal) throw new Error("请求未传递调用方的取消信号");
    return new Promise<Response>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal("fetch", fetchMock);

  const result = expect(listGradingQualityIncidents(
    "exam-one", { cursor: "next", question_id: "question-two" }, controller.signal
  )).rejects.toMatchObject({ name: "AbortError" });
  controller.abort();
  await result;

  expect(fetchMock).toHaveBeenCalledOnce();
  const [path, options] = fetchMock.mock.calls[0];
  const url = new URL(String(path), "https://school.invalid");
  expect(url.pathname).toBe("/api/v1/grading-quality-incidents");
  expect(Object.fromEntries(url.searchParams)).toEqual({
    exam_id: "exam-one", status: "open", limit: "100", cursor: "next", question_id: "question-two"
  });
  expect(options?.method).toBe("GET");
});
