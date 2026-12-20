import { afterEach, expect, it, vi } from "vitest";
import { emptyBackmarkBatchPage } from "../../../../tests/e2e/fixtures/backmarkContractFixtures";
import { getBackmarkBatch, listBackmarkBatches } from "./backmark";

afterEach(() => vi.unstubAllGlobals());

it("uses the generated backmark route and the same typed response as the E2E mock", async () => {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(emptyBackmarkBatchPage)));
  vi.stubGlobal("fetch", fetch);
  await expect(listBackmarkBatches("exam-1", undefined, { limit: 50, cursor: "next" })).resolves.toEqual(emptyBackmarkBatchPage);
  const url = new URL(fetch.mock.calls[0][0], "http://local");
  expect(url.pathname).toBe("/api/v1/backmark-batches");
  expect(Object.fromEntries(url.searchParams)).toEqual({ exam_id: "exam-1", limit: "50", cursor: "next" });
});

it("回标批次详情保留分页参数，并能中止正在传输的请求", async () => {
  const controller = new AbortController();
  const fetchMock = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, { signal } = {}) => {
    if (signal !== controller.signal) throw new Error("请求未传递调用方的取消信号");
    return new Promise<Response>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal("fetch", fetchMock);

  const result = expect(getBackmarkBatch("batch/one", { limit: 50, cursor: "next" }, controller.signal)).rejects.toMatchObject({ name: "AbortError" });
  controller.abort();
  await result;

  expect(fetchMock).toHaveBeenCalledOnce();
  const [path, options] = fetchMock.mock.calls[0];
  const url = new URL(String(path), "https://school.invalid");
  expect(url.pathname).toBe("/api/v1/backmark-batches/batch%2Fone");
  expect(Object.fromEntries(url.searchParams)).toEqual({ limit: "50", cursor: "next" });
  expect(options?.method).toBe("GET");
});
