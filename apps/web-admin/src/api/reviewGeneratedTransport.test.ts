import { afterEach, expect, it, vi } from "vitest";
import { listAppeals } from "./appeals";
import { apiClient } from "./client";
import {
  assignReviewTask, batchAssignReviewTasks, claimNextReviewTask, recoverScoringCommand, releaseReviewTask,
  getExamAutomationResults, getReviewDraft, getReviewWorkspace, listArbitrationTasks, recordSegmentAnswer, reprocessSegmentScore,
  saveReviewDraft, verifyEvidence, type SaveReviewDraftPayload,
  renewReviewTask, returnReviewTask, startScoringRun, submitHumanGrade, type ReviewTask, type SegmentAnswer,
} from "./review";

vi.mock("./businessCommand", () => ({
  executeBusinessCommand: (_operation: string, _target: string, input: unknown, send: (key: string, input: unknown) => Promise<unknown>) =>
    send("review-command/1", input),
}));

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const queueTaskId = "task/甲";
const queuePath = "/api/v1/review-tasks";
const queueTaskPath = `${queuePath}/task%2F%E7%94%B2`;
const queueTask = {
  id: queueTaskId, tenant_id: "school", exam_id: "exam", question_id: "question", question_no: "2",
  answer_segment_id: "segment", submission_id: "submission", anonymous_code: "segment", source: "manual",
  status: "assigned", priority: 1, grade_round: "single", assigned_to: "teacher", revision: 8,
  created_by: "actor", created_at: "2026-12-06T08:00:00Z", updated_at: "2026-12-06T08:00:00Z",
} satisfies ReviewTask;

it("答题段记录保留零置信度、空正文和结构化答案", async () => {
  const input = { answer_text: "", answer_payload: { selected: ["B"] }, source: "ocr_text" as const, confidence: 0 };
  const answer: SegmentAnswer = {
    ...input, id: "record-1", tenant_id: "school", answer_segment_id: "segment/2",
    recorded_by: "actor", created_at: "2026-12-06T08:00:00Z",
  };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json({ answer }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(recordSegmentAnswer(answer.answer_segment_id, input)).resolves.toEqual({ answer });
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/answer-segments/segment%2F2/answer", expect.objectContaining({
    method: "PUT", body: JSON.stringify(input),
  }));
});

it.each([
  {
    operation: "单条分派", run: () => assignReviewTask(queueTaskId, "teacher", 7), path: `${queueTaskPath}/assign`,
    body: '{"assigned_to":"teacher","expected_revision":7}', response: { task: queueTask },
  },
  {
    operation: "批量分派", run: () => batchAssignReviewTasks([{ id: queueTaskId, revision: 7 }, { id: "task-b", revision: 2 }], "teacher"),
    path: `${queuePath}/batch-assign`, body: '{"task_ids":["task/甲","task-b"],"assigned_to":"teacher","expected_revisions":{"task/甲":7,"task-b":2}}',
    response: { tasks: [queueTask, { ...queueTask, id: "task-b", revision: 3 }] },
  },
  {
    operation: "领取下一条", run: () => claimNextReviewTask(), path: `${queuePath}/next`,
    body: '{"exam_id":"","question_id":""}', response: { task: queueTask },
  },
  {
    operation: "按考试和题目领取", run: () => claimNextReviewTask("exam/1", "question/2"), path: `${queuePath}/next`,
    body: '{"exam_id":"exam/1","question_id":"question/2"}', response: { task: queueTask },
  },
  {
    operation: "续租", run: () => renewReviewTask(queueTaskId), path: `${queueTaskPath}/renew`,
    body: undefined, response: { renewed: true },
  },
  {
    operation: "释放租约", run: () => releaseReviewTask(queueTaskId), path: `${queueTaskPath}/release`,
    body: undefined, response: { task: queueTask },
  },
  {
    operation: "退回", run: () => returnReviewTask(queueTaskId, "  核对原件  ", 7), path: `${queueTaskPath}/return`,
    body: '{"reason":"  核对原件  ","expected_revision":7}', response: { task: { ...queueTask, status: "returned", return_reason: "核对原件" } },
  },
])("$operation 保留路径、正文与阅卷回包", async ({ run, path, body, response }) => {
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
  vi.stubGlobal("fetch", fetchMock);

  await expect(run()).resolves.toEqual(response);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(path, expect.objectContaining({ method: "POST", credentials: "include" }));
  const init = fetchMock.mock.calls[0]?.[1];
  const headers = new Headers(init?.headers);
  expect(init?.body).toBe(body);
  expect(headers.get("Content-Type")).toBe(body === undefined ? null : "application/json");
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
});

