import { useEffect, useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { assertBusinessCommandSession } from "../../../../api/businessCommand";
import { getReviewStatistics, type ReviewStatistics } from "../../../../api/reviewStatistics";
import { ApiClientError, getUserErrorMessage } from "../../../../api/client";
import { useBusinessCommandSession } from "../../../../query/useBusinessCommandSession";

export interface ReviewStatisticsScope {
  examId: string;
  tenantId: string;
  actorId: string;
  personalScope: boolean;
  refreshRevision?: number;
}

function windowActive() {
  return document.visibilityState !== "hidden" && document.hasFocus();
}

function useStatisticsFocus() {
  const [focused, setFocused] = useState(windowActive);
  useEffect(() => {
    const focus = () => setFocused(windowActive());
    window.addEventListener("focus", focus);
    window.addEventListener("blur", focus);
    document.addEventListener("visibilitychange", focus);
    return () => {
      window.removeEventListener("focus", focus);
      window.removeEventListener("blur", focus);
      document.removeEventListener("visibilitychange", focus);
    };
  }, []);
  return focused;
}

function statisticsKey(generation: number, tenantId: string, actorId: string, examId: string, personalScope: boolean) {
  return ["review-statistics", generation, tenantId, actorId, examId, personalScope] as const;
}

export function useReviewStatistics({ examId, tenantId, actorId, personalScope, refreshRevision = 0 }: ReviewStatisticsScope) {
  const session = useBusinessCommandSession();
  const client = useQueryClient();
  const focused = useStatisticsFocus();
  const authorized = Boolean(examId && tenantId && actorId) && session.scope === `${tenantId}:${actorId}`;
  const scope = useMemo(() => statisticsKey(session.generation, tenantId, actorId, examId, personalScope),
    [session.generation, tenantId, actorId, examId, personalScope]);

  // 交分后必须重新读服务端，不能与交分前仍在途的请求合并。
  const revisionOf = (key: readonly unknown[]) => Number(key[scope.length]);
  const query = useQuery<ReviewStatistics | null>({
    queryKey: [...scope, refreshRevision],
    queryFn: async ({ signal }) => {
      assertBusinessCommandSession(session);
      try {
        const statistics = await getReviewStatistics(examId, actorId, personalScope, signal);
        assertBusinessCommandSession(session);
        return statistics;
      } catch (error) {
        if (!signal.aborted && error instanceof ApiClientError && [401, 403].includes(error.status)) {
          // 拒绝访问后清空同一统计范围的各版数据，并阻止其他在途请求回填。写入 undefined 会被查询缓存忽略。
          void client.cancelQueries({ queryKey: scope, predicate: other => revisionOf(other.queryKey) !== refreshRevision });
          client.setQueriesData<ReviewStatistics | null>({ queryKey: scope }, null);
        }
        throw error;
      }
    },
    // 多个面板可能同时订阅不同修订号。临时失败时只沿用同范围最近的前一版，不能按缓存插入顺序选取。
    initialData: () => client.getQueriesData<ReviewStatistics | null>({ queryKey: scope })
      .sort(([a], [b]) => revisionOf(b) - revisionOf(a))
      .find(([key, value]) => revisionOf(key) < refreshRevision && value !== undefined)?.[1],
    enabled: authorized && focused,
    refetchInterval: 10_000,
    refetchOnWindowFocus: false,
    staleTime: 0,
    gcTime: 0,
    retry: false
  });

  // 失焦暂停轮询时，同时终止当前窗口内仍在传输的这组统计。
  useEffect(() => {
    if (!focused) void client.cancelQueries({ queryKey: scope });
  }, [client, focused, scope]);

  return {
    statistics: authorized ? query.data ?? undefined : undefined,
    error: authorized && query.isError && !query.isFetching ? getUserErrorMessage(query.error, "考试统计读取失败，请重试") : undefined,
    loading: authorized && focused && query.isFetching,
    focused,
    refresh: () => {
      if (authorized && focused) void query.refetch({ cancelRefetch: false });
    }
  };
}
