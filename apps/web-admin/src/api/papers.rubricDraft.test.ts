import { afterEach, describe, expect, it, vi } from "vitest";
import {
  cancelQuestionRubricDraftJob,
  createQuestionRubricDraftJob,
  generatePaperImportRubricDraft,
  generateQuestionRubricDraft,
  getQuestionRubricDraftJob,
  listQuestionRubricDraftJobs,
  type Question,
  type RubricDraftJob
} from "./papers";

const draft = {
  suggested_rubric_candidates: [{
    candidate_id: "candidate-1",
    question_no_normalized: "1",
    max_score: null,
    points: [{
      id: "point-1", description: "写出方程", suggested_score: null,
      evidence_step_ids: ["step-1"], source_refs: [], review_note: "待确认分值"
    }],
    origin: "ai_suggestion_from_solution",
    status: "review_required",
    provenance: { solution_candidate_id: "solution-1" },
    issues: []
  }]
};
const question = {
  id: "question/one", exam_id: "exam/one", tenant_id: "tenant", question_no: "1",
  question_type: "short_answer", score: 3, options: [], knowledge_points: [], sort_order: 1, status: "draft",
  source_type: "question_bank"
} satisfies Question & { source_type: string };

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("math rubric draft API", () => {
  it("sends the candidate and both review version fields and returns the draft for review", async () => {
    const updatedAt = "2026-12-05T08:01:31.012345678Z";
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(draft));
    vi.stubGlobal("fetch", fetchMock);

    await expect(generatePaperImportRubricDraft("import/one", "candidate-1", 4, updatedAt)).resolves.toEqual(draft);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      "/api/v1/paper-imports/import%2Fone/rubric-draft",
      expect.objectContaining({
        method: "POST",
        credentials: "include",
        body: JSON.stringify({ candidate_id: "candidate-1", expected_generation: 4, expected_updated_at: updatedAt })
      })
    );
  });

  it("preserves the gateway conflict when the saved import review changes", async () => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({
      error: { code: "configuration_conflict" }
    }, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(generatePaperImportRubricDraft("import-1", "candidate-1", 4, "2026-12-05T08:01:31Z"))
      .rejects.toMatchObject({ name: "ApiClientError", status: 409, code: "configuration_conflict" });
  });

  it.each([
    { mode: "omitted", segments: undefined },
    { mode: "empty", segments: [] },
    { mode: "provided", segments: [{ spans: [{ source_id: "step-1", start: 0, end: 4 }] }] }
  ])("sends the stored question and signal with $mode segments", async ({ segments }) => {
    const { signal } = new AbortController();
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(draft));
    vi.stubGlobal("fetch", fetchMock);

    await expect(generateQuestionRubricDraft(question, signal, segments)).resolves.toEqual(draft);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      "/api/v1/exams/exam%2Fone/questions/question%2Fone/rubric-draft",
      expect.objectContaining({ method: "POST", signal, credentials: "include" })
    );
    const body = JSON.parse(String(fetchMock.mock.calls[0]?.[1]?.body));
    expect(body.expected_question).toEqual(question);
    if (segments === undefined) {
      expect(body).not.toHaveProperty("solution_segments");
    } else {
      expect(body.solution_segments).toEqual(segments);
    }
  });
});

describe("question rubric draft job API", () => {
  const requestId = "533833a4-ac08-4c81-867c-11d4e57ee9c2";
  const jobsPath = "/api/v1/exams/exam%2Fone/rubric-draft-jobs";
  const jobPath = `${jobsPath}/job%2Fone`;
  const timestamp = "2026-12-05T08:01:31Z";
  const job = {
    id: "job/one", exam_id: question.exam_id, question_id: question.id, question_no: question.question_no,
    status: "queued", request_id: requestId, model_name: "local", attempt: 0,
    created_at: timestamp, updated_at: timestamp, input: { expected_question: question }
  } satisfies RubricDraftJob;

  it.each([
    { regenerate: undefined, segments: [] },
    { regenerate: true, segments: [{ spans: [{ source_id: "step-1", start: 0, end: 4 }] }] }
  ])("reuses both request identities after an interrupted submission ($regenerate)", async ({ regenerate, segments }) => {
    const fetchMock = vi.fn<typeof fetch>()
      .mockRejectedValueOnce(new TypeError("connection reset"))
      .mockResolvedValueOnce(Response.json({ job }, { status: 202 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createQuestionRubricDraftJob(question, segments, requestId, regenerate)).rejects.toThrow("connection reset");
    await expect(createQuestionRubricDraftJob(question, segments, requestId, regenerate)).resolves.toEqual({ job });

    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe("/api/v1/exams/exam%2Fone/questions/question%2Fone/rubric-draft-jobs");
      expect(init).toMatchObject({ method: "POST", credentials: "include" });
      const headers = new Headers(init?.headers);
      expect(headers.get("Idempotency-Key")).toBe(requestId);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Content-Type")).toBe("application/json");
      expect(JSON.parse(String(init?.body))).toEqual({
        expected_question: question, solution_segments: segments, request_id: requestId, regenerate: regenerate ?? false
      });
    }
  });

  it("keeps the default job list and abort signal and reads the result from the encoded detail path", async () => {
    const { signal } = new AbortController();
    const list = { jobs: [job], concurrency: 5 };
    const detail = { job: { ...job, status: "succeeded", result: draft } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(list))
      .mockResolvedValueOnce(Response.json(detail));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listQuestionRubricDraftJobs(question.exam_id, signal)).resolves.toEqual(list);
    await expect(getQuestionRubricDraftJob(question.exam_id, job.id)).resolves.toEqual(detail);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock).toHaveBeenNthCalledWith(1, jobsPath, expect.objectContaining({ method: "GET", credentials: "include", signal }));
    expect(fetchMock).toHaveBeenNthCalledWith(2, jobPath, expect.objectContaining({ method: "GET", credentials: "include" }));
  });

  it("sends cancellation without a body and generates a key for each cancellation request", async () => {
    const cancelled = { job: { ...job, status: "cancelled" } };
    const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(cancelled));
    vi.stubGlobal("fetch", fetchMock);

    await expect(cancelQuestionRubricDraftJob(question.exam_id, job.id)).resolves.toEqual(cancelled);
    await expect(cancelQuestionRubricDraftJob(question.exam_id, job.id)).resolves.toEqual(cancelled);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    const keys = fetchMock.mock.calls.map(([path, init]) => {
      expect(path).toBe(`${jobPath}/cancel`);
      expect(init).toMatchObject({ method: "POST", credentials: "include" });
      expect(init?.body).toBeUndefined();
      const headers = new Headers(init?.headers);
      expect(headers.get("Content-Type")).toBeNull();
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      const key = headers.get("Idempotency-Key");
      expect(key).toMatch(/^[0-9a-f-]{36}$/);
      return key;
    });
    expect(new Set(keys).size).toBe(2);
  });

  it.each([
    { message: "route not found", code: "route_not_found" },
    { message: "记录不存在", code: "not_found" }
  ])("preserves $code when reading a job", async ({ message, code }) => {
    vi.stubGlobal("fetch", vi.fn<typeof fetch>().mockResolvedValue(Response.json({
      error: { code: "not_found", message }
    }, { status: 404 })));

    await expect(getQuestionRubricDraftJob(question.exam_id, job.id)).rejects.toMatchObject({
      name: "ApiClientError", status: 404, code
    });
  });
});
