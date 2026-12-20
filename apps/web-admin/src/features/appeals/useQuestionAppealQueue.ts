import { skipToken, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiClientError } from "../../api/client";
import { listQuestionAppeals, type PublishedQuestionAppeal } from "../../api/questionAppeals";
import { listManagedUsers, type ManagedUser } from "../../api/users";

// 队列和目录按工作台授权隔离。切回窗口、网络恢复时不自动更换分派依据。
const reads = {
  staleTime: 0, gcTime: 0, retry: false, refetchOnWindowFocus: false, refetchOnReconnect: false,
  networkMode: "always"
} as const;

async function loadReviewers(signal: AbortSignal) {
  const allUsers: ManagedUser[] = [];
  const seenCursors = new Set<string>();
  let cursor: string | undefined;
  do {
    const page = await listManagedUsers(cursor ? { limit: 100, cursor } : { limit: 100 }, signal);
    // 旧请求即使迟到也不能再取下一页。游标异常时不把不完整的名单用于分派。
    signal.throwIfAborted();
    allUsers.push(...page.users);
    if (!page.has_more) break;
    if (!page.next_cursor?.trim() || seenCursors.has(page.next_cursor)) throw new Error("复核人员分页异常，请刷新后重试");
    seenCursors.add(page.next_cursor); cursor = page.next_cursor;
  } while (cursor);
  return allUsers.filter(user => user.status === "active" && user.roles.some(role => ["teacher", "grader", "arbitrator"].includes(role)));
}

type Queue = { appeals: PublishedQuestionAppeal[]; denied?: ApiClientError };
const emptyQueue: PublishedQuestionAppeal[] = [];

async function loadQueue(examId: string, assignedTo: string | undefined, signal: AbortSignal): Promise<Queue> {
  try {
    const { appeals } = await listQuestionAppeals(examId, signal);
    // 双角色账号可能读到全校队列。个人视角只把自己的任务放入缓存，书签和总数也以此为准。
    return { appeals: assignedTo === undefined ? appeals : appeals.filter(appeal => appeal.assigned_to === assignedTo) };
  } catch (cause) {
    // 普通网络错误保留当前队列和输入。拒绝访问时替换旧数据，之后重试断网也不能恢复旧申请。
    if (cause instanceof ApiClientError && [401, 403].includes(cause.status)) return { appeals: [], denied: cause };
    throw cause;
  }
}

export function useQuestionAppealQueue(authorization: string, examId: string, canRead: boolean, canManage: boolean, assignedTo?: string) {
  const client = useQueryClient();
  const queryKey = ["question-appeal", authorization, "queue"] as const;
  const queue = useQuery({
    ...reads, queryKey, queryFn: canRead ? ({ signal }) => loadQueue(examId, assignedTo, signal) : skipToken
  });
  const data = canRead && queue.isFetchedAfterMount ? queue.data : undefined;
  const readReviewers = canManage && assignedTo === undefined && !!data && !data.denied;
  const directory = useQuery({
    ...reads, queryKey: ["question-appeal", authorization, "reviewers", readReviewers],
    queryFn: readReviewers ? ({ signal }) => loadReviewers(signal) : skipToken
  });

  function updateAppeal(id: string, update: (item: PublishedQuestionAppeal) => PublishedQuestionAppeal, accepted = false) {
    // 已提交意见比仍在途的队列更新。摘要补读只合并名称和学科，不中断正常刷新。
    if (accepted) void client.cancelQueries({ queryKey, exact: true });
    client.setQueryData<Queue>(queryKey, current => current && !current.denied && current.appeals.some(item => item.id === id)
      ? { appeals: current.appeals.map(item => item.id === id ? update(item) : item) }
      : undefined);
  }

  return {
    appeals: data?.appeals ?? emptyQueue, updatedAt: queue.dataUpdatedAt, updateAppeal,
    loading: queue.isFetching || directory.isFetching,
    error: queue.isFetching ? null : queue.error ?? data?.denied,
    reviewers: directory.isSuccess && !directory.isFetching ? directory.data : [],
    reviewersError: directory.isFetching ? null : directory.error,
    refreshQueue: queue.refetch,
    refreshReviewers: readReviewers ? directory.refetch : undefined
  };
}
