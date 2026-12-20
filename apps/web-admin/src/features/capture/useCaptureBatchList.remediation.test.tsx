// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { CaptureBatch } from "../../api/capture";
import { ApiClientError } from "../../api/client";
import { useCaptureBatchList } from "./useCaptureBatchList";

const mocks = vi.hoisted(() => ({ list: vi.fn(), message: { error: vi.fn() } }));
vi.mock("antd", () => ({ App: { useApp: () => ({ message: mocks.message }) } }));
vi.mock("../../api/capture", () => ({ listCaptureBatches: mocks.list }));

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>(done => { resolve = done; });
  return { promise, resolve };
}

type Page = { batches: CaptureBatch[]; next_cursor: string; has_more: boolean };
function batch(id: string, revision = 1, exam_id = "exam") {
  return { id, revision, exam_id } as CaptureBatch;
}

describe("capture refresh owns pagination state", () => {
  let client: QueryClient;
  let root: Root;
  let current: ReturnType<typeof useCaptureBatchList>;
  function Probe({ examId, authorization }: { examId: string; authorization: string }) {
    current = useCaptureBatchList(examId, authorization);
    return null;
  }
  async function render(examId = "exam", authorization = "actor") {
    await act(async () => root.render(
      <QueryClientProvider client={client}><Probe examId={examId} authorization={authorization} /></QueryClientProvider>
    ));
  }
  beforeEach(() => {
    Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
    vi.resetAllMocks();
    client = new QueryClient();
    root = createRoot(document.createElement("div"));
    notifyManager.setScheduler(queueMicrotask);
  });
  afterEach(async () => {
    await act(async () => root.unmount());
    client.clear();
    notifyManager.setScheduler(callback => { setTimeout(callback, 0); });
  });

  it.each(["page-first", "refresh-first"])("recovers pagination and rejects stale page contents: %s", async (order) => {
    const page = deferred<Page>();
    const refresh = deferred<Page>();
    mocks.list.mockResolvedValueOnce({ batches: [batch("original")], next_cursor: "first", has_more: true })
      .mockReturnValueOnce(page.promise).mockReturnValueOnce(refresh.promise)
      .mockResolvedValueOnce({ batches: [batch("next")], next_cursor: "", has_more: false });
    await render();
    expect(mocks.list).toHaveBeenCalledExactlyOnceWith("exam", { limit: 30 }, expect.any(AbortSignal));
    expect(current.selectedId).toBe("original");
    let paging!: Promise<void>;
    await act(async () => { paging = current.loadMoreBatches(); });
    expect(current.loadingMoreBatches).toBe(true);
    expect(mocks.list).toHaveBeenLastCalledWith("exam", { limit: 30, cursor: "first" }, expect.any(AbortSignal));
    const signal = mocks.list.mock.lastCall![2] as AbortSignal;
    let refreshing!: Promise<void>;
    await act(async () => { refreshing = current.loadBatches(); });
    expect(signal.aborted).toBe(true);
    expect(current.loadingMoreBatches).toBe(false);
    expect(current.loading).toBe(true);
    await act(async () => current.loadMoreBatches());
    expect(mocks.list).toHaveBeenCalledTimes(3);
    expect(mocks.list).toHaveBeenLastCalledWith("exam", { limit: 30 }, expect.any(AbortSignal));
    // resetQueries 取消续页后，fetchNextPage 的 Promise 可能跟随刷新一起结束。
    // 直接控制两个网络回执的顺序，模拟传输层忽略取消，最后再等查询观察者收尾。
    const finishPage = async () => { page.resolve({ batches: [batch("stale")], next_cursor: "old", has_more: false }); await page.promise; };
    const finishRefresh = async () => { refresh.resolve({ batches: [batch("fresh")], next_cursor: "fresh-cursor", has_more: true }); await refreshing; };
    if (order === "page-first") {
      await act(finishPage);
      expect(current.loading).toBe(true);
      expect(current.batches).toEqual([]);
      expect(current.hasMoreBatches).toBe(false);
      await act(finishRefresh);
    } else {
      await act(finishRefresh);
      expect(current.batches.map(item => item.id)).toEqual(["fresh"]);
      await act(finishPage);
    }
    await act(async () => paging);
    expect(current.batches.map(item => item.id)).toEqual(["fresh"]);
    expect(current.selectedId).toBe("fresh");
    expect(current.loadingMoreBatches).toBe(false);
    await act(async () => current.loadMoreBatches());
    expect(mocks.list).toHaveBeenLastCalledWith("exam", { limit: 30, cursor: "fresh-cursor" }, expect.any(AbortSignal));
    expect(current.batches.map(item => item.id)).toEqual(["fresh", "next"]);
    expect(mocks.message.error).not.toHaveBeenCalled();
  });

  it("保留分页期间补入的深链与较新摘要，刷新只读首屏且不覆盖仍在首屏的手选批次", async () => {
    const page = deferred<Page>();
    const first = { batches: [batch("first"), batch("manual")], next_cursor: "next", has_more: true };
    mocks.list.mockResolvedValueOnce(first).mockReturnValueOnce(page.promise).mockResolvedValueOnce(first);
    await render();
    let paging!: Promise<void>;
    await act(async () => { paging = current.loadMoreBatches(); });
    const linked = batch("linked", 2);
    await act(async () => { current.mergeBatches(linked); current.setSelectedId(linked.id); });
    expect(current.selectedId).toBe("linked");
    await act(async () => {
      current.setSelectedId("manual");
      current.mergeBatches(batch("manual", 3));
      page.resolve({ batches: [batch("manual", 2), batch("other")], next_cursor: "next", has_more: true });
      await paging;
    });
    expect(current.batches).toEqual([first.batches[0], batch("manual", 3), batch("other"), linked]);
    expect(current.hasMoreBatches).toBe(false);
    expect(current.selectedId).toBe("manual");
    await act(async () => current.loadBatches());
    expect(mocks.list).toHaveBeenCalledTimes(3);
    expect(current.batches).toEqual(first.batches);
    expect(current.selectedId).toBe("manual");
  });

  it("首屏失败可刷新恢复，续页失败保留已有批次和可重试的游标", async () => {
    mocks.list.mockRejectedValueOnce(new Error("首屏失败"))
      .mockResolvedValueOnce({ batches: [batch("initial")], next_cursor: "resume", has_more: true })
      .mockRejectedValueOnce(new Error("续页失败"))
      .mockResolvedValueOnce({ batches: [batch("later")], next_cursor: "", has_more: false });
    await render();
    expect(current.error).toBeTruthy();
    await act(async () => current.loadBatches());
    expect(current.error).toBeUndefined();
    await act(async () => current.loadMoreBatches());
    expect(current.error).toBeUndefined();
    expect(mocks.message.error).toHaveBeenCalledTimes(1);
    expect(current.selectedId).toBe("initial");
    expect(current.hasMoreBatches).toBe(true);
    await act(async () => current.loadMoreBatches());
    expect(mocks.list).toHaveBeenLastCalledWith("exam", { limit: 30, cursor: "resume" }, expect.any(AbortSignal));
    expect(current.batches.map(item => item.id)).toEqual(["initial", "later"]);
  });

  it.each(["linked", "manual", ""])("慢首屏不能覆盖已经确定的定位、手选或待选择状态 %s", async id => {
    const first = deferred<Page>();
    mocks.list.mockReturnValueOnce(first.promise);
    await render();
    await act(async () => { current.mergeBatches(batch("linked"), batch("manual")); current.setSelectedId(id); });
    await act(async () => { first.resolve({ batches: [batch("first")], next_cursor: "", has_more: false }); });
    expect(current.batches.map(item => item.id)).toEqual(["first", "linked", "manual"]);
    expect(current.selectedId).toBe(id);
  });

  it.each([401, 403])("续页被拒绝 %i 时收起已读批次与深链，重试从首屏恢复", async status => {
    mocks.list.mockResolvedValueOnce({ batches: [batch("initial")], next_cursor: "next", has_more: true })
      .mockRejectedValueOnce(new ApiClientError(status, "resource_scope_forbidden", "权限已变化"))
      .mockResolvedValueOnce({ batches: [batch("fresh")], next_cursor: "", has_more: false });
    await render();
    await act(async () => { current.mergeBatches(batch("linked")); current.setSelectedId("linked"); });
    await act(async () => current.loadMoreBatches());
    expect(current.error).toBeTruthy();
    expect(current.readDenied).toBe(true);
    expect(current.batches).toEqual([]);
    expect(current.selectedId).toBe("");
    expect(current.hasMoreBatches).toBe(false);
    await act(async () => current.loadMoreBatches());
    expect(mocks.list).toHaveBeenCalledTimes(2);
    await act(async () => current.loadBatches());
    expect(mocks.list).toHaveBeenLastCalledWith("exam", { limit: 30 }, expect.any(AbortSignal));
    expect(current.readDenied).toBe(false);
    expect(current.batches).toEqual([batch("fresh")]);
    expect(current.selectedId).toBe("fresh");
  });

  it("首屏、续页和详情均不能混入其他考试的批次", async () => {
    const foreign = batch("other", 1, "another-exam");
    const invalid = { batches: [foreign], next_cursor: "", has_more: false };
    mocks.list.mockResolvedValueOnce(invalid)
      .mockResolvedValueOnce({ batches: [batch("current")], next_cursor: "next", has_more: true })
      .mockResolvedValueOnce(invalid);
    await render();
    expect(current.error).toBeTruthy();
    expect(current.selectedId).toBe("");
    expect(current.batches).toEqual([]);
    await act(async () => current.loadBatches());
    await act(async () => current.loadMoreBatches());
    await act(async () => current.mergeBatches(foreign));
    expect(mocks.message.error).toHaveBeenCalledTimes(1);
    expect(current.batches).toEqual([batch("current")]);
    expect(current.hasMoreBatches).toBe(true);
  });

  it.each([["", "actor"], ["exam", ""]])("缺少考试或授权信息时不启动读取 %s %s", async (examId, authorization) => {
    await render(examId, authorization);
    await act(async () => current.loadBatches());
    await act(async () => current.loadMoreBatches());
    expect(current.loading).toBe(false);
    expect(current.batches).toEqual([]);
    expect(mocks.list).not.toHaveBeenCalled();
  });

  it.each([["other", "actor"], ["exam", "changed-scope"]])("考试或授权变化后丢弃旧请求和定位结果 %s %s", async (examId, authorization) => {
    const stale = deferred<Page>();
    const fresh = deferred<Page>();
    mocks.list.mockResolvedValueOnce({ batches: [batch("initial")], next_cursor: "next", has_more: true })
      .mockReturnValueOnce(stale.promise).mockReturnValueOnce(fresh.promise);
    await render();
    await act(async () => { current.mergeBatches(batch("linked")); current.setSelectedId("linked"); });
    await act(async () => { void current.loadMoreBatches(); });
    const signal = mocks.list.mock.lastCall![2] as AbortSignal;
    await render(examId, authorization);
    expect(signal.aborted).toBe(true);
    expect(current.batches).toEqual([]);
    expect(current.selectedId).toBe("");
    await act(async () => {
      fresh.resolve({ batches: [batch("current", 1, examId)], next_cursor: "", has_more: false });
      stale.resolve({ batches: [batch("stale")], next_cursor: "", has_more: false });
    });
    expect(current.batches.map(batch => batch.id)).toEqual(["current"]);
    expect(current.selectedId).toBe("current");
  });
});
