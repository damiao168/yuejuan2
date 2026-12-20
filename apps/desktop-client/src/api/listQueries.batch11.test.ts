import { describe, expect, it, vi } from "vitest";
import { DesktopApiClient } from "./client";
import { getCaptureBatchProgress, getCaptureScanContext, listCaptureBatches, listCaptureBatchFiles, listCaptureBatchSubmissions, listExams } from "./exams";
import { listReviewTasks } from "./review";
import { getSubmissionImageQuality, runSubmissionQualityCheck } from "./submissions";

describe("考试查询参数", () => {
  it.each([
    { name: "省略筛选时没有问号", filter: undefined, url: "/api/v1/exams" },
    { name: "空筛选值不写入查询", filter: { status: "", school_id: "" }, url: "/api/v1/exams" },
    { name: "只保留状态", filter: { status: "ready" }, url: "/api/v1/exams?status=ready" },
    { name: "状态和学校保持顺序与编码", filter: { status: "ready", school_id: "school/a b" }, url: "/api/v1/exams?status=ready&school_id=school%2Fa+b" },
  ])("$name", async ({ filter, url }) => {
    const client = new DesktopApiClient({ baseUrl: "https://grading.example.edu" });
    const response = { exams: [] };
    const request = vi.spyOn(client, "request").mockResolvedValue(response);
    expect(await listExams(client, filter)).toBe(response);
    expect(request).toHaveBeenCalledExactlyOnceWith(url, expect.objectContaining({ method: "GET" }));
  });
});

it("读取考试采集批次并保留空列表和末页游标", async () => {
  const client = new DesktopApiClient({ baseUrl: "https://grading.example.edu" });
  const response = { batches: [], has_more: false, next_cursor: "" };
  const request = vi.spyOn(client, "request").mockResolvedValue(response);

  expect(await listCaptureBatches(client, "exam/1")).toBe(response);
  expect(request).toHaveBeenCalledExactlyOnceWith("/api/v1/exams/exam%2F1/capture-batches?limit=100", expect.objectContaining({ method: "GET" }));
});

it("分别读取答卷图像状态和发送无正文的完整性检查", async () => {
  const client = new DesktopApiClient({ baseUrl: "https://grading.example.edu" });
  const detail = { submission: { id: "answer/1", quality_status: "unchecked", quality_issues: null } };
  const check = { result: { valid: true, issues: [] } };
  const request = vi.spyOn(client, "request").mockResolvedValueOnce(detail).mockResolvedValueOnce(check);

  expect(await getSubmissionImageQuality(client, "answer/1")).toBe(detail);
  expect(await runSubmissionQualityCheck(client, "answer/1")).toBe(check);
  expect(request.mock.calls).toEqual([
    ["/api/v1/submissions/answer%2F1", { method: "GET", signal: undefined }],
    ["/api/v1/submissions/answer%2F1/quality-check", { method: "POST", signal: undefined }],
  ]);
});

it("requests the compact scan view and bounds each batch list independently", async () => {
  const client = new DesktopApiClient({ baseUrl: "https://grading.example.edu" });
  const request = vi.spyOn(client, "request").mockResolvedValue({});
  request.mockResolvedValueOnce({ batch: { id: "id/1" }, has_pending_files: false });
  await expect(getCaptureBatchProgress(client, "id/1")).resolves.toEqual({ batch: { id: "id/1" }, has_pending_files: false });
  await listCaptureBatchFiles(client, "id/1", "next/1");
  await listCaptureBatchSubmissions(client, "id/1", { cursor: "next/2" });
  await listCaptureBatchSubmissions(client, "id/1", { submissionId: "answer" });
  expect(request.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/capture-batches/id%2F1?view=scan-progress",
    "/api/v1/capture-batches/id%2F1/files?limit=20&cursor=next%2F1",
    "/api/v1/capture-batches/id%2F1/submissions?limit=20&cursor=next%2F2",
    "/api/v1/capture-batches/id%2F1/submissions?limit=20&submission_id=answer",
  ]);
});

it("reads the scan context for the encoded batch without changing the response", async () => {
  const client = new DesktopApiClient({ baseUrl: "https://grading.example.edu" });
  const response = {
    batch: { id: "id/1", exam_id: "exam-1", file_count: 0, page_count: 0 },
    exam: { id: "exam-1", name: "期中考试", subject: "math" },
    template_status: "missing",
  };
  const request = vi.spyOn(client, "request").mockResolvedValue(response);
  expect(await getCaptureScanContext(client, "id/1")).toBe(response);
  expect(request).toHaveBeenCalledExactlyOnceWith("/api/v1/capture-batches/id%2F1/scan-context", expect.objectContaining({ method: "GET" }));
});

it("rejects an older gateway response that omits the pending-file flag", async () => {
  const client = new DesktopApiClient({ baseUrl: "https://grading.example.edu" });
  vi.spyOn(client, "request").mockResolvedValue({ batch: { id: "id/1" }, files: [] });
  await expect(getCaptureBatchProgress(client, "id/1")).rejects.toMatchObject({
    code: "capture_progress_unavailable",
    message: "服务器未返回扫描进度，请确认网关版本后重试。",
  });
});

describe("阅卷任务查询参数", () => {
  it.each([
    { name: "省略筛选时没有问号", filter: undefined, url: "/api/v1/review-tasks" },
    { name: "空筛选值不写入查询", filter: { status: "", assigned_to: "" }, url: "/api/v1/review-tasks" },
    { name: "只保留阅卷人", filter: { assigned_to: "teacher-1" }, url: "/api/v1/review-tasks?assigned_to=teacher-1" },
    { name: "状态和阅卷人保持顺序与编码", filter: { status: "in progress", assigned_to: "teacher/a b" }, url: "/api/v1/review-tasks?status=in+progress&assigned_to=teacher%2Fa+b" },
  ])("$name", async ({ filter, url }) => {
    const client = new DesktopApiClient({ baseUrl: "https://grading.example.edu" });
    const response = { tasks: [] };
    const request = vi.spyOn(client, "request").mockResolvedValue(response);
    expect(await listReviewTasks(client, filter)).toBe(response);
    expect(request).toHaveBeenCalledTimes(1);
    expect(request).toHaveBeenCalledWith(url, expect.objectContaining({ method: "GET" }));
  });
});
