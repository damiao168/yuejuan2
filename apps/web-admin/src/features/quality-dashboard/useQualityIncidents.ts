import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { type InfiniteData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { App } from "antd";
import { getBusinessCommandSession, isBusinessCommandSessionCurrent } from "../../api/businessCommand";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { listGradingQualityIncidents, recomputeGraderDrift, resolveGradingQualityIncident, type GradingQualityIncident } from "../../api/graderDrift";
import { listBackmarkBatches, type BackmarkBatch } from "../../api/qualityOperations";
import { listReviewActors } from "../../api/workflowActors";

type IncidentPage = Awaited<ReturnType<typeof listGradingQualityIncidents>>;
type Drawer = "list" | "backmark";
const reads = { staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false } as const;
const cursorError = "质量事件分页未能继续，请刷新重试";

function nextCursor(page: Pick<IncidentPage, "has_more" | "next_cursor">, used: readonly string[]) {
  const cursor = page.next_cursor;
  return page.has_more && cursor?.trim() && !used.includes(cursor) ? cursor : undefined;
}

async function incidentPage(examId: string, cursor: string, signal: AbortSignal) {
  const page = await listGradingQualityIncidents(examId, cursor ? { cursor } : {}, signal);
  signal.throwIfAborted();
  if (page.incidents.some(item => item.exam_id !== examId)) {
    throw new Error("质量事件与当前考试不一致，请刷新重试");
  }
  if (page.incidents.some(item => item.status !== "open")) throw new Error("质量事件状态已变化，请刷新重试");
  return page;
}

function uniqueIncidents(items: GradingQualityIncident[]) {
  return Array.from(new Map(items.map(item => [item.id, item])).values());
}

// 事件列表可以逐页展示，回标必须读完全部来源。游标失效时不能把部分结果当作本题的完整选择。
async function allOpenIncidents(examId: string, signal: AbortSignal) {
  const items: GradingQualityIncident[] = [];
  const used: string[] = [];
  let cursor = "";
  for (;;) {
    const page = await incidentPage(examId, cursor, signal);
    items.push(...page.incidents);
    if (!page.has_more) return uniqueIncidents(items);
    const next = nextCursor(page, used);
    if (!next) throw new Error(cursorError);
    used.push(next);
    cursor = next;
  }
}

export function qualityAccessDenied(error: unknown) {
  return error instanceof ApiClientError && [401, 403].includes(error.status);
}

export function useQualityIncidents(authorization: string, examId: string, canManage: boolean) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const [drawer, setDrawer] = useState<Drawer>();
  const [session] = useState(getBusinessCommandSession);
  const active = useRef(false);
  const drawerRevision = useRef(0);
  // 工作区按考试、授权和会话代次重新挂载。校验期间发生撤权，旧闭包不能借新身份发请求。
  useLayoutEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);
  const allowed = canManage && Boolean(examId);
  const listOpen = allowed && drawer === "list";
  const backmarkOpen = allowed && drawer === "backmark";
  const dashboardKey = ["quality-dashboard", authorization, examId];
  const current = () => active.current && isBusinessCommandSessionCurrent(session) &&
    !qualityAccessDenied(client.getQueryState(dashboardKey)?.error);
  const root = [...dashboardKey, "quality-incidents"];
  const listKey = [...root, "list", "pages", listOpen];
  const sourceKey = [...root, "backmark", "sources", backmarkOpen];
  const batchKey = [...root, "backmark", "batches", backmarkOpen];
  const actorKey = [...root, drawer, "actors"];

  // 关闭也要换键，让旧请求失去订阅并取消。仅禁用同一个查询仍可能收到迟到的续页。
  const list = useInfiniteQuery({
    ...reads, queryKey: listKey, enabled: listOpen, initialPageParam: "",
    queryFn: ({ signal, pageParam }) => incidentPage(examId, pageParam, signal),
    getNextPageParam: (page, _pages, _param, used) => nextCursor(page, used)
  });
  const sources = useQuery({
    ...reads, queryKey: sourceKey, enabled: backmarkOpen,
    queryFn: ({ signal }) => allOpenIncidents(examId, signal)
  });
  const batches = useInfiniteQuery({
    ...reads, queryKey: batchKey, enabled: backmarkOpen, initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      const result = await listBackmarkBatches(examId, pageParam || undefined, signal);
      signal.throwIfAborted();
      if (result.backmark_batches.some(batch => batch.exam_id !== examId)) {
        throw new Error("回标批次与当前考试不一致，请刷新重试");
      }
      return result;
    },
    getNextPageParam: (page, _pages, _param, used) => nextCursor(page, used)
  });
  // 两个抽屉各自读取本场教师。目录失败只影响姓名和交接，不阻塞事件与历史批次的展示。
  const actors = useQuery({
    ...reads, queryKey: actorKey, enabled: listOpen || backmarkOpen,
    queryFn: async ({ signal }) => {
      const result = await listReviewActors(examId, signal);
      signal.throwIfAborted();
      return result;
    }
  });
  const unreadable = qualityAccessDenied(list.error);
  const rows = useMemo(() => unreadable ? [] : uniqueIncidents(list.data?.pages.flatMap(page => page.incidents) ?? []), [list.data, unreadable]);
  const pages = list.data?.pages;
  const stalled = pages?.[pages.length - 1]?.has_more && !list.hasNextPage;
  useEffect(() => {
    if (listOpen && list.isSuccess && actors.isError) message.warning("质量事件已读取，教师姓名暂不可读；可刷新重试。");
  }, [listOpen, list.isSuccess, actors.isError, message]);

  // 写命令不在离线队列中等待后续登录。点击到下一次渲染之间用 mutation 缓存同步防重。
  const resolveKey = [...root, "resolve"];
  const recomputeKey = [...root, "recompute"];
  const resolve = useMutation({
    mutationKey: resolveKey, retry: false, networkMode: "always",
    mutationFn: async (id: string) => {
      if (!current()) return;
      await resolveGradingQualityIncident(id);
    }
  });
  const recompute = useMutation({
    mutationKey: recomputeKey, retry: false, networkMode: "always",
    mutationFn: async (questionId: string) => {
      if (!current()) return;
      await recomputeGraderDrift(examId, questionId);
    }
  });

  function show(next?: Drawer) {
    if (next && !allowed) return;
    if (next && next === drawer) {
      void client.resetQueries({ queryKey: [...root, next] });
      return;
    }
    // 抽屉可以在服务端受理后关闭。只让提示过期，保留防重和缓存更新直到命令结束。
    drawerRevision.current += 1;
    if (next) client.removeQueries({ queryKey: [...root, next], type: "inactive" });
    setDrawer(next);
  }

  function resolveIncident(id: string) {
    if (!listOpen || unreadable || client.isMutating({ mutationKey: resolveKey }) || !rows.some(item => item.id === id)) return;
    const revision = drawerRevision.current;
    resolve.mutate(id, {
      onSuccess: () => {
        if (!current()) return;
        // 在途续页可能仍含已关闭的事件。重开后若首屏尚未返回，重新读取，不能留下空白列表。
        const state = client.getQueryState(listKey);
        if (state?.data && !qualityAccessDenied(state.error)) {
          void client.cancelQueries({ queryKey: listKey, exact: true });
          client.setQueryData<InfiniteData<IncidentPage>>(listKey, data => data && {
            ...data, pages: data.pages.map(page => ({ ...page, incidents: page.incidents.filter(item => item.id !== id) }))
          });
        } else if (state && !qualityAccessDenied(state.error)) {
          void client.resetQueries({ queryKey: listKey, exact: true });
        }
        if (revision === drawerRevision.current) message.success("质量事件已关闭");
        void client.resetQueries({ queryKey: [...root, "backmark", "sources"] });
        void client.invalidateQueries({ queryKey: dashboardKey, exact: true });
      },
      onError: reason => {
        if (current() && revision === drawerRevision.current) message.error(getUserErrorMessage(reason, "质量事件关闭失败，请稍后重试"));
      }
    });
  }

  function refreshQuestionDrift(questionId: string) {
    if (!allowed || !questionId || client.isMutating({ mutationKey: recomputeKey })) return;
    recompute.mutate(questionId, {
      onSuccess: () => {
        if (!current()) return;
        message.success("已刷新该题的阅卷质量窗口");
        void client.invalidateQueries({ queryKey: dashboardKey, exact: true });
        // 重算可能新增事件。按前缀重读当前打开的列表或来源，不重置其他抽屉的表单和历史。
        void client.resetQueries({ queryKey: [...root, "list", "pages"] });
        void client.resetQueries({ queryKey: [...root, "backmark", "sources"] });
      },
      onError: reason => { if (current()) message.error(getUserErrorMessage(reason, "阅卷质量重算失败，请稍后重试")); }
    });
  }

  function refreshBatchHistory() {
    if (!current()) return;
    // 以服务端分页和排序为准。即便首屏曾读取失败，也能在创建成功后恢复历史。
    if (!qualityAccessDenied(client.getQueryState(batchKey)?.error)) {
      void client.resetQueries({ queryKey: batchKey, exact: true });
    }
    void client.invalidateQueries({ queryKey: dashboardKey, exact: true });
  }

  const batchPages = batches.data?.pages;
  const batchStalled = batchPages?.[batchPages.length - 1]?.has_more && !batches.hasNextPage;
  const batchRows = useMemo(() => {
    const unique = new Map<string, BackmarkBatch>();
    for (const page of batchPages ?? []) for (const batch of page.backmark_batches) unique.set(batch.id, batch);
    return [...unique.values()];
  }, [batchPages]);
  const accessLost = [sources.error, actors.error, batches.error].some(qualityAccessDenied);
  const sourceError = sources.error ?? actors.error ?? (accessLost ? batches.error : null);
  const sourceReady = backmarkOpen && !accessLost && sources.isSuccess && actors.isSuccess;
  function assignmentCurrent() {
    const latestSources = client.getQueryState(sourceKey);
    const latestActors = client.getQueryState(actorKey);
    return current() && sourceReady && latestSources?.status === "success" && latestSources.data === sources.data &&
      latestActors?.status === "success" && latestActors.data === actors.data &&
      !qualityAccessDenied(client.getQueryState(batchKey)?.error);
  }
  return {
    show, listOpen, rows, resolveIncident, resolving: resolve.isPending, refreshQuestionDrift,
    loading: list.isFetching, reviewers: actors.isSuccess ? actors.data : [],
    listError: list.error ? getUserErrorMessage(list.error, "质量事件读取失败，请刷新重试") : stalled ? cursorError : "",
    hasMore: !unreadable && list.hasNextPage, loadMore: () => list.fetchNextPage({ cancelRefetch: false }),
    backmarkOpen, sources: sourceReady ? sources.data : [], sourceReady, assignmentCurrent, current,
    sourceError: sourceError ? getUserErrorMessage(sourceError, "回标来源或教师目录读取失败，请刷新重试") : "",
    backmarkLoading: sources.isFetching || actors.isFetching || batches.isFetching,
    batches: accessLost ? [] : batchRows,
    batchError: batches.error ? getUserErrorMessage(batches.error, "回标批次读取失败，请刷新重试") : batchStalled ? "回标批次分页未能继续，请刷新重试" : "",
    batchCursor: batches.hasNextPage && !accessLost ? batchPages?.[batchPages.length - 1]?.next_cursor ?? "" : "",
    loadMoreBatches: () => batches.fetchNextPage({ cancelRefetch: false }), refreshBatchHistory
  };
}
