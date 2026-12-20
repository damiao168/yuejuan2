// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setBusinessCommandScope } from "../../../../api/businessCommand";
import { ApiClientError } from "../../../../api/client";
import type { ReviewStatistics } from "../../../../api/reviewStatistics";
import { useReviewStatistics } from "./useReviewStatistics";

const mocks = vi.hoisted(() => ({ read: vi.fn() }));
vi.mock("../../../../api/reviewStatistics", () => ({ getReviewStatistics: mocks.read }));

const sample = (exam = "exam", count = 0): ReviewStatistics => ({
  exam_id: exam, scope: "personal", graded_count: count, full_score_count: 0,
  correct_rate: count ? 0 : null, average_score_rate: count ? 0 : null,
  questions: [], updated_at: "2026-10-28T00:00:00Z",
});
const scope = { examId: "exam", tenantId: "tenant", actorId: "teacher", personalScope: true, refreshRevision: 0 };
const flush = async () => { await act(async () => { await vi.advanceTimersByTimeAsync(1); }); };

let client: QueryClient;
function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

describe("formal review statistics lifecycle", () => {
  let focused = true;
  beforeEach(() => {
    vi.useFakeTimers();
    mocks.read.mockReset();
    client = new QueryClient();
    setBusinessCommandScope(scope.tenantId, scope.actorId);
    focused = true;
    vi.spyOn(document, "hasFocus").mockImplementation(() => focused);
    mocks.read.mockResolvedValue(sample());
  });
  afterEach(() => { cleanup(); client.clear(); setBusinessCommandScope("", ""); vi.useRealTimers(); vi.restoreAllMocks(); });

  it("polls every ten seconds, pauses on blur, and immediately refreshes after confirmed submission", async () => {
    const { result, rerender } = renderHook(props => useReviewStatistics(props), { initialProps: scope, wrapper });
    await flush();
    expect(result.current.statistics?.correct_rate).toBeNull();
    await act(async () => { vi.advanceTimersByTime(10_000); });
    expect(mocks.read).toHaveBeenCalledTimes(2);
    act(() => { focused = false; window.dispatchEvent(new Event("blur")); });
    await act(async () => { vi.advanceTimersByTime(30_000); });
    expect(mocks.read).toHaveBeenCalledTimes(2);
    expect(result.current.focused).toBe(false);
    act(() => { focused = true; window.dispatchEvent(new Event("focus")); });
    await flush();
    expect(mocks.read).toHaveBeenCalledTimes(3);
    rerender({ ...scope, refreshRevision: 1 });
    await flush();
    expect(mocks.read).toHaveBeenCalledTimes(4);
  });

  it("aborts old scopes and discards late results after switching exam or identity", async () => {
    const pending: Array<(value: ReviewStatistics) => void> = [];
    mocks.read.mockImplementation(() => new Promise(resolve => pending.push(resolve)));
    const { result, rerender } = renderHook(props => useReviewStatistics(props), { initialProps: scope, wrapper });
    const oldSignal = mocks.read.mock.calls[0][3] as AbortSignal;
    rerender({ ...scope, examId: "next" });
    expect(oldSignal.aborted).toBe(true);
    await act(async () => { pending[0](sample("exam", 1)); });
    expect(result.current.statistics).toBeUndefined();
    await act(async () => { pending[1](sample("next", 2)); });
    await flush();
    expect(result.current.statistics?.graded_count).toBe(2);
    act(() => setBusinessCommandScope("new-tenant", "new-teacher"));
    rerender({ ...scope, examId: "next", tenantId: "new-tenant", actorId: "new-teacher" });
    expect(result.current.statistics).toBeUndefined();
    expect(mocks.read).toHaveBeenLastCalledWith("next", "new-teacher", true, expect.any(AbortSignal));
  });

  it("keeps the last successful data on failure and retries without overlapping reads", async () => {
    const { result } = renderHook(() => useReviewStatistics(scope), { wrapper });
    await flush();
    mocks.read.mockRejectedValueOnce(new Error("读取失败"));
    await act(async () => { vi.advanceTimersByTime(10_000); });
    await flush();
    expect(result.current.error).toBe("读取失败");
    expect(result.current.statistics?.graded_count).toBe(0);
    let resolveRead!: (value: ReviewStatistics) => void;
    mocks.read.mockImplementationOnce(() => new Promise(resolve => { resolveRead = resolve; }));
    act(() => result.current.refresh());
    await act(async () => { vi.advanceTimersByTime(30_000); });
    expect(mocks.read).toHaveBeenCalledTimes(3);
    await act(async () => { resolveRead(sample("exam", 1)); });
    await flush();
    expect(result.current.error).toBeUndefined();
    expect(result.current.statistics?.correct_rate).toBe(0);
  });

  it("连续交分后重读暂时失败，沿用最近一次成功的修订号", async () => {
    // 保持第一个面板订阅初版，让它和交分后的新版同时留在缓存里。
    mocks.read.mockResolvedValueOnce(sample("exam", 1)).mockResolvedValueOnce(sample("exam", 2))
      .mockRejectedValueOnce(new Error("读取失败"));
    renderHook(() => useReviewStatistics(scope), { wrapper });
    await flush();
    const { result, rerender } = renderHook(props => useReviewStatistics(props), {
      initialProps: { ...scope, refreshRevision: 1 }, wrapper
    });
    await flush();
    expect(result.current.statistics?.graded_count).toBe(2);
    rerender({ ...scope, refreshRevision: 2 });
    expect(result.current.statistics?.graded_count).toBe(2);
    await flush();
    expect(result.current.error).toBe("读取失败");
    expect(result.current.statistics?.graded_count).toBe(2);
  });

  it.each([401, 403])("收到 HTTP %i 后清空同范围统计，直到再次读取成功", async status => {
    const previous = renderHook(() => useReviewStatistics(scope), { wrapper });
    await flush();
    const { result, rerender } = renderHook(props => useReviewStatistics(props), {
      initialProps: { ...scope, refreshRevision: 1 }, wrapper
    });
    await flush();
    expect(result.current.statistics).toBeDefined();

    // 旧版仍在读取时，新版被拒绝。旧请求即使迟到也不能恢复统计。
    let resolveOld!: (value: ReviewStatistics) => void;
    mocks.read.mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve; }))
      .mockRejectedValueOnce(new ApiClientError(status, "forbidden", "禁止访问"))
      .mockRejectedValueOnce(new Error("读取失败"))
      .mockResolvedValueOnce(sample("exam", 3));
    act(() => previous.result.current.refresh());
    const oldSignal = mocks.read.mock.calls[2][3] as AbortSignal;
    act(() => result.current.refresh());
    await flush();
    expect(result.current.error).toBeTruthy();
    expect(result.current.statistics).toBeUndefined();
    expect(oldSignal.aborted).toBe(true);
    resolveOld(sample("exam", 99));
    await flush();
    expect(previous.result.current.statistics).toBeUndefined();
    rerender({ ...scope, refreshRevision: 2 });
    expect(result.current.statistics).toBeUndefined();
    await flush();
    expect(result.current.error).toBe("读取失败");
    expect(result.current.statistics).toBeUndefined();
    act(() => result.current.refresh());
    await flush();
    expect(result.current.statistics?.graded_count).toBe(3);
  });

  it("requires an exam and authenticated identity before requesting statistics", async () => {
    const { rerender } = renderHook(props => useReviewStatistics(props), { initialProps: { ...scope, examId: "" }, wrapper });
    await flush();
    expect(mocks.read).not.toHaveBeenCalled();
    rerender({ ...scope, actorId: "" });
    await flush();
    expect(mocks.read).not.toHaveBeenCalled();
  });

  it("锁屏即取消读取，原账号解锁后拒绝迟到统计", async () => {
    let resolveOld!: (value: ReviewStatistics) => void;
    mocks.read.mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve; }))
      .mockResolvedValueOnce(sample("exam", 4));
    const { result } = renderHook(() => useReviewStatistics(scope), { wrapper });
    const signal = mocks.read.mock.calls[0][3] as AbortSignal;
    act(() => setBusinessCommandScope("", ""));
    expect(signal.aborted).toBe(true);
    act(() => result.current.refresh());
    await act(async () => { await vi.advanceTimersByTimeAsync(20_000); });
    expect(mocks.read).toHaveBeenCalledOnce();
    act(() => setBusinessCommandScope(scope.tenantId, scope.actorId));
    await flush();
    resolveOld(sample("exam", 99));
    await flush();
    expect(result.current.statistics?.graded_count).toBe(4);
  });

  it("失焦后中止正在更新的统计，恢复焦点后读取当前范围", async () => {
    mocks.read.mockImplementationOnce(() => new Promise(() => {})).mockResolvedValueOnce(sample("exam", 6));
    const { result } = renderHook(() => useReviewStatistics(scope), { wrapper });
    const signal = mocks.read.mock.calls[0][3] as AbortSignal;
    act(() => { focused = false; window.dispatchEvent(new Event("blur")); });
    expect(signal.aborted).toBe(true);
    act(() => result.current.refresh());
    expect(mocks.read).toHaveBeenCalledOnce();
    act(() => { focused = true; window.dispatchEvent(new Event("focus")); });
    await flush();
    expect(mocks.read).toHaveBeenCalledTimes(2);
    expect(result.current.statistics?.graded_count).toBe(6);
  });

  it("同范围只读取一次，首次未完成时交分应废弃旧请求并立刻重查", async () => {
    let rejectOld!: (error: Error) => void;
    mocks.read.mockImplementationOnce(() => new Promise((_, reject) => { rejectOld = reject; }))
      .mockResolvedValueOnce(sample("exam", 5));
    const { result, rerender } = renderHook(props => {
      const first = useReviewStatistics(props);
      const second = useReviewStatistics(props);
      return { first, second };
    }, { initialProps: scope, wrapper });
    expect(mocks.read).toHaveBeenCalledOnce();
    const oldSignal = mocks.read.mock.calls[0][3] as AbortSignal;
    rerender({ ...scope, refreshRevision: 1 });
    await flush();
    expect(oldSignal.aborted).toBe(true);
    expect(mocks.read).toHaveBeenCalledTimes(2);
    // 已取消的旧请求即使迟到报错，也不能清空新请求已获准读取的统计。
    rejectOld(new ApiClientError(403, "forbidden", "禁止访问"));
    await flush();
    expect(result.current.first.statistics?.graded_count).toBe(5);
    expect(result.current.second.statistics?.graded_count).toBe(5);
  });
});
