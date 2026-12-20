import { afterEach, describe, expect, it, vi } from "vitest";
import {
  applyRegistrationCorrection,
  cancelCaptureBatch,
  completeCaptureBatch,
  confirmStudentMatch,
  confirmRegistration,
  createRegistrationCorrection,
  getRegistrationCorrection,
  getRegistrationCorrectionContext,
  overrideCapturePageQuality,
  previewRegistrationCorrection,
  processSubmissionPages,
  retryRegistration,
  runImageQualityCheck,
  undoRegistrationCorrection,
  confirmPageMatch,
  createCaptureBatch,
  deleteCapturePage,
  findCaptureTargets,
  listCaptureBatches,
  listPageQualityRuns,
  markStudentUnknown,
  mergeCaptureSubmissions,
  processCaptureBatch,
  recoverCaptureBatchCommand,
  registerCaptureFile,
  reopenCaptureBatch,
  restoreCapturePage,
  splitCaptureSubmission,
  updateCapturePage,
  type CaptureBatch,
  type CreateCaptureBatchInput,
  type ImageQualityRun,
} from "./capture";

const examId = "exam/甲";
const examPath = "/api/v1/exams/exam%2F%E7%94%B2";
const createdAt = "2026-12-05T08:00:00Z";
const batch = {
  id: "batch", tenant_id: "tenant", exam_id: examId, name: "采集", operator_id: "operator",
  source_type: "web_upload", purpose: "initial", status: "draft", revision: 1, created_at: createdAt,
  file_count: 0, page_count: 0, submission_count: 0, normal_count: 0, review_count: 0, failed_count: 0,
} satisfies CaptureBatch;

afterEach(() => vi.unstubAllGlobals());

