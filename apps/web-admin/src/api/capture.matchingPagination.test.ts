import { beforeEach, describe, expect, it, vi } from "vitest";
import { getMatchingQueue, listMatchingCandidates } from "./capture";

const { request } = vi.hoisted(() => ({ request: vi.fn() }));
vi.mock("./client", () => ({ apiClient: { request } }));

const legacy = { batch_id: "batch", exam_id: "exam", submissions: [], candidates: [] };

beforeEach(() => request.mockReset());

describe("匹配工作区分页请求", () => {
  it("按批次读取首屏摘要，确认网关回显视图与续页", async () => {
    request.mockResolvedValue({
      view: "submissions", batch_id: "batch", exam_id: "exam", next_cursor: "next", has_more: true,
      submissions: [{ id: "submission", identity_status: "matched", identity_revision: 7, student_name: "冻结姓名", page_count: 9 }],
    });
    const signal = new AbortController().signal;
    const first = await getMatchingQueue("batch", signal);
    expect(request).toHaveBeenCalledWith("/api/v1/capture-batches/batch/matching-queue?view=submissions&limit=20", { method: "GET", signal });
    expect(first.submissions[0]).toMatchObject({ student_name: "冻结姓名", page_count: 9, pages: [] });
    expect(first.pagination?.nextCursor).toBe("next");
    await expect(getMatchingQueue("batch", signal, { cursor: "next" })).rejects.toThrow("答卷分页响应不完整");
  });

  it("旧网关完整响应可用于首屏，续页不能退回整批读取", async () => {
    request.mockResolvedValue(legacy);
    await expect(getMatchingQueue("batch")).resolves.toBe(legacy);
    await expect(getMatchingQueue("batch", undefined, { cursor: "next" })).rejects.toThrow("答卷分页响应不完整");
    await expect(getMatchingQueue("batch", undefined, { submission_id: "answer" })).rejects.toThrow("答卷分页响应不完整");
    await expect(listMatchingCandidates("batch", { limit: 20, submission_id: "answer" })).rejects.toThrow("学生候选分页响应不完整");
  });

  it("完整队列只过滤非对象模板候选，保留身份依据和冻结名册", async () => {
    const candidate = { template_name: "模板", score: 0.8 };
    const page = { id: "page", match_candidates: [null, candidate, "旧值", []] };
    const submission = { id: "answer", identity_status: "matched", identity_revision: 4, identity_evidence: { method: "manual_confirmation" } };
    const queue = { ...legacy, candidates: [{ id: "student", name: "冻结姓名" }], submissions: [{ ...submission, pages: [page] }] };
    request.mockResolvedValue(queue);

    await expect(getMatchingQueue("batch")).resolves.toEqual({
      ...queue, submissions: [{ ...submission, pages: [{ ...page, match_candidates: [candidate] }] }],
    });
    expect(page.match_candidates).toHaveLength(4);
  });

  it("精确定位答卷保留路径和参数边界，拒绝缺少页数的摘要", async () => {
    request.mockResolvedValue({
      view: "submissions", batch_id: "batch/甲", exam_id: "exam", next_cursor: "", has_more: false,
      submissions: [{ id: "a/b +", identity_status: "matched", identity_revision: 3 }],
    });
    const signal = new AbortController().signal;
    await expect(getMatchingQueue("batch/甲", signal, { submission_id: "a/b +" })).rejects.toThrow("答卷分页响应不完整");
    expect(request).toHaveBeenCalledExactlyOnceWith(
      "/api/v1/capture-batches/batch%2F%E7%94%B2/matching-queue?view=submissions&limit=20&submission_id=a%2Fb+%2B",
      { method: "GET", signal },
    );
  });

  it("候选查询带选中答卷与字面搜索，批次不一致时拒绝使用返回内容", async () => {
    request.mockResolvedValue({ view: "candidates", batch_id: "other", exam_id: "exam", candidates: [], next_cursor: "", has_more: false });
    await expect(listMatchingCandidates("batch", { submission_id: "answer", limit: 20, search: "%_+", cursor: "next" }))
      .rejects.toThrow("学生候选分页响应不完整");
    expect(request).toHaveBeenCalledWith(
      "/api/v1/capture-batches/batch/matching-queue?view=candidates&submission_id=answer&limit=20&search=%25_%2B&cursor=next",
      { method: "GET", signal: undefined },
    );
  });

  it("候选分页沿用默认页大小，传递取消信号并拒绝重复游标", async () => {
    const result = {
      view: "candidates", batch_id: "batch", exam_id: "exam", next_cursor: "next", has_more: true,
      candidates: [{ id: "student", name: "冻结姓名", student_no: "01", class_id: "class", class_name: "一班" }],
    };
    request.mockResolvedValue(result);
    const signal = new AbortController().signal;
    await expect(listMatchingCandidates("batch", { submission_id: "answer", limit: 0, search: "" }, signal)).resolves.toEqual(result);
    expect(request).toHaveBeenCalledExactlyOnceWith(
      "/api/v1/capture-batches/batch/matching-queue?view=candidates&submission_id=answer",
      { method: "GET", signal },
    );
    await expect(listMatchingCandidates("batch", { submission_id: "answer", limit: 0, cursor: "next" })).rejects.toThrow("学生候选分页响应不完整");
  });
});