it.each([
  { status: 403, code: "review_assignee_ineligible", run: () => assignReviewTask(queueTaskId, "teacher", 7) },
  { status: 404, code: "review_resource_not_found", run: () => claimNextReviewTask() },
  { status: 409, code: "resource_version_conflict", run: () => returnReviewTask(queueTaskId, "核对原件", 7) },
])("阅卷命令保留网关错误 $code", async ({ status, code, run }) => {
  const payload = { request_id: "review-request", error: { code, message: "review command failed" } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(payload, { status }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(run()).rejects.toMatchObject({ status, code, requestId: payload.request_id, payload });
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it("阅卷工作区保留冻结题目、匿名码和题块版本，不补写未授权的整页地址", async () => {
  const response = { workspace: {
    task: queueTask,
    context: {
      exam_id: "exam", submission_id: "submission", answer_segment_id: "segment", anonymous_code: "segment",
      assessment_snapshot: {
        id: "snapshot", tenant_id: "school", exam_id: "exam", question_id: "question", snapshot_version: 2,
        subject_profile_id: "profile", subject_profile_code: "math", subject_profile_version: 1,
        education_stage: "senior", subject_code: "mathematics", archetype_code: "structured_steps",
        allowed_evidence_types: ["math_step"], risk_tier: "R2", profile_snapshot: {}, archetype_snapshot: {},
        rubric_snapshot: { version: "v2" }, scoring_policy_snapshot: { mode: "HUMAN_PRIMARY", require_evidence: true },
        content_hash: "hash", created_at: queueTask.created_at,
      },
      question: { id: "question", exam_id: "exam", question_no: "2", question_type: "calculation", score: 6 },
      rubric: { id: "rubric", question_id: "question", version: "v2", status: "published", max_score: 6, points: [] },
      raw_answer: "", ocr_text: "", ai_suggestion: null, automation_result: { confidence: 0, score: 0 },
    },
    segment_image_url: `${queueTaskPath}/segment-image?v=hash`, segment_status: "ready", segment_confidence: 0,
  } } satisfies Awaited<ReturnType<typeof getReviewWorkspace>>;
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
  vi.stubGlobal("fetch", fetchMock);
  await expect(getReviewWorkspace(queueTaskId)).resolves.toEqual(response);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${queueTaskPath}/workspace`, expect.objectContaining({ method: "GET", credentials: "include" }));
});

const draftInput = {
  score: null, rubric_selections: [], comments: "", private_note: " 保留空白 ", student_feedback: "",
  viewer_state: { zoom: 1.25, grading_ai_adoption: { ai_grade_id: "grade", accepted: false } },
  expected_revision: 0, client_updated_at: "2026-12-12T08:00:00Z",
} satisfies SaveReviewDraftPayload;

it("草稿首次读取为 null，空分保存后不补成零，已有草稿可按版本改为零分", async () => {
  const empty = { draft: null } satisfies Awaited<ReturnType<typeof getReviewDraft>>;
  // PostgreSQL 的 scanDraft 将缺省集合读成空数组和对象，内存测试存储的空切片可能序列化为 null。
  const saved = { draft: {
    id: "draft", review_task_id: queueTaskId, reviewer_id: "teacher", rubric_selections: [], comments: "",
    private_note: draftInput.private_note, student_feedback: "", viewer_state: draftInput.viewer_state,
    client_updated_at: draftInput.client_updated_at, revision: 1, updated_at: "2026-12-12T08:00:01Z",
  } } satisfies Awaited<ReturnType<typeof saveReviewDraft>>;
  const update = { ...draftInput, score: 0, expected_revision: 1 };
  const updated = { draft: { ...saved.draft, score: 0, revision: 2 } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(empty))
    .mockResolvedValueOnce(Response.json(saved)).mockResolvedValueOnce(Response.json(saved)).mockResolvedValueOnce(Response.json(updated));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getReviewDraft(queueTaskId)).resolves.toEqual(empty);
  await expect(saveReviewDraft(queueTaskId, draftInput)).resolves.toEqual(saved);
  await expect(getReviewDraft(queueTaskId)).resolves.toEqual(saved);
  await expect(saveReviewDraft(queueTaskId, update)).resolves.toEqual(updated);
  expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method, init?.body])).toEqual([
    [`${queueTaskPath}/draft`, "GET", undefined], [`${queueTaskPath}/draft`, "PUT", JSON.stringify(draftInput)],
    [`${queueTaskPath}/draft`, "GET", undefined], [`${queueTaskPath}/draft`, "PUT", JSON.stringify(update)],
  ]);
  const headers = new Headers(fetchMock.mock.calls[1][1]?.headers);
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
});

it.each([
  { status: 403, code: "review_action_forbidden", run: () => getReviewDraft(queueTaskId) },
  { status: 409, code: "resource_version_conflict", run: () => saveReviewDraft(queueTaskId, draftInput) },
  { status: 503, code: "scoring_results_unavailable", run: () => getExamAutomationResults("exam") },
])("原样传递 $code，不伪造空数据或自动覆盖版本", async ({ status, code, run }) => {
  const failure = { request_id: "review-request", error: { code, message: "failed" } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(failure, { status }));
  vi.stubGlobal("fetch", fetchMock);
  await expect(run()).rejects.toMatchObject({ status, code, requestId: failure.request_id, payload: failure });
  expect(fetchMock).toHaveBeenCalledOnce();
});

it("仲裁任务保留筛选顺序、续页游标和取消信号，零条数仍沿用默认分页", async () => {
  const signal = new AbortController().signal;
  const page = { arbitration_tasks: [], next_cursor: "", has_more: false };
  const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(page));
  vi.stubGlobal("fetch", fetchMock);
  await expect(listArbitrationTasks({ limit: 0, status: "" })).resolves.toEqual(page);
  await expect(listArbitrationTasks({ cursor: "next/+ 1", exam_id: "exam/1", status: "active", assigned_to: "user/1", limit: 25 }, signal)).resolves.toEqual(page);
  expect(fetchMock.mock.calls[0][0]).toBe("/api/v1/arbitration-tasks");
  expect(fetchMock).toHaveBeenNthCalledWith(2,
    "/api/v1/arbitration-tasks?status=active&assigned_to=user%2F1&exam_id=exam%2F1&limit=25&cursor=next%2F%2B+1",
    expect.objectContaining({ method: "GET", signal, credentials: "include" }),
  );
});

it("单题重评重试沿用正文业务键，每次请求仍有独立 HTTP 幂等键", async () => {
  const response = { scoring_run: {
    id: "run", tenant_id: "school", exam_id: "exam", idempotency_key: "segment-reprocess:segment/1:retry",
    status: "processing", started_by: "teacher", created_at: queueTask.created_at, updated_at: queueTask.updated_at,
    total_count: 1, queued_count: 1, auto_confirmed_count: 0, human_confirmed_count: 0, review_count: 0, failed_count: 0,
  } } satisfies Awaited<ReturnType<typeof reprocessSegmentScore>>;
  const fetchMock = vi.fn<typeof fetch>().mockRejectedValueOnce(new TypeError("lost response"))
    .mockResolvedValueOnce(Response.json(response, { status: 201 }));
  vi.stubGlobal("fetch", fetchMock);
  await expect(reprocessSegmentScore("segment/1", "retry")).rejects.toThrow("lost response");
  await expect(reprocessSegmentScore("segment/1", "retry")).resolves.toEqual(response);
  const keys = fetchMock.mock.calls.map(([url, init]) => {
    expect(url).toBe("/api/v1/answer-segments/segment%2F1/reprocess-score");
    expect(init).toMatchObject({ credentials: "include", method: "POST", body: '{"idempotency_key":"retry"}' });
    const headers = new Headers(init?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    return headers.get("Idempotency-Key");
  });
  expect(keys).toHaveLength(2);
  expect(new Set(keys).size).toBe(2);
});

it("证据不通过时仍接收 201 核验记录，保留人工复核要求", async () => {
  const response = { job: {
    id: "job", tenant_id: "school", job_type: "evidence_check", target_type: "ai_grade", target_id: "grade/1", status: "failed",
    result: { passed: false, failed: [{ code: "empty_evidence", message: "empty" }], warnings: [],
      corrected_flags: ["evidence_verification_failed"], needs_human_review: true },
    needs_human_review: true, created_by: "teacher", created_at: queueTask.created_at,
  } } satisfies Awaited<ReturnType<typeof verifyEvidence>>;
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response, { status: 201 }));
  vi.stubGlobal("fetch", fetchMock);
  await expect(verifyEvidence("grade/1")).resolves.toEqual(response);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/ai-grades/grade%2F1/verify-evidence",
    expect.objectContaining({ method: "POST", credentials: "include", body: "{}" }));
});

it("自动化结果保留快照、零分、空坐标对象和建议来源", async () => {
  const response = { items: [{
    answer_segment_id: "segment", submission_id: "submission", submission_page_id: "page", page_no: 1,
    page_file_asset_id: "file", question_id: "question", question_no: "2", question_type: "calculation",
    assessment_snapshot_id: "snapshot", anonymous_code: "opaque", normalized_bbox: {}, state: "needs_review",
    grade_source: "ai_suggestion", score: 0, max_score: 6, recognition_completed: false, retryable: false,
  }] } satisfies Awaited<ReturnType<typeof getExamAutomationResults>>;
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(response));
  vi.stubGlobal("fetch", fetchMock);
  await expect(getExamAutomationResults("exam/1")).resolves.toEqual(response);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/exams/exam%2F1/automation-results",
    expect.objectContaining({ method: "GET", credentials: "include" }));
});

it("uses the previous command key and encoded resource IDs for scoring and recovery", async () => {
  const command = { status: "succeeded" };
  const started = { scoring_run: { id: "run-1" } };
  const request = vi.spyOn(apiClient, "request").mockResolvedValueOnce(started).mockResolvedValueOnce(command);
  expect(await startScoringRun("exam 1/A", "scoring key")).toBe(started);
  expect(request.mock.calls[0][0]).toBe("/api/v1/exams/exam%201%2FA/scoring-runs");
  expect(request.mock.calls[0][1]).toMatchObject({
    method: "POST", body: JSON.stringify({ idempotency_key: "scoring key" }),
  });
  expect(new Headers(request.mock.calls[0][1]?.headers).get("Idempotency-Key")).toBe("scoring key");
  expect(await recoverScoringCommand("exam 1/A", "scoring key/1")).toBe(command);
  expect(request.mock.calls[1][0]).toBe("/api/v1/exams/exam%201%2FA/scoring-runs/commands/scoring%20key%2F1");
});

it("submits the persisted grading payload without requiring a final grade in the receipt", async () => {
  const grade = { expected_revision: 4, score: 1.5, rubric_selections: [], comments: "", private_note: "", student_feedback: "", reason: "" };
  const response = { task: { id: "task/1", status: "submitted", revision: 5 } };
  const request = vi.spyOn(apiClient, "request").mockResolvedValue(response);
  expect(await submitHumanGrade("task/1", grade, "tenant")).toBe(response);
  expect(request.mock.calls[0][0]).toBe("/api/v1/review-tasks/task%2F1/submit");
  expect(JSON.parse(String(request.mock.calls[0][1]?.body))).toEqual(grade);
  expect(new Headers(request.mock.calls[0][1]?.headers).get("Idempotency-Key")).toBe("review-command/1");
});

it("retains the appeal cursor and cancellation and omits empty filters", async () => {
  const signal = new AbortController().signal;
  const response = { appeals: [{ id: "appeal-1", status: "submitted" }], has_more: true, next_cursor: "next/1" };
  const request = vi.spyOn(apiClient, "request").mockResolvedValue(response);
  expect(await listAppeals({ cursor: "cursor +/1", exam_id: "exam/1", status: "", limit: 0 }, signal)).toEqual(response);
  const [path, init] = request.mock.calls[0];
  const url = new URL(path, "https://local.test");
  expect(url.pathname).toBe("/api/v1/appeals");
  expect(Object.fromEntries(url.searchParams)).toEqual({ cursor: "cursor +/1", exam_id: "exam/1" });
  expect(init?.signal).toBe(signal);
});
