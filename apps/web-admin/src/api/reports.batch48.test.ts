// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { exportLearningReport, exportLearningReportAsync, getGradingQualityReport, getReportOverview, listClassReports, listQuestionReports } from "./reports";
import { setBusinessCommandScope } from "./businessCommand";
import { ApiClientError } from "./client";

const api = vi.hoisted(() => ({ request: vi.fn(), requestBlob: vi.fn() }));
vi.mock("./client", async (original) => ({
  ...await original<typeof import("./client")>(),
  apiClient: api,
}));

function blobBytes(blob: Blob): Promise<number[]> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(Array.from(new Uint8Array(reader.result as ArrayBuffer)));
    reader.onerror = () => reject(reader.error);
    reader.readAsArrayBuffer(blob);
  });
}

describe("学情报告查询", () => {
  beforeEach(() => vi.resetAllMocks());

  const overview = {
    overview: {
      exam_id: "exam/one", student_count: 0, published_count: 0,
      empty: { empty: true, reason: "no_published_grades" },
      stats: { count: 0, average: 0, highest: 0, lowest: 0, median: 0, stddev: 0, pass_rate: 0, excellent_rate: 0, distribution: null },
      class_comparisons: null, question_score_rates: null
    }
  } satisfies Awaited<ReturnType<typeof getReportOverview>>;
  const questions = {
    questions: [{ question_id: "q", question_no: "1", question_type: "single_choice", max_score: 2, average_score: 1,
      score_rate: 0.5, correct_rate: 0.5, difficulty: 0.5, discrimination: -0.1, knowledge_points: null }]
  } satisfies Awaited<ReturnType<typeof listQuestionReports>>;
  const unavailable = { available: false, value: 0 };
  const gradingQuality = {
    grading_quality: {
      exam_id: "exam/one", total_segments: 0, ai_grade_count: 0, ai_accepted_count: 0,
      ai_adoption_rate: { ...unavailable, reason: "no_ai_adoption_evidence" },
      human_comparable_count: 0, human_modified_count: 0, human_modification_rate: unavailable,
      double_mark_session_count: 0, average_double_mark_diff: unavailable, max_double_mark_diff: unavailable,
      arbitration_count: 0, ocr_task_count: 0, ocr_failed_count: 0, ocr_failure_rate: unavailable,
      low_confidence_review_count: 0
    }
  } satisfies Awaited<ReturnType<typeof getGradingQualityReport>>;

  it.each([
    { kind: "overview", read: getReportOverview, response: overview },
    { kind: "classes", read: listClassReports, response: { classes: [] } },
    { kind: "questions", read: listQuestionReports, response: questions },
    { kind: "grading-quality", read: getGradingQualityReport, response: gradingQuality }
  ])("$kind 使用普通 GET 并保留网关响应", async ({ kind, read, response }) => {
    api.request.mockResolvedValueOnce(response);

    await expect(read("exam/one")).resolves.toBe(response);
    expect(api.request).toHaveBeenCalledExactlyOnceWith(`/api/v1/exams/exam%2Fone/reports/${kind}`, { method: "GET", signal: undefined });
    api.request.mockClear().mockResolvedValueOnce(response);
    const { signal } = new AbortController();
    await expect(read("exam/one", signal)).resolves.toBe(response);
    expect(api.request).toHaveBeenCalledExactlyOnceWith(`/api/v1/exams/exam%2Fone/reports/${kind}`, { method: "GET", signal });
    expect(api.requestBlob).not.toHaveBeenCalled();
  });

  it.each([
    [401, "unauthenticated"], [403, "access_scope_forbidden"], [404, "report_resource_not_found"], [500, "report_operation_failed"]
  ] as const)("保留报表错误 %i %s", async (status, code) => {
    const failure = new ApiClientError(status, code, "读取报告失败", { request_id: "report-request" });
    api.request.mockRejectedValueOnce(failure);

    await expect(getReportOverview("exam")).rejects.toBe(failure);
    expect(api.request).toHaveBeenCalledTimes(1);
  });
});

