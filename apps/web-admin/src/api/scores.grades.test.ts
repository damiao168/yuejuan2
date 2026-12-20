import { afterEach, expect, it, vi } from "vitest";
import { checkExamGradeQuality, finalizeExamGrades, listExamGrades, type FinalizeResult, type QualityCheckResult } from "./scores";

afterEach(() => vi.unstubAllGlobals());

const examId = "exam /1";
const prefix = "/api/v1/exams/exam%20%2F1";

it("汇总成功可包含未通过的检查，两次独立操作分别使用传输层幂等键", async () => {
  const result: FinalizeResult = {
    status: "pending_confirmation", created_finals: 0, submission_grades: [],
    quality: { passed: false, issues: [{ code: "missing_final_grades", message: "缺少终评", blocking: true, count: 1 }] },
    available_statuses: ["calculating", "pending_confirmation", "confirmed", "pending_publish", "published", "locked"],
  };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(result, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ error: { code: "invalid_score_transition" } }, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(finalizeExamGrades(examId)).resolves.toEqual(result);
  await expect(finalizeExamGrades(examId)).rejects.toMatchObject({ status: 409, code: "invalid_score_transition" });
  expect(fetchMock).toHaveBeenCalledTimes(2);
  const keys = fetchMock.mock.calls.map(([url, init]) => {
    expect(url).toBe(`${prefix}/finalize`);
    expect(init).toMatchObject({ method: "POST", credentials: "include" });
    expect(init?.body).toBeUndefined();
    const headers = new Headers(init?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.has("Content-Type")).toBe(false);
    expect(headers.get("Idempotency-Key")).toBeTruthy();
    return headers.get("Idempotency-Key");
  });
  expect(keys[0]).not.toBe(keys[1]);
});

it("列表保留检索条件、游标和全场锁定状态，零页大小沿用网关默认值", async () => {
  const filter = { status: "published", q: "张 三+1&2", limit: 50, cursor: "Y29kZR9pZA" };
  const page = { grades: [], total: 81, filtered_total: 50, all_locked: false, next_cursor: "", has_more: false };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(page))
    .mockResolvedValueOnce(Response.json({ ...page, filtered_total: 81 }))
    .mockResolvedValueOnce(Response.json({ error: { code: "invalid_pagination" } }, { status: 400 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listExamGrades(examId, filter)).resolves.toEqual(page);
  await listExamGrades(examId, { status: "", q: "", limit: 0, cursor: "" });
  await expect(listExamGrades(examId, { limit: 201 })).rejects.toMatchObject({ status: 400, code: "invalid_pagination" });
  const [filtered, defaults, invalid] = fetchMock.mock.calls;
  const query = new URL(String(filtered[0]), "https://example.test");
  expect(query.pathname).toBe(`${prefix}/grades`);
  expect(Object.fromEntries(query.searchParams)).toEqual({ ...filter, limit: "50" });
  expect(defaults[0]).toBe(`${prefix}/grades`);
  expect(invalid[0]).toBe(`${prefix}/grades?limit=201`);
  for (const [, init] of fetchMock.mock.calls) {
    expect(init).toMatchObject({ method: "GET", credentials: "include" });
    expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
  }
});

it("管理端默认检查发布条件，检查确认条件时省略 stage 并保留服务端的可发布结论", async () => {
  const quality = { passed: true, issues: [] };
  const publish: QualityCheckResult = { stage: "publish", can_publish: true, quality };
  const confirmation: QualityCheckResult = { stage: "confirmation", can_publish: false, quality };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(publish))
    .mockResolvedValueOnce(Response.json(confirmation))
    .mockResolvedValueOnce(Response.json({ error: { code: "access_scope_forbidden" } }, { status: 403 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(checkExamGradeQuality(examId)).resolves.toEqual(publish);
  await expect(checkExamGradeQuality(examId, "confirmation")).resolves.toEqual(confirmation);
  await expect(checkExamGradeQuality(examId, "publish")).rejects.toMatchObject({ status: 403, code: "access_scope_forbidden" });
  expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method, init?.credentials])).toEqual([
    [`${prefix}/grades/quality?stage=publish`, "GET", "include"],
    [`${prefix}/grades/quality`, "GET", "include"],
    [`${prefix}/grades/quality?stage=publish`, "GET", "include"],
  ]);
});
