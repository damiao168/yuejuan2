import { afterEach, expect, it, vi } from "vitest";
import {
  addSubmissionPage, createOcrTask, createSubmission, getOcrTask, getSubmission, listAnswerSegments,
  listOcrTasks, listSubmissionPages, listSubmissions, replaceSubmissionPage, runQualityCheck, updateSubmissionStatus,
} from "./submissions";

afterEach(() => vi.unstubAllGlobals());

const submissionId = "submission/甲";
const submissionPath = "/api/v1/submissions/submission%2F%E7%94%B2";
const createdAt = "2026-12-06T08:00:00Z";
const capturedPage = {
  id: "page-1", tenant_id: "school", submission_id: submissionId, file_asset_id: "original", page_no: 2,
  status: "uploaded", quality_status: "unchecked", quality_override: {}, quality_issues: null, created_at: createdAt,
};

it("未绑定学生的答卷可以保留未知页数，追加页与更新状态分别使用自己的修订和请求键", async () => {
  const payload = { source_type: "scanner_upload", expected_page_count: 0, candidate_no: "001" } as const;
  const created = { submission: { ...payload, id: submissionId, revision: 1, quality_issues: null } };
  const updated = { submission: { ...created.submission, status: "pages_uploaded", revision: 3 } };
  const fetchMock = vi.fn<typeof fetch>()
    .mockResolvedValueOnce(Response.json(created, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ page: capturedPage }, { status: 201 }))
    .mockResolvedValueOnce(Response.json(updated));
  vi.stubGlobal("fetch", fetchMock);

  await expect(createSubmission("exam/甲", payload)).resolves.toEqual(created);
  await expect(addSubmissionPage(submissionId, "original", 2)).resolves.toEqual({ page: capturedPage });
  await expect(updateSubmissionStatus(submissionId, "pages_uploaded", 2)).resolves.toEqual(updated);
  expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.method, JSON.parse(String(init?.body))])).toEqual([
    ["/api/v1/exams/exam%2F%E7%94%B2/submissions", "POST", payload],
    [`${submissionPath}/pages`, "POST", { file_asset_id: "original", page_no: 2 }],
    [`${submissionPath}/status`, "POST", { status: "pages_uploaded", expected_revision: 2 }],
  ]);
  const keys = fetchMock.mock.calls.map(([, init]) => {
    expect(init?.credentials).toBe("include");
    const headers = new Headers(init?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toMatch(/^[a-f0-9-]{36}$/);
    return headers.get("Idempotency-Key");
  });
  expect(new Set(keys).size).toBe(3);
});

it.each([
  ["duplicate_page", () => addSubmissionPage(submissionId, "original", 2)],
  ["resource_version_conflict", () => updateSubmissionStatus(submissionId, "ready_for_ocr", 1)],
  ["submission_not_ready_for_ocr", () => createOcrTask(submissionId)],
] as const)("网关拒绝 %s 时保留原始请求号且不自动重复提交", async (code, run) => {
  const payload = { request_id: "submission-test", error: { code, message: "操作未完成" } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(payload, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);
  await expect(run()).rejects.toMatchObject({ code, status: 409, requestId: payload.request_id });
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it("查询识别任务保留空结果与人工复核标记，读取不会生成写入键", async () => {
  const reply = { task: { id: "task/1", result_count: 0, requires_human_review: true } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply));
  vi.stubGlobal("fetch", fetchMock);
  await expect(getOcrTask("task/1")).resolves.toEqual(reply);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/ocr-tasks/task%2F1", expect.objectContaining({ method: "GET" }));
  expect(new Headers(fetchMock.mock.calls[0][1]?.headers).has("Idempotency-Key")).toBe(false);
});

it("读取答卷页保留历史空质检字段和当前图像质量指针", async () => {
  const reply = {
    pages: [{ ...capturedPage, latest_quality_run_id: "run", normalized_file_asset_id: "normalized" }],
  } satisfies Awaited<ReturnType<typeof listSubmissionPages>>;
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listSubmissionPages(submissionId)).resolves.toEqual(reply);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${submissionPath}/pages`, expect.objectContaining({ method: "GET", credentials: "include" }));
});

it("换页保留原页码、文件资产正文和质检重置回包", async () => {
  const reply = {
    page: { ...capturedPage, file_asset_id: "replacement", quality_issues: [] },
  } satisfies Awaited<ReturnType<typeof replaceSubmissionPage>>;
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply));
  vi.stubGlobal("fetch", fetchMock);

  await expect(replaceSubmissionPage(submissionId, 2, "replacement")).resolves.toEqual(reply);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${submissionPath}/pages/2`, expect.objectContaining({
    method: "PUT", credentials: "include", body: '{"file_asset_id":"replacement"}',
  }));
  const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
  expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
  expect(headers.get("X-EduGrade-CSRF")).toBe("1");
});

