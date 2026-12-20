import { afterEach, expect, it, vi } from "vitest";
import { getReviewStatistics } from "./reviewStatistics";

afterEach(() => vi.unstubAllGlobals());

it.each([true, false])("逐题统计只在个人范围带上教师身份，personal=%s", async personal => {
  const statistics = { exam_id: "exam-one", scope: personal ? "personal" : "exam", graded_count: 0 };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json({ aggregate: { statistics } }));
  vi.stubGlobal("fetch", fetchMock);
  const controller = new AbortController();
  await expect(getReviewStatistics("exam-one", "teacher", personal, controller.signal)).resolves.toEqual(statistics);
  expect(fetchMock).toHaveBeenCalledOnce();
  const [path, options] = fetchMock.mock.calls[0];
  const url = new URL(String(path), "https://school.invalid");
  expect(url.pathname).toBe("/api/v1/review-tasks");
  expect(Object.fromEntries(url.searchParams)).toEqual({
    exam_id: "exam-one", statistics: "true", limit: "1", ...(personal ? { assigned_to: "teacher" } : {})
  });
  expect(options?.method).toBe("GET");
  expect(options?.signal).toBeInstanceOf(AbortSignal);
});

it.each([undefined, { exam_id: "other", scope: "personal" }, { exam_id: "exam", scope: "exam" }])(
  "不展示缺少聚合、跨考试或越过本人范围的统计 %#", async statistics => {
    vi.stubGlobal("fetch", vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json({ aggregate: { statistics } })));
    await expect(getReviewStatistics("exam", "teacher", true)).rejects.toThrow("当前考试统计暂不可读取");
  }
);