describe("报表下载与真实命令恢复入口", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.resetAllMocks();
    setBusinessCommandScope("school", "teacher");
  });
  afterEach(() => setBusinessCommandScope("", ""));

  function pending(content: string) {
    localStorage.setItem("business-command:school:teacher:report.export:exam", JSON.stringify({ id: "command" }));
    api.request.mockResolvedValue({ command_id: "command", status: "succeeded", result: {
      Content: content, ContentType: "application/octet-stream", Filename: "成绩报表.bin", Watermark: "school:teacher",
    } });
  }

  it("首次下载保留 Blob 并发送考试路径和命令 ID", async () => {
    const download = { blob: new Blob(["report"]), contentType: "text/plain", filename: "report.txt", watermark: "school" };
    api.requestBlob.mockResolvedValue(download);
    expect(await exportLearningReport("exam/one")).toBe(download);
    expect(api.requestBlob).toHaveBeenCalledWith("/api/v1/exams/exam%2Fone/reports/export", {
      method: "POST", headers: { "Idempotency-Key": expect.any(String) },
    });
    expect(api.request).not.toHaveBeenCalled();
  });

  it("成功回执还原全部字节和元数据，不重新提交导出", async () => {
    const bytes = Array.from({ length: 256 }, (_, index) => index);
    pending(btoa(String.fromCharCode(...bytes)));
    const result = await exportLearningReport("exam");
    expect(await blobBytes(result.blob)).toEqual(bytes);
    expect(result).toMatchObject({ contentType: "application/octet-stream", filename: "成绩报表.bin", watermark: "school:teacher" });
    expect(api.request).toHaveBeenCalledWith("/api/v1/report-commands/command", expect.objectContaining({ method: "GET" }));
    expect(api.requestBlob).not.toHaveBeenCalled();
    expect(localStorage.getItem("business-command:school:teacher:report.export:exam")).toBeNull();
  });

  it("空文件回执仍可还原为零字节 Blob", async () => {
    pending("");
    expect((await exportLearningReport("exam")).blob.size).toBe(0);
    expect(api.requestBlob).not.toHaveBeenCalled();
  });

  it("损坏的 Base64 保留原命令记录且不重新导出", async () => {
    pending("%invalid%");
    await expect(exportLearningReport("exam")).rejects.toThrow();
    expect(api.requestBlob).not.toHaveBeenCalled();
    expect(localStorage.getItem("business-command:school:teacher:report.export:exam")).toBe(JSON.stringify({ id: "command" }));
  });

  it("产物下载中断后只恢复同一任务，通过同源路径下载", async () => {
    const signal = new AbortController().signal;
    const attempt = { idempotencyKey: "same-key" };
    const receipt = { export_id: "export-1", status: "succeeded", download_url: "https://other.invalid/file" };
    const download = { blob: new Blob(["report"]), filename: "report.csv" };
    api.request.mockResolvedValue(receipt);
    api.requestBlob.mockRejectedValueOnce(new Error("下载中断")).mockResolvedValueOnce(download);
    await expect(exportLearningReportAsync("exam", attempt, signal)).rejects.toThrow("下载中断");
    await expect(exportLearningReportAsync("exam", attempt, signal)).resolves.toBe(download);
    expect(api.request.mock.calls.map(([path]) => path)).toEqual([
      "/api/v1/exams/exam/report-exports", "/api/v1/exams/exam/report-exports/export-1"
    ]);
    expect(api.request.mock.calls[0][1]).toMatchObject({ headers: { "Idempotency-Key": "same-key" }, signal, redirect: "error" });
    expect(api.requestBlob.mock.calls.map(([path]) => path)).toEqual(Array(2).fill("/api/v1/exams/exam/report-exports/export-1/download"));
  });

  it("升级后先恢复该考试尚未结清的旧命令", async () => {
    pending(btoa("report"));
    const result = await exportLearningReportAsync("exam", { idempotencyKey: "new-key" }, new AbortController().signal);
    expect(await blobBytes(result.blob)).toEqual(Array.from("report", character => character.charCodeAt(0)));
    expect(api.request.mock.calls.map(([path]) => path)).toEqual(["/api/v1/report-commands/command"]);
    expect(api.requestBlob).not.toHaveBeenCalled();
  });

  it("异步回包中断后，另一页面留下的旧命令不会接管原作业", async () => {
    const attempt = { idempotencyKey: "same-key" };
    const signal = new AbortController().signal;
    const download = { blob: new Blob(["new report"]), filename: "report.csv" };
    api.request.mockRejectedValueOnce(new Error("异步回包中断"));
    await expect(exportLearningReportAsync("exam", attempt, signal)).rejects.toThrow("异步回包中断");

    pending(btoa("old report"));
    api.request.mockResolvedValueOnce({ export_id: "export-1", status: "succeeded" });
    api.requestBlob.mockResolvedValueOnce(download);

    await expect(exportLearningReportAsync("exam", attempt, signal)).resolves.toBe(download);
    expect(api.request.mock.calls.map(([path]) => path)).toEqual(Array(2).fill("/api/v1/exams/exam/report-exports"));
    expect(api.requestBlob.mock.calls.map(([path]) => path)).toEqual(["/api/v1/exams/exam/report-exports/export-1/download"]);
    expect(localStorage.getItem("business-command:school:teacher:report.export:exam")).not.toBeNull();
  });

  it("同步报表回包丢失且另一页面清理本地记录后，仍恢复原命令", async () => {
    const attempt = { idempotencyKey: "async-key" };
    const signal = new AbortController().signal;
    const key = "business-command:school:teacher:report.export:exam";
    api.request.mockRejectedValueOnce(new ApiClientError(404, "route_not_found", "接口不存在"));
    api.requestBlob.mockRejectedValueOnce(new Error("同步回包丢失"));
    await expect(exportLearningReportAsync("exam", attempt, signal)).rejects.toThrow("同步回包丢失");

    const { id } = JSON.parse(localStorage.getItem(key)!);
    const receipt = { command_id: id, status: "succeeded", result: {
      Content: btoa("old report"), ContentType: "text/csv", Filename: "old.csv",
    } };
    localStorage.removeItem(key);
    api.request.mockResolvedValue(receipt);

    await expect(exportLearningReportAsync("exam", attempt, signal)).resolves.toMatchObject({ filename: "old.csv" });
    await expect(exportLearningReportAsync("exam", attempt, signal)).resolves.toMatchObject({ filename: "old.csv" });
    expect(api.request.mock.calls.map(([path]) => path)).toEqual([
      "/api/v1/exams/exam/report-exports", `/api/v1/report-commands/${id}`, `/api/v1/report-commands/${id}`,
    ]);
    expect(api.requestBlob).toHaveBeenCalledExactlyOnceWith("/api/v1/exams/exam/reports/export", {
      method: "POST", headers: { "Idempotency-Key": id },
    });
    expect(localStorage.getItem(key)).toBeNull();
  });

  it("恢复存量报表命令中断后，重试不会接管或清理另一笔命令", async () => {
    const attempt = { idempotencyKey: "async-key" };
    const signal = new AbortController().signal;
    const key = "business-command:school:teacher:report.export:exam";
    pending(btoa("old report"));
    api.request.mockRejectedValueOnce(new Error("旧命令回执丢失"));
    await expect(exportLearningReportAsync("exam", attempt, signal)).rejects.toThrow("旧命令回执丢失");

    const replacement = JSON.stringify({ id: "another-command" });
    localStorage.setItem(key, replacement);
    api.request.mockResolvedValueOnce({ command_id: "another-command", status: "processing" });
    // 新命令已有进行中的恢复请求，重试旧命令也不能合流到新请求。
    const newerRecovery = expect(exportLearningReport("exam")).rejects.toMatchObject({ code: "operation_in_progress" });

    await expect(exportLearningReportAsync("exam", attempt, signal)).resolves.toMatchObject({ filename: "成绩报表.bin" });
    await newerRecovery;
    expect(api.request.mock.calls.map(([path]) => path)).toEqual([
      "/api/v1/report-commands/command", "/api/v1/report-commands/another-command", "/api/v1/report-commands/command",
    ]);
    expect(api.requestBlob).not.toHaveBeenCalled();
    expect(localStorage.getItem(key)).toBe(replacement);
  });

  it("服务端明确未受理时清理原记录，再次点击可创建新的同步命令", async () => {
    const attempt = { idempotencyKey: "async-key" };
    const signal = new AbortController().signal;
    pending(btoa("old report"));
    api.request.mockResolvedValueOnce({ command_id: "command", status: "not_accepted" });
    const pendingRecovery = expect(exportLearningReport("exam")).rejects.toMatchObject({ code: "command_not_accepted" });
    await expect(exportLearningReportAsync("exam", attempt, signal)).rejects.toMatchObject({ code: "command_not_accepted" });
    await pendingRecovery;
    expect(localStorage.getItem("business-command:school:teacher:report.export:exam")).toBeNull();

    const download = { blob: new Blob(["new report"]), filename: "new.csv" };
    api.requestBlob.mockResolvedValueOnce(download);
    await expect(exportLearningReportAsync("exam", attempt, signal)).resolves.toBe(download);
    expect(api.request.mock.calls.map(([path]) => path)).toEqual(["/api/v1/report-commands/command"]);
    expect(api.requestBlob.mock.calls[0][1].headers["Idempotency-Key"]).not.toBe("command");
  });

  it("仅在网关没有新提交路由时使用旧入口", async () => {
    const signal = new AbortController().signal;
    const download = { blob: new Blob(["report"]) };
    const notFound = new ApiClientError(404, "report_export_not_found", "找不到考试");
    api.request.mockRejectedValueOnce(notFound).mockRejectedValueOnce(new ApiClientError(404, "route_not_found", "接口不存在"));
    api.requestBlob.mockResolvedValueOnce(download);
    await expect(exportLearningReportAsync("exam", { idempotencyKey: "first" }, signal)).rejects.toBe(notFound);
    expect(api.requestBlob).not.toHaveBeenCalled();
    await expect(exportLearningReportAsync("exam", { idempotencyKey: "second" }, signal)).resolves.toBe(download);
    expect(api.requestBlob.mock.calls.map(([path]) => path)).toEqual(["/api/v1/exams/exam/reports/export"]);
  });

  it("作业回执返回前切换账号会阻止使用后来会话下载", async () => {
    api.request.mockImplementationOnce(async () => {
      setBusinessCommandScope("school", "another-teacher");
      return { export_id: "export-1", status: "succeeded" };
    });
    await expect(exportLearningReportAsync("exam", { idempotencyKey: "key" }, new AbortController().signal)).rejects.toThrow("登录状态已变化");
    expect(api.requestBlob).not.toHaveBeenCalled();
  });
});
