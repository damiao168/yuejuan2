import { afterEach, expect, it, vi } from "vitest";
import { listReviewActors } from "./workflowActors";

afterEach(() => vi.unstubAllGlobals());

it("复核人员查询编码考试 ID，并能中止正在传输的请求", async () => {
  const controller = new AbortController();
  const fetchMock = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, { signal } = {}) => {
    if (signal !== controller.signal) throw new Error("请求未传递调用方的取消信号");
    return new Promise<Response>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal("fetch", fetchMock);

  const result = expect(listReviewActors("exam/one", controller.signal)).rejects.toMatchObject({ name: "AbortError" });
  controller.abort();
  await result;

  expect(fetchMock).toHaveBeenCalledOnce();
  const [path, options] = fetchMock.mock.calls[0];
  expect(new URL(String(path), "https://school.invalid").pathname).toBe("/api/v1/exams/exam%2Fone/review-actors");
  expect(options?.method).toBe("GET");
});
