import { afterEach, expect, it, vi } from "vitest";
import { getQuestionAppealAnswerImage } from "./questionAppeals";

afterEach(() => vi.unstubAllGlobals());

it("读取申诉答卷保留图像内容、水印和编码后的申诉编号", async () => {
  const request = vi.fn<typeof fetch>().mockResolvedValueOnce(new Response(new Uint8Array([9, 8, 7]), {
    headers: { "Content-Type": "image/png", "X-EduGrade-Watermark": "review-only" }
  }));
  vi.stubGlobal("fetch", request);
  const image = await getQuestionAppealAnswerImage("appeal/甲");
  expect(request).toHaveBeenCalledExactlyOnceWith("/api/v1/question-appeals/appeal%2F%E7%94%B2/answer-image",
    expect.objectContaining({ method: "GET", credentials: "include" }));
  expect(image.contentType).toBe("image/png");
  expect(image.watermark).toBe("review-only");
  expect(new Uint8Array(await image.blob.arrayBuffer())).toEqual(new Uint8Array([9, 8, 7]));
});

it("切换申诉时可取消尚未返回的答卷图像", async () => {
  const controller = new AbortController();
  const request = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, { signal } = {}) => {
    if (signal !== controller.signal) throw new Error("缺少申诉答卷取消信号");
    return new Promise<Response>((_resolve, reject) => {
      signal.addEventListener("abort", () => reject(signal.reason), { once: true });
    });
  });
  vi.stubGlobal("fetch", request);
  const result = expect(getQuestionAppealAnswerImage("appeal", controller.signal))
    .rejects.toMatchObject({ name: "AbortError" });
  controller.abort();
  await result;
  expect(request).toHaveBeenCalledOnce();
});