describe("采集批次和页命令", () => {
  const batchPath = "/api/v1/capture-batches/batch%2F%E7%94%B2";
  const pagePath = "/api/v1/capture-pages/page%2F%E7%94%B2";
  const page = {
    id: "page/甲", tenant_id: "tenant", capture_batch_id: batch.id, capture_file_id: "file", source_index: 1,
    sequence_no: 2, rotation_degrees: 0, decoded_file_asset_id: "decoded", status: "needs_review", revision: 8,
    page_identity: {}, match_candidates: [], manual_override: {}, created_at: createdAt,
  } satisfies Awaited<ReturnType<typeof updateCapturePage>>["page"];

  it("切换考试时中止批次续页传输，并保留考试路径和游标编码", async () => {
    const controller = new AbortController();
    const fetchMock = vi.fn<typeof fetch>().mockImplementationOnce(async (_url, { signal } = {}) => {
      if (signal !== controller.signal) throw new Error("缺少批次续页取消信号");
      return new Promise<Response>((_resolve, reject) => {
        signal.addEventListener("abort", () => reject(signal.reason), { once: true });
      });
    });
    vi.stubGlobal("fetch", fetchMock);
    const result = expect(listCaptureBatches(examId, { limit: 30, cursor: "next+/=" }, controller.signal))
      .rejects.toMatchObject({ name: "AbortError" });
    controller.abort();
    await result;
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${examPath}/capture-batches?limit=30&cursor=next%2B%2F%3D`,
      expect.objectContaining({ method: "GET", signal: controller.signal }));
  });

  it("处理批次不发送正文，每次调用仍生成一个请求键", async () => {
    const reply = { batch: { ...batch, status: "processing" as const } } satisfies Awaited<ReturnType<typeof processCaptureBatch>>;
    const fetchMock = vi.fn<typeof fetch>().mockRejectedValueOnce(new TypeError("connection reset")).mockResolvedValueOnce(Response.json(reply));
    vi.stubGlobal("fetch", fetchMock);

    await expect(processCaptureBatch("batch/甲")).rejects.toThrow("connection reset");
    await expect(processCaptureBatch("batch/甲")).resolves.toEqual(reply);

    const keys = fetchMock.mock.calls.map(([url, init]) => {
      expect(url).toBe(`${batchPath}/process`);
      expect(init).toMatchObject({ method: "POST", credentials: "include" });
      expect(init?.body).toBeUndefined();
      const headers = new Headers(init?.headers);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.has("Content-Type")).toBe(false);
      const key = headers.get("Idempotency-Key");
      expect(key).toMatch(/^[0-9a-f-]{36}$/);
      return key;
    });
    expect(keys).toHaveLength(2);
    expect(new Set(keys).size).toBe(2);
  });

  it.each([
    { action: "complete", run: completeCaptureBatch, status: "completed" },
    { action: "reopen", run: reopenCaptureBatch, status: "draft" },
    { action: "cancel", run: cancelCaptureBatch, status: "cancelled" },
  ] as const)("$action 保留原操作原因、修订和统计", async ({ action, run, status }) => {
    const reply = { batch: { ...batch, status, revision: 8, purpose: "supplement" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply));
    vi.stubGlobal("fetch", fetchMock);

    await expect(run("batch/甲", "  原因  ")).resolves.toEqual(reply);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${batchPath}/${action}`, expect.objectContaining({
      method: "POST", credentials: "include", body: '{"reason":"  原因  "}',
    }));
  });

  it.each([
    { payload: { revision: 7, rotation_degrees: 0 }, body: '{"revision":7,"rotation_degrees":0}' },
    { payload: { revision: 7, rotation_degrees: null, sequence_no: 2 }, body: '{"revision":7,"rotation_degrees":null,"sequence_no":2}' },
  ])("更新采集页保留修订、零度旋转、空值和省略字段", async ({ payload, body }) => {
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json({ page }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(updateCapturePage("page/甲", payload)).resolves.toEqual({ page });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(pagePath, expect.objectContaining({ method: "PATCH", credentials: "include", body }));
  });

  it.each([
    { action: "page-match/confirm", run: () => confirmPageMatch("page/甲", 3, 7), body: '{"page_no":3,"revision":7,"reason":"人工核对页码"}', status: "normalized" },
    { action: "delete", run: () => deleteCapturePage("page/甲", 7, "  移出  "), body: '{"revision":7,"reason":"  移出  "}', status: "deleted" },
    { action: "restore", run: () => restoreCapturePage("page/甲", 7, "  恢复  "), body: '{"revision":7,"reason":"  恢复  "}', status: "needs_review" },
  ])("$action 使用原修订、页码和操作原因", async ({ action, run, body, status }) => {
    const reply = { page: { ...page, status, assigned_page_no: 3 } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply));
    vi.stubGlobal("fetch", fetchMock);

    await expect(run()).resolves.toEqual(reply);
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${pagePath}/${action}`, expect.objectContaining({ method: "POST", credentials: "include", body }));
    const headers = new Headers(fetchMock.mock.calls[0]?.[1]?.headers);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
  });

  it("页修订冲突保留网关错误且只发送一次", async () => {
    const reply = { request_id: "capture-request", error: { code: "capture_revision_conflict", message: "Page changed" } };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply, { status: 409 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(deleteCapturePage("page/甲", 7, "移出")).rejects.toMatchObject({
      status: 409, code: "capture_revision_conflict", requestId: reply.request_id, payload: reply,
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});

describe("答卷身份和拆合卷命令", () => {
  const batchId = "批/次";
  const batchPath = "/api/v1/capture-batches/%E6%89%B9%2F%E6%AC%A1/submissions";
  const studentPath = "/api/v1/submissions/answer%2F1/student-match";
  const base = { id: "answer/1", identity_revision: 8, identity_evidence: { method: "manual_confirmation" } };
  const split = () => splitCaptureSubmission(batchId, base.id, ["page-3", "page-1"], " 原因 ");
  const merge = () => mergeCaptureSubmissions(batchId, base.id, "answer/2", " 合并 ");

  it("学生确认和标记未知使用身份修订号，原样返回未加载页面的回执", async () => {
    const matched = { submission: { ...base, student_id: "student", candidate_no: "001", identity_status: "matched", pages: null } } satisfies Awaited<ReturnType<typeof confirmStudentMatch>>;
    const unknown = { submission: { ...base, identity_status: "unknown", identity_revision: 9, pages: null } } satisfies Awaited<ReturnType<typeof markStudentUnknown>>;
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(matched)).mockResolvedValueOnce(Response.json(unknown));
    vi.stubGlobal("fetch", fetchMock);

    await expect(confirmStudentMatch(base.id, "student", 7)).resolves.toEqual(matched);
    await expect(markStudentUnknown(base.id, 8, " 字迹模糊 ")).resolves.toEqual(unknown);
    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.body])).toEqual([
      [`${studentPath}/confirm`, '{"student_id":"student","revision":7,"reason":"人工核对答卷信息"}'],
      [`${studentPath}/unknown`, '{"revision":8,"reason":" 字迹模糊 "}'],
    ]);
    const keys = fetchMock.mock.calls.map(([, init]) => {
      expect(init).toMatchObject({ method: "POST", credentials: "include" });
      const headers = new Headers(init?.headers);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
      return headers.get("Idempotency-Key");
    });
    expect(keys[0]).not.toBe(keys[1]);
  });

  it("拆合卷保留页序、变更视图和移出来源卷，旧网关仍可返回完整队列", async () => {
    const page = {
      id: "page-3", tenant_id: "tenant", capture_batch_id: batchId, capture_file_id: "file", source_index: 3,
      sequence_no: 3, rotation_degrees: 0, decoded_file_asset_id: "decoded", status: "needs_review", revision: 2,
      page_identity: {}, match_candidates: [{ score: 0.9 }], manual_override: {}, created_at: createdAt,
    };
    const row = { ...base, identity_status: "unassigned" as const, pages: [page] };
    const legacy = { batch_id: batchId, exam_id: examId, submissions: [row], candidates: [] };
    const changed = { ...legacy, view: "changes" as const };
    const separated = { ...changed, submissions: [row, { ...row, id: "answer/2", pages: [{ ...page, id: "page-1" }] }] };
    const merged = { ...changed, removed_submission_id: "answer/2" };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(separated))
      .mockResolvedValueOnce(Response.json(merged)).mockResolvedValueOnce(Response.json(legacy));
    vi.stubGlobal("fetch", fetchMock);

    await expect(split()).resolves.toEqual(separated);
    await expect(merge()).resolves.toEqual(merged);
    await expect(merge()).resolves.toEqual(legacy);
    const mergeRequest = [`${batchPath}/merge?view=changes`, '{"target_submission_id":"answer/1","source_submission_id":"answer/2","reason":" 合并 "}'];
    expect(fetchMock.mock.calls.map(([url, init]) => [url, init?.body])).toEqual([
      [`${batchPath}/split?view=changes`, '{"submission_id":"answer/1","page_ids":["page-3","page-1"],"reason":" 原因 "}'],
      mergeRequest, mergeRequest,
    ]);
    for (const [, init] of fetchMock.mock.calls) {
      expect(init).toMatchObject({ method: "POST", credentials: "include" });
      const headers = new Headers(init?.headers);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    }
  });

  it.each([
    { code: "capture_revision_conflict", run: () => confirmStudentMatch(base.id, "student", 7) },
    { code: "capture_invalid_transition", run: () => markStudentUnknown(base.id, 7, "无法识别") },
    { code: "operation_in_progress", run: split },
    { code: "exam_archived", run: merge },
  ])("命令冲突 $code 交由调用方处理，不重发请求", async ({ code, run }) => {
    const error = { request_id: "request", error: { code, message: "conflict" } };
    const headers = code === "operation_in_progress" ? new Headers({ "Retry-After": "2" }) : undefined;
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(error, { status: 409, headers }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(run()).rejects.toMatchObject({ status: 409, code, requestId: "request", payload: error, retryAfterSeconds: headers ? 2 : undefined });
    expect(fetchMock).toHaveBeenCalledOnce();
  });
});

describe("采集 API 请求契约", () => {
  it("按原分页规则读取采集批次并保留统计", async () => {
    const reply = { batches: [batch], next_cursor: "next+/=", has_more: true };
    const fetchMock = vi.fn<typeof fetch>().mockImplementation(async () => Response.json(reply));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listCaptureBatches(examId, { limit: 0, cursor: "" })).resolves.toEqual(reply);
    await expect(listCaptureBatches(examId, { limit: 30, cursor: reply.next_cursor })).resolves.toEqual(reply);
    expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
      `${examPath}/capture-batches`,
      `${examPath}/capture-batches?limit=30&cursor=next%2B%2F%3D`
    ]);
  });
  it("普通批次创建保留原载荷，允许省略用途、原因和设备", async () => {
    const payload = { name: "采集", source_type: "web_upload", idempotency_key: "initial-command" } satisfies CreateCaptureBatchInput;
    const result = { batch };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(result, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createCaptureBatch(examId, payload)).resolves.toEqual(result);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${examPath}/capture-batches`, expect.objectContaining({
      method: "POST", credentials: "include",
      body: '{"name":"采集","source_type":"web_upload","idempotency_key":"initial-command"}',
    }));
    expect(new Headers(fetchMock.mock.calls[0]?.[1]?.headers).get("Idempotency-Key")).toBe(payload.idempotency_key);
  });

  it("补传创建响应丢失后使用原请求体字节和幂等键重发", async () => {
    const payload = {
      reason: "  补扫漏页  ", name: "二次采集", idempotency_key: "supplement-command",
      purpose: "supplement", source_type: "web_upload", scanner_device: " WIA ",
    } satisfies CreateCaptureBatchInput;
    const result = { batch: { ...batch, purpose: payload.purpose, name: payload.name } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockRejectedValueOnce(new TypeError("connection reset"))
      .mockResolvedValueOnce(Response.json(result, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(createCaptureBatch(examId, payload)).rejects.toThrow("connection reset");
    await expect(createCaptureBatch(examId, payload)).resolves.toEqual(result);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe(`${examPath}/capture-batches`);
      expect(init).toMatchObject({
        method: "POST", credentials: "include",
        body: '{"reason":"  补扫漏页  ","name":"二次采集","idempotency_key":"supplement-command","purpose":"supplement","source_type":"web_upload","scanner_device":" WIA "}',
      });
      const headers = new Headers(init?.headers);
      expect(headers.get("Idempotency-Key")).toBe(payload.idempotency_key);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
    }
  });

  it.each([
    { submissionId: "sub+", studentId: "", query: "submission_id=sub%2B" },
    { submissionId: "", studentId: "student/甲", query: "student_id=student%2F%E7%94%B2" },
    { submissionId: "sub+", studentId: "student/甲", query: "submission_id=sub%2B&student_id=student%2F%E7%94%B2" },
  ])("定位仍使用指定考试和答卷、学生筛选 $query", async ({ submissionId, studentId, query }) => {
    const result = { targets: [{ batch_id: "batch", submission_id: "answer", page_id: "page", candidate_no: "007" }] };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(result));
    vi.stubGlobal("fetch", fetchMock);

    await expect(findCaptureTargets(examId, submissionId, studentId)).resolves.toEqual(result);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      `${examPath}/capture-targets?${query}`,
      expect.objectContaining({ method: "GET", credentials: "include" }),
    );
  });

  it("按原考试和命令键读取回执，保留补传批次信息", async () => {
    const commandId = "original/命令";
    const recoveredBatch = {
      ...batch, name: "补传", purpose: "supplement",
      file_count: 1, page_count: 2, submission_count: 1, normal_count: 0, review_count: 1, failed_count: 0,
    };
    const notAccepted = { command: { command_id: commandId, status: "not_accepted" } };
    const succeeded = { command: { command_id: commandId, status: "succeeded", batch: recoveredBatch } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockResolvedValueOnce(Response.json(notAccepted))
      .mockResolvedValueOnce(Response.json(succeeded));
    vi.stubGlobal("fetch", fetchMock);

    await expect(recoverCaptureBatchCommand(examId, commandId)).resolves.toEqual(notAccepted);
    await expect(recoverCaptureBatchCommand(examId, commandId)).resolves.toEqual(succeeded);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const [path, init] of fetchMock.mock.calls) {
      expect(path).toBe(`${examPath}/capture-batches/commands/original%2F%E5%91%BD%E4%BB%A4`);
      expect(init).toMatchObject({ method: "GET", credentials: "include" });
      expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
    }
  });

  it("保留指定答卷页的质检阈值和后续新增的严重级别", async () => {
    const run = {
      id: "run", submission_id: "answer", submission_page_id: "page/乙", page_no: 2,
      source_file_asset_id: "asset", processing_status: "completed", quality_status: "failed",
      profile_name: "capture", profile_version: "2", metric_schema_version: "1", report_schema_version: "1",
      quality_report: { hard_gates: [{ metric: "focus", threshold: 0 }] },
      quality_issues: [{ code: "focus", severity: "new_level", observed: 0, threshold: { min: 0.4 }, action: "review" }],
      normalization_transform: {}, attempt_no: 1, created_at: createdAt,
    } satisfies ImageQualityRun;
    const result = { runs: [run] };
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(Response.json(result));
    vi.stubGlobal("fetch", fetchMock);

    await expect(listPageQualityRuns(run.submission_page_id)).resolves.toEqual(result);

    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      "/api/v1/submission-pages/page%2F%E4%B9%99/quality-runs",
      expect.objectContaining({ method: "GET", credentials: "include" }),
    );
  });

  it("文件登记响应丢失后，原资产、命令键和组内位置随原批次重发", async () => {
    const fileAssetId = "asset";
    const idempotencyKey = "same-registration";
    const group = {
      upload_group_id: "group", upload_group_file_count: 3,
      upload_group_file_index: 2, pages_per_student: 4,
    };
    const result = { file: { id: "registered-file" } };
    const fetchMock = vi.fn<typeof fetch>()
      .mockRejectedValueOnce(new TypeError("connection reset"))
      .mockResolvedValueOnce(Response.json(result, { status: 201 }));
    vi.stubGlobal("fetch", fetchMock);

    await expect(registerCaptureFile("batch/甲", fileAssetId, idempotencyKey, group)).rejects.toThrow("connection reset");
    await expect(registerCaptureFile("batch/甲", fileAssetId, idempotencyKey, group)).resolves.toEqual(result);

    expect(fetchMock).toHaveBeenCalledTimes(2);
    const transportKeys = fetchMock.mock.calls.map(([path, init]) => {
      expect(path).toBe("/api/v1/capture-batches/batch%2F%E7%94%B2/files");
      expect(init).toMatchObject({
        method: "POST", credentials: "include",
        body: JSON.stringify({ file_asset_id: fileAssetId, idempotency_key: idempotencyKey, ...group }),
      });
      const headers = new Headers(init?.headers);
      expect(headers.get("X-EduGrade-CSRF")).toBe("1");
      expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
      return headers.get("Idempotency-Key");
    });
    expect(new Set(transportKeys).size).toBe(2);
  });
});

