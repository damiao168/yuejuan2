import { useMemo, useRef, useState } from "react";
import { infiniteQueryOptions, skipToken, useInfiniteQuery, useMutation, useMutationState, useQuery, useQueryClient } from "@tanstack/react-query";
import { App } from "antd";
import { createBackmarkBatchRegradeJob, getBackmarkBatch, previewBackmarkBatchRegrade, type BackmarkBatch, type BackmarkSummary } from "../../api/backmark";
import { getUserErrorMessage } from "../../api/client";
import { listScoreReleases } from "../../api/scoreReleases";
import { listReviewActors } from "../../api/workflowActors";
import { workflowActorLabel } from "./QualityDashboardViews";
import { qualityAccessDenied } from "./useQualityIncidents";

type Selection = { batch: BackmarkBatch; releaseID?: string; assignee?: string };
const reads = { staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false } as const;

function errorMessage(error: unknown) {
  return getUserErrorMessage(error, "质量看板暂时无法加载，请稍后重试");
}

async function summaryPage(batch: BackmarkBatch, cursor: string, signal: AbortSignal) {
  const page = await getBackmarkBatch(batch.id, cursor
    ? { limit: 50, cursor, status: "regrade_required" }
    : { status: "regrade_required" }, signal);
  // 关窗或切批次后，已收到但尚未处理的响应也要丢弃。
  signal.throwIfAborted();
  const result = page.backmark.batch;
  if (result.id !== batch.id || result.exam_id !== batch.exam_id || result.question_id !== batch.question_id ||
      page.backmark.items.some(item => item.batch_id !== batch.id)) {
    throw new Error("返回的差异与当前批次不一致，请重新读取。");
  }
  return page;
}

