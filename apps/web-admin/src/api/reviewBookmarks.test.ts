// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import { apiClient } from "./client";
import {
  deletePersonalReviewBookmark,
  getPersonalReviewBookmark,
  getPersonalReviewBookmarkCleanup,
  getPersonalReviewBookmarkContext,
  getPersonalReviewBookmarkImage,
  listPersonalReviewBookmarks,
  putPersonalReviewBookmark,
} from "./reviewBookmarks";

const base = "/api/v1/me/review-bookmarks";

afterEach(() => vi.restoreAllMocks());

it("保留私人材料的不缓存、取消信号和分页查询", async () => {
  const request = vi.spyOn(apiClient, "request").mockResolvedValue({});
  const signal = new AbortController().signal;
  await getPersonalReviewBookmark("task /1", signal);
  await listPersonalReviewBookmarks({ exam_id: "exam /1", q: "匿名 #1", state: "" }, "next+cursor", signal);
  await getPersonalReviewBookmarkCleanup(signal);
  await getPersonalReviewBookmarkContext("bookmark /1", signal);
  expect(request.mock.calls.map(([path]) => path)).toEqual([
    `${base}/by-task/task%20%2F1`,
    `${base}?limit=50&exam_id=exam+%2F1&q=%E5%8C%BF%E5%90%8D+%231&cursor=next%2Bcursor`,
    `${base}/cleanup`,
    `${base}/bookmark%20%2F1/context`,
  ]);
  for (const [, options] of request.mock.calls) expect(options).toEqual({ method: "GET", signal, cache: "no-store" });
});

it("标记和移除保留调用方幂等键与预期修订号", async () => {
  const request = vi.spyOn(apiClient, "request").mockResolvedValue({});
  const signal = new AbortController().signal;
  await putPersonalReviewBookmark("task /1", "", 0, "mark-key", signal);
  await deletePersonalReviewBookmark("bookmark /1", 7, "delete-key", signal);
  expect(request).toHaveBeenNthCalledWith(1, `${base}/by-task/task%20%2F1`, {
    method: "PUT", headers: { "Idempotency-Key": "mark-key" },
    body: JSON.stringify({ reason: "", expected_revision: 0 }), signal,
  });
  expect(request).toHaveBeenNthCalledWith(2, `${base}/bookmark%20%2F1`, {
    method: "DELETE", headers: { "Idempotency-Key": "delete-key" },
    body: JSON.stringify({ expected_revision: 7 }), signal,
  });
});

it("冻结图像保留版本、二进制响应和不缓存选项", async () => {
  const receipt = { blob: new Blob(["image"]), contentType: "image/png", filename: undefined, watermark: undefined };
  const request = vi.spyOn(apiClient, "requestBlob").mockResolvedValue(receipt);
  const signal = new AbortController().signal;
  await expect(getPersonalReviewBookmarkImage("bookmark /1", "frozen+1", signal)).resolves.toBe(receipt);
  expect(request).toHaveBeenCalledExactlyOnceWith(
    `${base}/bookmark%20%2F1/image?version=frozen%2B1`,
    { method: "GET", cache: "no-store", signal },
  );
});