describe("采集质检、配准和人工校正的传输契约", () => {
  const id = "图/一";
  const encoded = "%E5%9B%BE%2F%E4%B8%80";
  const run = `page-registration-runs/${encoded}`;
  const correction = `page-registration-corrections/${encoded}`;
  const reason = "  人工复核通过  ";
  const anchors = [{ x: 0, y: 0 }, { x: 1, y: 0 }, { x: 1, y: 1 }, { x: 0, y: 1 }];
  const draft = {
    page_revision: 17,
    source_points: anchors,
    template_points: anchors.map(({ x, y }) => ({ x: 0.1 + x * 0.8, y })),
    advanced_anchor_mode: true,
  };

  it.each([
    { path: `submissions/${encoded}/run-quality-check`, invoke: () => runImageQualityCheck(id), status: 202, reply: { runs: [{ processing_status: "queued" }] } },
    { path: `submissions/${encoded}/process-pages`, invoke: () => processSubmissionPages(id), status: 202, reply: { runs: [] } },
    { path: `submission-pages/${encoded}/quality-override`, invoke: () => overrideCapturePageQuality(id, reason), body: { reason }, status: 200, reply: { page: { id }, registration_runs: [] } },
    { path: `${run}/confirm`, invoke: () => confirmRegistration(id, reason), body: { reason }, status: 200, reply: { run: { match_status: "matched" } } },
    { path: `${run}/retry`, invoke: () => retryRegistration(id), status: 202, reply: { run: { id } } },
    { path: `${run}/corrections`, invoke: () => createRegistrationCorrection(id, draft), body: draft, status: 201, reply: { correction: { source_page_revision: 17, revision: 1 } } },
    { path: `${correction}/preview`, invoke: () => previewRegistrationCorrection(id, 1), body: { revision: 1 }, status: 202, reply: { correction: { status: "queued" } } },
    { path: `${correction}/apply`, invoke: () => applyRegistrationCorrection(id, 3, reason), body: { revision: 3, reason }, status: 200, reply: { correction: { status: "applied" } } },
    { path: `${correction}/undo`, invoke: () => undoRegistrationCorrection(id, 4, reason), body: { revision: 4, reason }, status: 200, reply: { correction: { status: "undone" } } },
  ])("POST $path 保留请求正文和服务端回执", async (entry) => {
    const send = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(entry.reply, { status: entry.status }));
    vi.stubGlobal("fetch", send);
    await expect(entry.invoke()).resolves.toEqual(entry.reply);
    expect(send).toHaveBeenCalledExactlyOnceWith(`/api/v1/${entry.path}`, expect.objectContaining({ method: "POST", credentials: "include" }));
    const init = send.mock.calls[0]?.[1];
    const headers = new Headers(init?.headers);
    expect(init?.body).toBe("body" in entry ? JSON.stringify(entry.body) : undefined);
    expect(headers.has("Content-Type")).toBe("body" in entry);
    expect(headers.get("Idempotency-Key")).toMatch(/^[0-9a-f-]{36}$/);
    expect(headers.get("X-EduGrade-CSRF")).toBe("1");
  });

  it.each([
    { path: `${run}/correction-context`, invoke: getRegistrationCorrectionContext, reply: { context: { page_revision: 17 } } },
    { path: correction, invoke: getRegistrationCorrection, reply: { correction: { revision: 3, validation_report: { coverage: 0.9 } } } },
  ])("GET $path 保留修订信息且不生成写入键", async ({ path, invoke, reply }) => {
    const send = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply));
    vi.stubGlobal("fetch", send);
    await expect(invoke(id)).resolves.toEqual(reply);
    expect(send).toHaveBeenCalledExactlyOnceWith(`/api/v1/${path}`, expect.objectContaining({ method: "GET", credentials: "include" }));
    expect(new Headers(send.mock.calls[0]?.[1]?.headers).has("Idempotency-Key")).toBe(false);
  });

  it("应用校正遇到修订冲突时透传原错误，不自动改用新修订重发", async () => {
    const reply = { request_id: "apply-request", error: { code: "capture_revision_conflict", message: "refresh and retry" } };
    const send = vi.fn<typeof fetch>().mockResolvedValueOnce(Response.json(reply, { status: 409 }));
    vi.stubGlobal("fetch", send);
    await expect(applyRegistrationCorrection(id, 3, reason)).rejects.toMatchObject({
      status: 409, code: reply.error.code, requestId: reply.request_id, payload: reply,
    });
    expect(send).toHaveBeenCalledTimes(1);
  });
});