it("换页锁定错误保留状态、追踪号和原错误码", async () => {
  const payload = { request_id: "request", error: { code: "submission_locked", message: "submission is locked" } };
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(payload, { status: 409 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(replaceSubmissionPage(submissionId, 2, "replacement")).rejects.toMatchObject({
    status: 409, code: "submission_locked", requestId: payload.request_id, payload,
  });
  expect(fetchMock).toHaveBeenCalledTimes(1);
});

it("OCR 分页保留默认页大小、游标和没有坐标的已存识别结果", async () => {
  const reply = { tasks: [{
    id: "ocr-task", tenant_id: "school", submission_id: submissionId, status: "completed", engine: "ocr", engine_version: "v1",
    attempt_count: 1, min_confidence: 0.8, result_count: 1, requires_human_review: false, requested_by: "teacher", created_at: createdAt,
    results: [{ id: "result", tenant_id: "school", ocr_task_id: "ocr-task", submission_id: submissionId, submission_page_id: "page-1",
      text: "识别文字", bbox: null, confidence: 0, ocr_engine: "ocr", ocr_version: "v1", created_at: createdAt }],
  }], next_cursor: "next+/=", has_more: true } satisfies Awaited<ReturnType<typeof listOcrTasks>>;
  const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(reply));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listOcrTasks(submissionId, { limit: 0, cursor: "" })).resolves.toEqual(reply);
  await expect(listOcrTasks(submissionId, { limit: 20, cursor: reply.next_cursor })).resolves.toEqual(reply);
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    `${submissionPath}/ocr-tasks`, `${submissionPath}/ocr-tasks?limit=20&cursor=next%2B%2F%3D`,
  ]);
});

it("片段列表保留空列表及历史缺失坐标", async () => {
  const reply = { segments: [{ id: "segment", tenant_id: "school", submission_id: submissionId,
    submission_page_id: "page-1", question_id: "question", question_no: "1", bbox: null,
    source: "manual", status: "accepted", created_at: createdAt }] } satisfies Awaited<ReturnType<typeof listAnswerSegments>>;
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply)).mockResolvedValueOnce(Response.json({ segments: [] }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listAnswerSegments(submissionId)).resolves.toEqual(reply);
  await expect(listAnswerSegments(submissionId)).resolves.toEqual({ segments: [] });
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([`${submissionPath}/answer-segments`, `${submissionPath}/answer-segments`]);
});

it("答卷详情保留匿名、历史空质检字段，页数检查仍是无正文请求", async () => {
  const detail = { submission: { id: "submission/1", quality_issues: null, pages: [{ id: "page", quality_issues: null }] } };
  const quality = { result: { valid: false, issues: [{ code: "missing_page", message: "缺页" }] } };
  const fetchMock = vi.fn<typeof fetch>()
    .mockImplementationOnce(async () => Response.json(detail))
    .mockImplementationOnce(async () => Response.json(quality));
  vi.stubGlobal("fetch", fetchMock);

  await expect(getSubmission("submission/1")).resolves.toEqual(detail);
  await expect(runQualityCheck("submission/1")).resolves.toEqual(quality);
  expect(fetchMock.mock.calls[0]).toEqual(["/api/v1/submissions/submission%2F1", expect.objectContaining({ method: "GET" })]);
  expect(fetchMock.mock.calls[1]).toEqual(["/api/v1/submissions/submission%2F1/quality-check", expect.objectContaining({ method: "POST" })]);
  expect(fetchMock.mock.calls[1]?.[1]?.body).toBeUndefined();
});

it("enqueues OCR with the multimodal protocol metadata", async () => {
  const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json({ task: { id: "ocr-task" } }));
  vi.stubGlobal("fetch", fetchMock);

  await createOcrTask("submission/1");

  expect(new Headers(fetchMock.mock.calls[0][1]?.headers).get("Idempotency-Key")).toMatch(/^[a-f0-9-]{36}$/);
  expect(fetchMock).toHaveBeenCalledExactlyOnceWith("/api/v1/submissions/submission%2F1/ocr-tasks", expect.objectContaining({
    method: "POST",
    body: JSON.stringify({ engine: "multimodal-api", engine_version: "vision-v1", min_confidence: 0.8 })
  }));
});

it("答卷列表保留原分页、匿名记录和历史空质检字段", async () => {
  const reply = {
    submissions: [{
      id: "submission-a", tenant_id: "school-a", exam_id: "final/1", source_type: "scanner_upload",
      status: "pages_uploaded", expected_page_count: 1, actual_page_count: 1, quality_status: "unchecked",
      quality_issues: null, collected_by: "operator", revision: 1, created_at: "2026-12-06T00:00:00Z",
      summary: { latest_ocr_status: "", segment_count: 0 },
    }],
    next_cursor: "next+a/2", has_more: true,
  };
  const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(reply));
  vi.stubGlobal("fetch", fetchMock);

  await expect(listSubmissions("final/1", { limit: 0, cursor: "" })).resolves.toEqual(reply);
  await expect(listSubmissions("final/1", { limit: 50, cursor: reply.next_cursor })).resolves.toEqual(reply);
  expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/exams/final%2F1/submissions",
    "/api/v1/exams/final%2F1/submissions?limit=50&cursor=next%2Ba%2F2",
  ]);
});
