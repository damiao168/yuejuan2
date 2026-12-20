import { afterEach, describe, expect, it, vi } from "vitest";
import { assignAppeal, closeAppeal, getAppeal, getAppealStatistics, reviewAppeal, submitAppealRecommendation, type Appeal } from "./appeals";

const appealId = "appeal/甲";
const appealPath = "/api/v1/appeals/appeal%2F%E7%94%B2";
const teacherView = {
  id: appealId, exam_id: "exam", tenant_id: "school", submission_id: "paper",
  submission_grade_id: "grade", target_type: "question", status: "under_review", reason: "核对题目",
  anonymous_code: "匿名答卷", revision: 8, created_at: "2026-12-05T08:00:00Z", updated_at: "2026-12-06T08:00:00Z",
  evidence: { human_grades: [{ score: 0, grade_round: "first" }], rubric: { points: [] } },
} satisfies Appeal;

afterEach(() => vi.unstubAllGlobals());

describe("旧版申诉工作台 SDK", () => {
  it("详情保留教师回包中的匿名身份和证据字段", async () => {
    const response = { appeal: teacherView };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getAppeal(appealId)).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(appealPath, expect.objectContaining({ method: "GET", credentials: "include" }));
    expect(new Headers(fetchMock.mock.calls[0]?.[1]?.headers).has("Idempotency-Key")).toBe(false);
  });

  it("统计省略空考试范围，保留查询编码和空状态字典", async () => {
    const path = "/api/v1/appeals/statistics";
    const empty = { statistics: { total: 0, by_status: {}, score_adjusted_count: 0, average_handle_hours: 0 } };
    const actual = { statistics: { total: 2, by_status: { under_review: 2 }, score_adjusted_count: 1, average_handle_hours: 1.5 } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(empty)).mockResolvedValueOnce(Response.json(actual));
    vi.stubGlobal("fetch", fetchMock);

    await expect(getAppealStatistics("")).resolves.toEqual(empty);
    await expect(getAppealStatistics("exam/甲+")).resolves.toEqual(actual);
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([path, `${path}?exam_id=exam%2F%E7%94%B2%2B`]);
    for (const [, init] of fetchMock.mock.calls) expect(init).toMatchObject({ method: "GET", credentials: "include" });
  });

  const adminView = { ...teacherView, created_by: "creator", student_id: "student", assigned_to: "teacher" };
  const adjustment = {
    id: "adjustment", tenant_id: "school", appeal_id: appealId, exam_id: "exam", submission_id: "paper",
    submission_grade_id: "grade", final_grade_id: "final", question_id: "question", question_no: "2",
    previous_score: 2, adjusted_score: 0, delta: -2, reason: "  复核结果  ", adjusted_by: "admin",
    created_at: teacherView.updated_at,
  };

  it.each([
    {
      suffix: "assign", run: () => assignAppeal(appealId, "teacher", 7),
      body: '{"assigned_to":"teacher","expected_revision":7}', response: { appeal: adminView },
    },
    {
      suffix: "recommendation", run: () => submitAppealRecommendation(appealId, {
        recommendation: "adjust_score", reason: "  复核建议  ", recommended_score: 0, expected_revision: 7,
      }),
      body: '{"recommendation":"adjust_score","reason":"  复核建议  ","recommended_score":0,"expected_revision":7}',
      response: { appeal: { ...teacherView, teacher_recommended_score: 0 } },
    },
    {
      suffix: "review", run: () => reviewAppeal(appealId, {
        status: "score_adjusted", reason: "  复核结果  ", final_grade_id: "final", adjusted_score: 0, expected_revision: 7,
      }),
      body: '{"status":"score_adjusted","reason":"  复核结果  ","final_grade_id":"final","adjusted_score":0,"expected_revision":7}',
      response: { appeal: { ...adminView, status: "score_adjusted" }, score_adjustment: adjustment },
    },
    {
      suffix: "review", run: () => reviewAppeal(appealId, { status: "rejected", reason: "  复核结果  ", expected_revision: 7 }),
      body: '{"status":"rejected","reason":"  复核结果  ","expected_revision":7}', response: { appeal: { ...adminView, status: "rejected" } },
    },
    {
      suffix: "close", run: () => closeAppeal(appealId, "  结果已核实  ", 7),
      body: '{"reason":"  结果已核实  ","expected_revision":7}',
      response: { appeal: { ...adminView, status: "closed", result_reason: "结果已核实" } },
    },
  ])("$suffix 保留修订、请求正文和回包", async ({ suffix, run, body, response }) => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
    vi.stubGlobal("fetch", fetchMock);

    await expect(run()).resolves.toEqual(response);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${appealPath}/${suffix}`, expect.objectContaining({ method: "POST", credentials: "include", body }));
    const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  });

  it.each([
    { status: 403, code: "appeal_assignee_ineligible", run: () => assignAppeal(appealId, "teacher", 7) },
    { status: 400, code: "invalid_appeal_input", run: () => closeAppeal(appealId, "  ", 7) },
    { status: 409, code: "resource_version_conflict", run: () => closeAppeal(appealId, "复核完成", 6) },
    { status: 409, code: "invalid_appeal_transition", run: () => closeAppeal(appealId, "再次关闭", 8) },
    { status: 409, code: "resource_version_conflict", run: () => reviewAppeal(appealId, { status: "accepted", reason: "复核结果", expected_revision: 7 }) },
    { status: 409, code: "versioned_appeal_required", run: () => reviewAppeal(appealId, { status: "score_adjusted", adjusted_score: 0, reason: "复核结果", expected_revision: 7 }) },
  ])("原样传递网关错误 $status $code", async ({ status, code, run }) => {
    const payload = { request_id: "appeal-request", error: { code, message: "提交未通过" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(payload, { status }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(run()).rejects.toMatchObject({
      status, code, requestId: payload.request_id, payload,
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
