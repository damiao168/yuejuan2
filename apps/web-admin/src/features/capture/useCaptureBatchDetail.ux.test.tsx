// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useCaptureBatchDetail } from "./useCaptureBatchDetail";
import type { CaptureBatchWorkbench, MatchingQueue, MatchingSubmission } from "../../api/capture";

const mocks = vi.hoisted(() => ({ detail: vi.fn(), matching: vi.fn() }));
vi.mock("../../api/capture", () => ({ getCaptureBatchWorkbench: mocks.detail, getMatchingQueue: mocks.matching }));
const detail = (id: string) => ({ batch: { id, failed_count: 0, review_count: 0 } }) as CaptureBatchWorkbench;
const queue = (id: string): MatchingQueue => ({ batch_id: id, exam_id: "exam", submissions: [], candidates: [] });
const submission = (id: string, revision = 1): MatchingSubmission => ({
  id, identity_status: "unassigned", identity_revision: revision, identity_evidence: {}, pages: [],
});
const setBatches = vi.fn(); const setTab = vi.fn();

describe("采集批次读取绑定当前对象", () => {
  let root: ReturnType<typeof createRoot> | undefined;
  let value: ReturnType<typeof useCaptureBatchDetail>;
  function Harness({ id, tab, activeTab, linked }: { id: string; tab?: string; activeTab: string; linked?: string }) {
    value = useCaptureBatchDetail(setBatches, setTab, id, activeTab, tab, linked);
    return null;
  }
  afterEach(async () => { await act(async () => root?.unmount()); root = undefined; vi.resetAllMocks(); });
  async function render(id: string, tab?: string, activeTab = "matching", linked?: string) {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    root ??= createRoot(document.createElement("div"));
    await act(async () => root!.render(<Harness id={id} tab={tab} activeTab={activeTab} linked={linked} />));
  }

  it("新批次失败不能保留旧摘要或匹配队列，且支持重试", async () => {
    await render("old"); mocks.detail.mockResolvedValueOnce(detail("old")); mocks.matching.mockResolvedValueOnce(queue("old"));
    await act(async () => { await value.loadDetail("old"); await value.loadMatching("old"); });
    await render("new"); expect(value.detail).toBeUndefined(); expect(value.matching).toBeUndefined();
    mocks.detail.mockRejectedValueOnce(new Error("网络断开")); mocks.matching.mockRejectedValueOnce(new Error("名册断开"));
    await act(async () => { await value.loadDetail("new"); await value.loadMatching("new"); });
    expect(value.detailError).toBe("网络断开"); expect(value.matchingError).toBe("名册断开"); expect(value.detailLoading).toBe(false);
    mocks.detail.mockResolvedValueOnce(detail("new")); await act(async () => { await value.loadDetail("new"); });
    expect(value.detail?.batch.id).toBe("new"); expect(value.detailError).toBeUndefined();
  });

  it("旧请求晚回不能覆盖新批次；旧批次刷新不会启动新请求", async () => {
    await render("old"); let finish!: (result: CaptureBatchWorkbench) => void;
    mocks.detail.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    let pending!: Promise<void>; await act(async () => { pending = value.loadDetail("old"); });
    await render("new"); mocks.detail.mockResolvedValueOnce(detail("new"));
    await act(async () => { await value.loadDetail("new"); finish(detail("old")); await pending; await value.loadDetail("old", true); });
    expect(value.detail?.batch.id).toBe("new"); expect(mocks.detail).toHaveBeenCalledTimes(2);
  });

  it("同批次后台刷新失败保留已读事实并显示刷新错误", async () => {
    await render("same"); mocks.detail.mockResolvedValueOnce(detail("same"));
    await act(async () => { await value.loadDetail("same"); });
    mocks.detail.mockRejectedValueOnce(new Error("刷新失败")); await act(async () => { await value.loadDetail("same", true); });
    expect(value.detail?.batch.id).toBe("same"); expect(value.detailError).toBe("刷新失败");
  });

  it("仅学生匹配标签允许整批读取匹配队列，切出后晚回结果被丢弃", async () => {
    await render("same", undefined, "files");
    await act(async () => value.loadMatching("same"));
    expect(mocks.matching).not.toHaveBeenCalled();
    await render("same");
    let finish!: (result: MatchingQueue) => void;
    mocks.matching.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    let pending!: Promise<void>;
    await act(async () => { pending = value.loadMatching("same"); });
    await render("same", undefined, "image-quality");
    await act(async () => { finish(queue("same")); await pending; });
    await render("same");
    expect(value.matching).toBeUndefined();
  });

  it("局部拆合卷响应只更新变动答卷，保留冻结名册；旧网关仍可返回完整队列", async () => {
    await render("same");
    const original = {
      ...queue("same"),
      candidates: [{ id: "student", name: "学生", student_no: "01", class_id: "class", class_name: "一班" }],
      submissions: [submission("a"), submission("other")],
    };
    mocks.matching.mockResolvedValueOnce(original);
    await act(async () => value.loadMatching("same"));
    await act(async () => value.applyMatchingOrganization("same", {
      ...queue("same"),
      view: "changes",
      submissions: [submission("a", 2), submission("new")],
    }));
    expect(value.matching?.submissions).toEqual([submission("a", 2), submission("new"), submission("other")]);
    expect(value.matching?.candidates).toBe(original.candidates);
    await act(async () => value.applyMatchingOrganization("same", {
      ...queue("same"),
      view: "changes",
      removed_submission_id: "new",
      submissions: [submission("a", 3)],
    }));
    expect(value.matching?.submissions).toEqual([submission("a", 3), submission("other")]);
    expect(value.matching?.candidates).toBe(original.candidates);
    const legacy = { ...original, submissions: [submission("a", 4)] };
    await act(async () => value.applyMatchingOrganization("same", legacy));
    expect(value.matching).toBe(legacy);
    expect(mocks.matching).toHaveBeenCalledTimes(1);
  });

  it("拆合卷期间触发的读取不会覆盖确认后的队列", async () => {
    await render("same");
    mocks.matching.mockResolvedValueOnce({ ...queue("same"), submissions: [submission("a")] });
    await act(async () => value.loadMatching("same"));
    const apply = value.applyMatchingOrganization;
    let finish!: (result: MatchingQueue) => void;
    mocks.matching.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    let pending!: Promise<void>;
    await act(async () => { pending = value.loadMatching("same"); });
    const latest = { ...queue("same"), submissions: [submission("a", 2), submission("new"), submission("concurrent")] };
    mocks.matching.mockResolvedValueOnce(latest);
    await act(async () => apply("same", {
      ...queue("same"),
      view: "changes",
      submissions: [submission("a", 2), submission("new")],
    }));
    await act(async () => { finish(queue("same")); await pending; });
    expect(value.matching).toBe(latest);
    expect(mocks.matching).toHaveBeenCalledTimes(3);
  });

  it("深链定向读取，续页与操作更新保留已载入答卷和游标", async () => {
    const page = (items: MatchingSubmission[], nextCursor = ""): MatchingQueue => ({
      ...queue("same"), submissions: items, pagination: { nextCursor, revision: 0 },
    });
    await render("same", "matching", "matching", "deep");
    mocks.matching.mockResolvedValueOnce(page([submission("a")], "next"))
      .mockResolvedValueOnce(page([submission("deep")]))
      .mockResolvedValueOnce(page([submission("b"), submission("deep")], "tail"));
    await act(async () => value.loadMatching("same"));
    expect(mocks.matching.mock.calls.map(call => call[2])).toEqual([undefined, { submission_id: "deep" }]);
    expect(value.matching?.pagination?.nextCursor).toBe("next");
    await act(async () => value.loadMoreMatching());
    expect(mocks.matching.mock.lastCall?.[2]).toEqual({ cursor: "next" });
    expect(value.matching?.submissions.map(item => item.id)).toEqual(["a", "b", "deep"]);
    await act(async () => value.applyMatchingOrganization("same", {
      ...queue("same"), view: "changes", removed_submission_id: "b", submissions: [submission("deep", 2)],
    }));
    expect(value.matching?.submissions.map(item => [item.id, item.identity_revision])).toEqual([["a", 1], ["deep", 2]]);
    expect(value.matching?.pagination).toEqual({ nextCursor: "tail", revision: 1 });
    mocks.matching.mockResolvedValueOnce(page([submission("deep", 3)]));
    await act(async () => value.loadMatching("same", "deep"));
    expect(mocks.matching.mock.lastCall?.[2]).toEqual({ submission_id: "deep" });
    expect(value.matching?.submissions.map(item => [item.id, item.identity_revision])).toEqual([["a", 1], ["deep", 3]]);
    expect(value.matching?.pagination).toEqual({ nextCursor: "tail", revision: 2 });
  });

  it("切批次后，迟到的下一页不会恢复旧答卷", async () => {
    await render("old");
    mocks.matching.mockResolvedValueOnce({ ...queue("old"), pagination: { revision: 0, nextCursor: "old-next" } });
    await act(async () => value.loadMatching("old"));
    let finish!: (result: MatchingQueue) => void;
    mocks.matching.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    let pending!: Promise<void>;
    await act(async () => { pending = value.loadMoreMatching(); });
    await render("new");
    mocks.matching.mockResolvedValueOnce({ ...queue("new"), submissions: [submission("new-answer")] });
    await act(async () => value.loadMatching("new"));
    await act(async () => { finish({ ...queue("old"), pagination: { revision: 0, nextCursor: "" }, submissions: [submission("late")] }); await pending; });
    expect(value.matching?.submissions.map(item => item.id)).toEqual(["new-answer"]);
  });

  it("定位到质检页时不被批次问题抢走标签，后台刷新不再次切换用户标签", async () => {
    await render("same", "image-quality"); mocks.detail.mockResolvedValue({ ...detail("same"), batch: { ...detail("same").batch, failed_count: 1 } });
    await act(async () => { await value.loadDetail("same"); });
    expect(setTab).toHaveBeenLastCalledWith("image-quality");
    setTab.mockClear(); await act(async () => { await value.loadDetail("same", true); });
    expect(setTab).not.toHaveBeenCalled();
  });
});
