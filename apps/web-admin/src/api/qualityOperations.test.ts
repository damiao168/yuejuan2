import { afterEach, expect, it, vi } from "vitest";
import { ApiClientError, apiClient } from "./client";
import { getSeedPolicy, listBackmarkBatches, putSeedPolicy } from "./qualityOperations";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("盲测策略读请求编码路径并传递取消信号，保留服务端错误", async () => {
  const controller = new AbortController();
  const denied = new ApiClientError(403, "forbidden", "denied");
  const request = vi.spyOn(apiClient, "request").mockRejectedValueOnce(denied);

  await expect(getSeedPolicy("exam/one", "question?two", controller.signal)).rejects.toBe(denied);
  expect(request).toHaveBeenCalledWith("/api/v1/exams/exam%2Fone/questions/question%3Ftwo/seed-policy", {
    method: "GET", signal: controller.signal
  });
});

it("盲测策略保存保留当前修订号和小数比率", async () => {
  const body = { rate: 0.125, min_interval: 8, max_interval: 12, status: "paused" as const, expected_revision: 9 };
  const response = { policy: { id: "policy", revision: 10 } };
  const request = vi.spyOn(apiClient, "request").mockResolvedValueOnce(response);

  await expect(putSeedPolicy("exam", "question", body)).resolves.toBe(response);
  expect(request).toHaveBeenCalledWith("/api/v1/exams/exam/questions/question/seed-policy", {
    method: "PUT", signal: undefined, body: JSON.stringify(body)
  });
});

it("质量看板回标批次查询保留分页参数，并能中止正在传输的请求", async () => {
  const controller = new AbortController();
  const fetchMock = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, { signal } = {}) => {
    if (signal !== controller.signal) throw new Error("请求未传递调用方的取消信号");
    return new Promise<Response>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal("fetch", fetchMock);

  const result = expect(listBackmarkBatches("exam-one", "next", controller.signal)).rejects.toMatchObject({ name: "AbortError" });
  controller.abort();
  await result;

  expect(fetchMock).toHaveBeenCalledOnce();
  const [path, options] = fetchMock.mock.calls[0];
  const url = new URL(String(path), "https://school.invalid");
  expect(url.pathname).toBe("/api/v1/backmark-batches");
  expect(Object.fromEntries(url.searchParams)).toEqual({ exam_id: "exam-one", limit: "50", cursor: "next" });
  expect(options?.method).toBe("GET");
});
