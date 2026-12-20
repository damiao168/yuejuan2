import { useCallback, useEffect, useMemo, useState } from "react";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { App } from "antd";
import { listCaptureBatches, type CaptureBatch } from "../../api/capture";
import { ApiClientError, getUserErrorMessage } from "../../api/client";

function captureBatchListKey(authorization: string, examId: string) {
  return ["capture-batches", authorization, examId] as const;
}

function denied(error: unknown) {
  return error instanceof ApiClientError && [401, 403].includes(error.status);
}

function mergeByRevision(rows: CaptureBatch[]) {
  const batches = new Map<string, CaptureBatch>();
  for (const batch of rows) {
    const previous = batches.get(batch.id);
    if (!previous || previous.revision <= batch.revision) batches.set(batch.id, batch);
  }
  return [...batches.values()];
}

export function useCaptureBatchList(examId: string, authorization: string) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const queryKey = useMemo(() => captureBatchListKey(authorization, examId), [authorization, examId]);
  const enabled = Boolean(examId && authorization);
  const list = useInfiniteQuery({
    queryKey, enabled,
    initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      const page = await listCaptureBatches(examId, pageParam ? { limit: 30, cursor: pageParam } : { limit: 30 }, signal);
      if (page.batches.some(batch => batch.exam_id !== examId)) throw new Error("返回的批次不属于当前考试，请重试");
      return page;
    },
    getNextPageParam: (last, _pages, _param, used) =>
      last.has_more && last.next_cursor && !used.includes(last.next_cursor) ? last.next_cursor : undefined,
    staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false,
  });

  // 只保留用户选择、深链带回的批次和详情回读。续页可能比详情更早发出，不能用旧版本覆盖新摘要。
  const [local, setLocal] = useState({ queryKey, selectedId: "", autoSelect: true, updates: [] as CaptureBatch[] });
  // 续页网络错误仍可重试原游标。明确拒绝读取时同时隐藏旧列表和选中详情。
  const readDenied = !enabled || denied(list.error);
  const visible = local.queryKey === queryKey && !readDenied;
  const selectedId = visible ? local.selectedId : "";
  const batches = useMemo(() => visible ? mergeByRevision([
    ...(list.data?.pages.flatMap(page => page.batches) ?? []),
    ...local.updates,
  ]) : [], [list.data, local.updates, visible]);
  const mergeBatches = useCallback((...updates: CaptureBatch[]) => {
    if (updates.some(batch => batch.exam_id !== examId)) return;
    setLocal(current => current.queryKey === queryKey ? { ...current, updates: mergeByRevision([...current.updates, ...updates]) } : current);
  }, [examId, queryKey]);
  const setSelectedId = useCallback((id: string) => {
    setLocal(current => current.queryKey === queryKey ? { ...current, selectedId: id, autoSelect: false } : current);
  }, [queryKey]);

  const first = list.data?.pages[0];
  useEffect(() => {
    // 首屏到达前也可能定位到分页外的批次。只在本次读取期间没有明确选择时才使用默认值。
    setLocal(previous => {
      const empty = { queryKey, selectedId: "", autoSelect: true, updates: [] };
      if (readDenied) return empty;
      const current = previous.queryKey === queryKey ? previous : empty;
      if (!first || !current.autoSelect || first.batches.some(batch => batch.id === current.selectedId)) return current;
      return { ...current, selectedId: first.batches[0]?.id ?? "" };
    });
  }, [first, queryKey, readDenied]);

  async function loadBatches() {
    if (!enabled) return;
    // 普通 refetch 会重读所有已加载页。刷新要取消旧续页并只从首屏重新取得游标。
    setLocal(current => current.queryKey === queryKey ? { ...current, autoSelect: true, updates: [] } : current);
    await client.resetQueries({ queryKey, exact: true });
  }

  async function loadMoreBatches() {
    if (readDenied || !list.hasNextPage || list.isFetching) return;
    const result = await list.fetchNextPage({ cancelRefetch: false });
    if (result.isFetchNextPageError && !denied(result.error)) message.error(getUserErrorMessage(result.error, "操作失败，请重试"));
  }

  return {
    batches, mergeBatches, selectedId, setSelectedId, loadBatches, loadMoreBatches, readDenied,
    loading: enabled && (list.isPending || (list.isFetching && !list.isFetchingNextPage)),
    loadingMoreBatches: list.isFetchingNextPage, hasMoreBatches: !readDenied && list.hasNextPage,
    error: list.isError && (!list.isFetchNextPageError || readDenied) ? getUserErrorMessage(list.error, "操作失败，请重试") : undefined,
  };
}
