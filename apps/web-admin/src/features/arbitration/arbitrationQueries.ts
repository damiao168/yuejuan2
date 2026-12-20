import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { listAuditLogs } from "../../api/audit";
import { ApiClientError } from "../../api/client";
import { listExams } from "../../api/exams";
import type { Question } from "../../api/papers";
import { getArbitrationTask, listArbitrationTasks, type ArbitrationTask, type FinalGrade } from "../../api/review";
import { hashQueryParam } from "../../router/query";
import { chooseArbitrationTaskId, type ArbitrationDetailState, type ArbitrationStatusFilter } from "./arbitrationQueue.model";

const reads = { staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false } as const;
const emptyNames: Record<string, string> = {};

export function useArbitrationQueue(authorization: string, examId: string, assignedTo: string | undefined, status: ArbitrationStatusFilter, canReadExams: boolean) {
  const client = useQueryClient();
  const requested = useRef(hashQueryParam("task"));
  const [preferred, select] = useState("");
  const root = ["arbitration", authorization, examId, assignedTo, status] as const;
  const firstKey = [...root, "first"] as const;
  const filter = { status, assigned_to: assignedTo, exam_id: examId || undefined, limit: 50 };
  const inScope = (task: ArbitrationTask) => (!examId || task.exam_id === examId) && (!assignedTo || task.assigned_to === assignedTo);
  const first = useQuery({
    ...reads, queryKey: firstKey,
    queryFn: async ({ signal }) => {
      const id = requested.current;
      const page = await listArbitrationTasks(filter, signal);
      signal.throwIfAborted();
      const tasks = page.arbitration_tasks.filter(inScope);
      // 深链只在首次选题时使用。补读的任务也必须属于当前考试和分派范围。
      if (id && !tasks.some(task => task.id === id)) {
        const { arbitration_task: task } = await getArbitrationTask(id, signal);
        if (task.id !== id || !inScope(task)) throw new Error("此任务不在当前考试或已转派，请返回我的工作查看最新任务");
        tasks.unshift(task);
      }
      return { tasks, cursor: page.has_more ? page.next_cursor : "" };
    }
  });
  // 即使首屏内容和游标没变，刷新也要丢弃旧续页。更新次数能区分同一毫秒内的两次刷新。
  const generation = client.getQueryState(firstKey)?.dataUpdateCount ?? 0;
  const laterKey = [...root, "later", generation] as const;
  const later = useInfiniteQuery({
    ...reads, queryKey: laterKey, enabled: false, initialPageParam: first.data?.cursor || "",
    queryFn: ({ pageParam, signal }) => listArbitrationTasks({ ...filter, cursor: pageParam }, signal),
    getNextPageParam: (page, _pages, _param, used) => page.has_more && page.next_cursor && !used.includes(page.next_cursor) ? page.next_cursor : undefined
  });
  const denied = later.error instanceof ApiClientError && [401, 403].includes(later.error.status);
  const error = first.error ?? (denied ? later.error : null);
  const tasks = useMemo(() => {
    if (error || !first.data) return [];
    const byId = new Map(first.data.tasks.map(task => [task.id, task]));
    for (const page of later.data?.pages ?? []) {
      for (const task of page.arbitration_tasks) {
        if ((!examId || task.exam_id === examId) && (!assignedTo || task.assigned_to === assignedTo)) byId.set(task.id, task);
      }
    }
    return Array.from(byId.values());
  }, [error, first.data, later.data, examId, assignedTo]);
  const selectedId = first.data && !error ? chooseArbitrationTaskId(tasks, requested.current, preferred) : "";
  useLayoutEffect(() => {
    if (!first.data || error) return;
    requested.current = "";
    select(selectedId);
  }, [first.data, error, selectedId]);

  const names = useQuery({
    ...reads, queryKey: [...root, "names", generation, canReadExams && tasks.length > 0],
    enabled: canReadExams && tasks.length > 0,
    queryFn: async ({ signal }) => Object.fromEntries((await listExams({ limit: 200 }, signal)).exams.map(exam => [exam.id, exam.name]))
  });

  function refresh() {
    void client.cancelQueries({ queryKey: laterKey, exact: true });
    return first.refetch();
  }
  return {
    tasks, selectedId, select, refresh, error, examNames: names.data ?? emptyNames,
    loading: first.isPending || first.isFetching, loadingMore: later.isFetchingNextPage,
    hasMore: later.data ? later.hasNextPage : Boolean(first.data?.cursor),
    loadMore: () => later.fetchNextPage({ cancelRefetch: false })
  };
}

type Decision = ArbitrationDetailState & { finalGrade?: FinalGrade; fromCommand?: boolean };

export function useArbitrationDecision(authorization: string, examId: string, assignedTo: string | undefined, id: string, canReadAudit: boolean) {
  const client = useQueryClient();
  const key = ["arbitration-detail", authorization, examId, assignedTo, id] as const;
  const query = useQuery({
    ...reads, queryKey: key, enabled: Boolean(id), structuralSharing: false,
    queryFn: async ({ signal }): Promise<Decision> => {
      const { arbitration_task: task } = await getArbitrationTask(id, signal);
      if (task.id !== id || (examId && task.exam_id !== examId) || (assignedTo && task.assigned_to !== assignedTo)) {
        throw new Error("此任务不在当前考试或已转派，请返回我的工作查看最新任务");
      }
      const warnings: string[] = [];
      // 冻结评分依据随任务返回。教师读取自己的任务无需整场考试的管理权限。
      const question = task.context?.question?.id === task.question_id && task.context.question.exam_id === task.exam_id
        ? { ...task.context.question, rubric: task.context.rubric } as Question : undefined;
      if (!question?.rubric || question.rubric.status === "missing" || question.score <= 0) {
        warnings.push("本题冻结评分材料不完整，暂不能提交仲裁。请联系本场考试负责人补齐后重新读取任务。");
      }
      if (!task.context?.raw_answer) warnings.push("暂无该答卷的原始作答内容。");
      if (!task.context?.ocr_text) warnings.push("暂无该答卷的识别文本。");
      return { task, question, warnings };
    }
  });
  const detail = query.isSuccess && !query.isFetching ? query.data : null;
  const gradeId = detail?.finalGrade?.id;
  const audit = useQuery({
    ...reads, queryKey: [...key, "audit", canReadAudit, detail?.task.revision, gradeId, client.getQueryState(key)?.dataUpdateCount],
    enabled: canReadAudit && Boolean(detail),
    queryFn: async ({ signal }) => {
      const targets = [listAuditLogs({ target_type: "arbitration_task", target_id: id, limit: 20 }, signal)];
      if (gradeId) targets.push(listAuditLogs({ target_type: "final_grade", target_id: gradeId, limit: 20 }, signal));
      return (await Promise.all(targets)).flatMap(result => result.audit_logs)
        .sort((a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime());
    }
  });
  return {
    detail, loading: query.isFetching, error: query.error, audit,
    refresh: () => client.invalidateQueries({ queryKey: key, exact: true }),
    accept(task: ArbitrationTask, finalGrade?: FinalGrade) {
      if (detail && task.id === id) client.setQueryData<Decision>(key, { ...detail, task, finalGrade, fromCommand: true });
    }
  };
}
