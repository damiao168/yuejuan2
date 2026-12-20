// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { makeAppeal, makeQuestion } from "./test/studentResultFixtures";

beforeEach(() => vi.resetModules());
afterEach(() => { vi.unstubAllEnvs(); vi.unstubAllGlobals(); });

describe("student API configured base URL", () => {
  it("公开学校查询使用生成路径且不携带已登录身份", async () => {
    vi.stubEnv("VITE_API_BASE_URL", "/portal/proxy/");
    const code = "school/+ A";
    const school = { code, name: "学校" };
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json({ school }))
      .mockResolvedValueOnce(Response.json({ school: { ...school, code: "other" } }))
      .mockResolvedValueOnce(Response.json({ error: { code: "unauthenticated" } }, { status: 401 }));
    vi.stubGlobal("fetch", fetch);
    const { activatePortalSession, getPublicSchool, SESSION_EXPIRED_EVENT } = await import("./api");
    const expired = vi.fn();
    window.addEventListener(SESSION_EXPIRED_EVENT, expired);
    try {
      activatePortalSession();
      await expect(getPublicSchool(code)).resolves.toEqual(school);
      await expect(getPublicSchool(code)).rejects.toThrow("学校信息与入口不一致");
      await expect(getPublicSchool(code)).rejects.toThrow("暂时无法核对学校名称");
      expect(fetch).toHaveBeenCalledWith("/portal/proxy/api/v1/public/schools/school%2F%2B%20A", expect.objectContaining({ method: "GET", credentials: "omit" }));
      const headers = fetch.mock.calls[0][1].headers;
      expect(headers.get("Accept")).toBe("application/json");
      expect(headers.has("Authorization")).toBe(false);
      expect(headers.has("X-EduGrade-CSRF")).toBe(false);
      expect(expired).not.toHaveBeenCalled();
    } finally {
      window.removeEventListener(SESSION_EXPIRED_EVENT, expired);
    }
  });

  it("keeps the session cookie and exam filter on generated published reads", async () => {
    vi.stubEnv("VITE_API_BASE_URL", " /portal/proxy/ ");
    const exams = { exams: [{ exam_id: "school/exam A", name: "期中", subject: "数学", exam_type: "midterm_exam", release_version: 2, published_at: "2026-11-01T00:00:00Z", total_score: 20, max_score: 30 }] };
    const appeals = { appeals: [] };
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(exams)).mockResolvedValueOnce(Response.json(appeals));
    vi.stubGlobal("fetch", fetch);
    const { listPublishedExams, listQuestionAppeals } = await import("./api");

    expect(await listPublishedExams()).toEqual(exams);
    expect(await listQuestionAppeals(exams.exams[0].exam_id)).toEqual(appeals);
    const options = { method: "GET", credentials: "include", headers: expect.any(Headers) };
    expect(fetch).toHaveBeenNthCalledWith(1, "/portal/proxy/api/v1/student/exams", expect.objectContaining(options));
    expect(fetch).toHaveBeenNthCalledWith(2, "/portal/proxy/api/v1/student/question-appeals?exam_id=school%2Fexam+A", expect.objectContaining(options));
    expect(fetch.mock.calls.every(([, init]) => init.headers.get("Accept") === "application/json")).toBe(true);
  });

  it("保留成绩字段缺失、题目路径编码与发布版本查询", async () => {
    vi.stubEnv("VITE_API_BASE_URL", "/portal/proxy/");
    const examId = "school/exam A";
    const questionId = "q/1 +";
    const releaseId = "release/+ 7";
    // 网关没有公开逐题数据时可省略 questions；补成空数组会改变页面的状态解释。
    const result = { result: { exam_id: examId, release_id: releaseId, release_version: 7, total_score: 82, max_score: 100, appeal_window: { open: false, closes_at: null } } };
    const question = { question: makeQuestion({ question_id: questionId, score_comparison: { class_max_score: 0 } }) };
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json(result))
      .mockResolvedValueOnce(Response.json(question))
      .mockResolvedValueOnce(Response.json(question));
    vi.stubGlobal("fetch", fetch);
    const api = await import("./api");

    expect(await api.getResult(examId)).toEqual(result);
    expect(await api.getQuestion(examId, questionId, releaseId)).toEqual(question);
    expect(await api.getQuestion(examId, questionId, "")).toEqual(question);

    const examPath = "/portal/proxy/api/v1/student/exams/school%2Fexam%20A";
    const options = { method: "GET", credentials: "include", headers: expect.any(Headers) };
    expect(fetch).toHaveBeenNthCalledWith(1, `${examPath}/result`, expect.objectContaining(options));
    expect(fetch).toHaveBeenNthCalledWith(2, `${examPath}/questions/q%2F1%20%2B?expected_release_id=release%2F%2B+7`, expect.objectContaining(options));
    expect(fetch).toHaveBeenNthCalledWith(3, `${examPath}/questions/q%2F1%20%2B`, expect.objectContaining(options));
  });

  it("提交复核带 Cookie 和 CSRF，保留服务端回执及重复提交冲突", async () => {
    vi.stubEnv("VITE_API_BASE_URL", "/portal/proxy/");
    const examId = "school/exam A";
    const input = {
      source_release_id: "release/+ 7",
      question_id: "q/1 +",
      reason_code: "recognition_error",
      reason: "请核对圈选区域内的计算步骤。",
      selected_region: { coordinate_space: "canonical_image_normalized" as const, x: 0.2, y: 0.3, width: 0.4, height: 0.2 }
    };
    const receipt = { appeal: makeAppeal({ exam_id: examId, ...input }) };
    const conflict = { code: "appeal_already_filed", message: "this released question already has an appeal" };
    const fetch = vi.fn()
      .mockResolvedValueOnce(Response.json(receipt, { status: 201 }))
      .mockResolvedValueOnce(Response.json({ error: conflict }, { status: 409 }));
    vi.stubGlobal("fetch", fetch);
    const { createQuestionAppeal, PortalApiError } = await import("./api");

    expect(await createQuestionAppeal(examId, input)).toEqual(receipt);
    // 学生再次提交时沿用服务端冲突码，页面据此回查原申请。传输层不自动重试写入。
    const repeated = createQuestionAppeal(examId, input);
    await expect(repeated).rejects.toBeInstanceOf(PortalApiError);
    await expect(repeated).rejects.toMatchObject({
      status: 409,
      code: conflict.code,
      message: "本题在这一版成绩下已经提交过复核申请，请查看已有申请记录。",
      payload: { error: conflict }
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    const options = {
      method: "POST",
      credentials: "include",
      headers: expect.any(Headers),
      body: JSON.stringify(input)
    };
    for (const call of [1, 2]) {
      expect(fetch).toHaveBeenNthCalledWith(call, "/portal/proxy/api/v1/student/exams/school%2Fexam%20A/question-appeals", expect.objectContaining(options));
      const headers = fetch.mock.calls[call - 1][1].headers;
      expect(headers.get("Accept")).toBe("application/json");
      expect(headers.get("Content-Type")).toBe("application/json");
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toBeTruthy();
    }
    expect(fetch.mock.calls[0][1].headers.get("Idempotency-Key")).not.toBe(fetch.mock.calls[1][1].headers.get("Idempotency-Key"));
  });

  it("未知错误不显示网关原文且保留学生页面的 404 文案", async () => {
    const internal = "内部校验失败：不应显示的标识";
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({
      error: { code: "__proto__", message: internal },
      request_id: "request-404",
    }, { status: 404 })));
    const { getQuestion, PortalApiError } = await import("./api");
    const { ApiClientError } = await import("@edugrade/auth-client");
    const { friendlyError } = await import("./errors");
    const error = await getQuestion("exam-1", "q1").catch((failure: unknown) => failure);
    expect(error).toBeInstanceOf(PortalApiError);
    expect(error).toBeInstanceOf(ApiClientError);
    expect(error).toMatchObject({ message: "学校尚未发布这场考试的成绩。", requestId: "request-404" });
    expect(friendlyError(error, "question")).toBe("本题详情暂不可用，考试总分仍可查看。请重试本题或返回成绩。");
    expect(friendlyError(error, "appeal")).toBe("未找到这条复核申请，请刷新我的申请。");
  });

  it.each([
    { name: "unset same-origin address", configured: undefined, expected: "" },
    { name: "blank same-origin address", configured: " \t\n ", expected: "" },
    { name: "all-slash same-origin address", configured: " /// ", expected: "" },
    { name: "absolute address", configured: " https://school.example/portal/// ", expected: "https://school.example/portal" },
    { name: "protocol-relative address", configured: " //school.example/portal// ", expected: "//school.example/portal" },
    { name: "root-relative path", configured: " /portal/proxy/// ", expected: "/portal/proxy" },
    { name: "relative path", configured: " ../portal/proxy// ", expected: "../portal/proxy" },
    { name: "long trailing slash suffix", configured: `https://school.example${"/".repeat(4096)}`, expected: "https://school.example" },
    { name: "long internal slash sequence", configured: `relative/${"/".repeat(4096)}leaf///`, expected: `relative/${"/".repeat(4096)}leaf` }
  ])("preserves request URL and cookie behavior for $name", async ({ configured, expected }) => {
    vi.stubEnv("VITE_API_BASE_URL", configured);
    const response = { user: { id: "student-1" } };
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(response), { headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetch);
    const { currentUser } = await import("./api");
    expect(await currentUser()).toEqual(response);
    expect(fetch).toHaveBeenCalledExactlyOnceWith(`${expected}/api/v1/auth/me`, {
      method: "GET", signal: undefined, credentials: "include", headers: expect.any(Headers)
    });
    expect(fetch.mock.calls[0][1].headers.get("Accept")).toBe("application/json");
  });
});