export function useBackmarkSummary({ authorization, examId, canManage, current, questionLabels }: Readonly<{
  authorization: string; examId: string; canManage: boolean; current: () => boolean; questionLabels: Record<string, string>;
}>) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const [selection, setSelection] = useState<Selection>();
  const active = useRef<Selection | undefined>(undefined);
  const batch = selection?.batch;
  const questionLabel = questionLabels[batch?.question_id ?? ""] || "题号待核对";
  const dashboardKey = ["quality-dashboard", authorization, examId];
  const root = [...dashboardKey, "backmark-summary"];
  const batchKey = [...root, batch?.id];
  const options = infiniteQueryOptions({
    ...reads, queryKey: [...batchKey, "differences"], initialPageParam: "",
    queryFn: batch ? ({ pageParam, signal }) => summaryPage(batch, pageParam, signal) : skipToken,
    getNextPageParam: (page, _pages, _param, used) =>
      page.has_more && page.next_cursor?.trim() && !used.includes(page.next_cursor) ? page.next_cursor : undefined
  });
  const differences = useInfiniteQuery(options);
  // 目录和版本只决定能否交接。任一读取失败，已获准查看的差异仍可独立翻页。
  const releasesKey = [...batchKey, "releases"];
  const actorsKey = [...batchKey, "actors"];
  const versions = useQuery({
    ...reads, queryKey: releasesKey, enabled: Boolean(batch),
    queryFn: async ({ signal }) => {
      const result = await listScoreReleases(examId, signal);
      signal.throwIfAborted();
      if (result.score_releases.some(release => release.exam_id !== examId)) {
        throw new Error("成绩版本与当前考试不一致，请重新读取。");
      }
      return result.score_releases.filter(release => release.status === "published");
    }
  });
  const actors = useQuery({
    ...reads, queryKey: actorsKey, enabled: Boolean(batch),
    queryFn: ({ signal }) => listReviewActors(examId, signal)
  });

  const denied = qualityAccessDenied(differences.error);
  const pages = denied ? undefined : differences.data?.pages;
  const last = pages?.[pages.length - 1];
  const summary = useMemo(() => {
    if (!pages || !last) return undefined;
    // 批次总数和分布取最新一页，明细按回标项去重，不能把各页的总数相加。
    const items = new Map<string, BackmarkSummary["items"][number]>();
    for (const page of pages) for (const item of page.backmark.items) items.set(item.id, item);
    return { ...last.backmark, items: [...items.values()] };
  }, [pages, last]);
  const error = differences.error ? errorMessage(differences.error)
    : last?.has_more && !differences.hasNextPage ? "回标差异分页未能继续，请刷新重试" : "";
  const releases = versions.isSuccess ? versions.data : [];
  const reviewers = actors.isSuccess ? actors.data : [];
  const releaseID = selection?.releaseID ?? releases[0]?.id ?? "";
  const assignee = selection?.assignee ?? reviewers.find(user => user.username?.trim())?.id ?? "";
  const recipient = reviewers.find(user => user.id === assignee && user.username?.trim());
  const payload = { source_release_id: releaseID, assignee_id: assignee };

  function ready(target: Selection) {
    if (target !== active.current || !current() || !canManage || error || !recipient || !releaseID ||
        !releases.some(release => release.id === releaseID) || summary?.batch.status !== "ready_for_confirmation" ||
        (summary.regrade_required_count ?? 0) <= 0) return false;
    // 点击与实际发送之间可能发生刷新或撤权，不能沿用上次渲染时仍可见的选项。
    function unchanged(key: readonly unknown[], data: unknown) {
      const state = client.getQueryState(key);
      return state?.status === "success" && state.fetchStatus === "idle" && state.data === data;
    }
    return unchanged(options.queryKey, differences.data) && unchanged(releasesKey, versions.data) && unchanged(actorsKey, actors.data);
  }

  function reportFailure(reason: unknown, target: Selection) {
    if (target === active.current && current()) message.error(errorMessage(reason));
  }

  const previewKey = [...batchKey, "preview"];
  const createRoot = [...root, "create"];
  const createKey = [...createRoot, batch?.id];
  // 复评命令即时尝试，离线失败后不能在重连或重登时自动补发。
  const preview = useMutation({
    mutationKey: previewKey, retry: false, networkMode: "always",
    mutationFn: async (target: Selection) => {
      if (!ready(target)) return;
      const { preview } = await previewBackmarkBatchRegrade(target.batch.id, payload);
      if (preview.exam_id !== examId || preview.question_id !== target.batch.question_id || preview.source_release_id !== releaseID) {
        throw new Error("复评预览与当前题目或成绩版本不一致，请重新预览。");
      }
      return preview;
    },
    onError: reportFailure
  });
  const create = useMutation({
    mutationKey: createKey, retry: false, networkMode: "always",
    mutationFn: async (target: Selection) => {
      if (!ready(target) || !preview.data || preview.variables !== target) return;
      const { regrade: { job } } = await createBackmarkBatchRegradeJob(target.batch.id, payload);
      if (job.exam_id !== examId || job.question_id !== target.batch.question_id || job.source_release_id !== releaseID) {
        throw new Error("复评任务与当前题目或成绩版本不一致，请刷新核对。");
      }
      return job;
    },
    onSuccess: (job, target) => {
      if (!job || !current()) return;
      // 关窗后仍需同步服务端已受理的任务，但旧成功不能关闭重开的抽屉。
      void client.invalidateQueries({ queryKey: dashboardKey, exact: true });
      if (target !== active.current) return;
      message.success(`${questionLabel}：已创建题目复评任务（${job.affected_count} 份），接手教师：${workflowActorLabel(recipient)}；仍需审批、完成复评并发布新版本。`);
      choose();
    },
    onError: reportFailure
  });
  // 关窗会解绑当前 mutation，仍按本场在途的批次判断重开后的按钮状态。
  const creating = useMutationState({
    filters: { mutationKey: createRoot, status: "pending" },
    select: mutation => mutation.options.mutationKey?.[createRoot.length]
  }).includes(batch?.id);
  const loading = differences.isFetching || versions.isFetching || actors.isFetching || preview.isPending || creating;

  function choose(next?: Selection) {
    // 即使选回原教师或版本，也必须重新预览。ref 立即作废旧选择，reset 解除旧结果与当前抽屉的关联。
    active.current = next;
    setSelection(next);
    preview.reset();
    create.reset();
  }

  function refresh() {
    if (!batch || !current()) return;
    choose({ batch });
    // 刷新只重读首屏。普通失败保留已读页；拒绝访问后先清缓存，重试时不能重新露出旧明细。
    if (denied) void client.resetQueries({ queryKey: options.queryKey, exact: true });
    else void client.fetchInfiniteQuery({ ...options, pages: 1 }).catch(() => undefined);
    void versions.refetch();
    void actors.refetch();
  }

  function show(next: BackmarkBatch) {
    if (!canManage || !current() || !examId || next.exam_id !== examId) return;
    if (next.id === batch?.id) return refresh();
    client.removeQueries({ queryKey: [...root, next.id], type: "inactive" });
    choose({ batch: next });
  }

  function run(action: "preview" | "create") {
    if (!selection || loading || !ready(selection)) return;
    // 渲染前的连点同步查 mutation 缓存。提交按批次防重，预览只约束本次选择。
    if (client.isMutating({ mutationKey: createKey }) ||
        client.isMutating({ mutationKey: previewKey, predicate: mutation => mutation.state.variables === selection })) return;
    if (action === "preview") preview.mutate(selection);
    else create.mutate(selection);
  }

  return {
    open: Boolean(batch), show, close: () => choose(), refresh, loading,
    content: {
      summary, questionLabel, loading, error, onRetry: refresh,
      canManage: canManage && !versions.isPending && !actors.isPending,
      nextCursor: !error && differences.hasNextPage ? last?.next_cursor ?? "" : "",
      onLoadMore: () => { if (batch && current() && !loading && !error) void differences.fetchNextPage({ cancelRefetch: false }); },
      releases, reviewers, releaseID, assignee, preview: preview.data,
      releasesError: versions.error ? `成绩版本读取失败：${errorMessage(versions.error)}` : "",
      reviewersError: actors.error ? `教师目录读取失败：${errorMessage(actors.error)}` : "",
      onReleaseChange: (value: string) => { if (selection) choose({ ...selection, releaseID: value }); },
      onAssigneeChange: (value: string) => { if (selection) choose({ ...selection, assignee: value }); },
      onPreview: () => run("preview"), onCreate: () => run("create")
    }
  };
}
