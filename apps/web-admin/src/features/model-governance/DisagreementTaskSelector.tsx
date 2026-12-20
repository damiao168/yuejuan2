import { useLayoutEffect, useRef, useState } from "react";
import { skipToken, useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { Alert, Button, Select } from "antd";
import type { AIHumanDisagreement, ReviewTask } from "@edugrade/sdk";
import { assertBusinessCommandSession, isBusinessCommandSessionCurrent, type BusinessCommandSession } from "../../api/businessCommand";
import { getUserErrorMessage } from "../../api/client";
import { listDisagreementReviewTasks } from "../../api/scoringAssurance";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { useBusinessCommandSession } from "../../query/useBusinessCommandSession";

function disagreementTasksKey(authorization: string, session: BusinessCommandSession, tenantID: string, disagreement: AIHumanDisagreement) {
  // 同账号重登、授权调整或分歧来源变化都需要重读可关联任务。
  return ["scoring-assurance", authorization, session.generation, tenantID, "disagreement-tasks",
    disagreement.id, disagreement.exam_id, disagreement.question_id, disagreement.submission_id, disagreement.answer_segment_id] as const;
}

export function DisagreementTaskSelector({ tenantID, disagreement, disabled, onSelect }: Readonly<{
  tenantID: string;
  disagreement: AIHumanDisagreement;
  disabled: boolean;
  onSelect: (task: ReviewTask | undefined) => void;
}>) {
  const client = useQueryClient();
  const { user } = useAuth();
  const session = useBusinessCommandSession();
  const canRead = Boolean(tenantID) && session.scope === `${user.tenant}:${user.id}`;
  const queryKey = disagreementTasksKey(sessionAuthorizationKey(user), session, tenantID, disagreement);
  const scope = JSON.stringify(queryKey);
  const query = useInfiniteQuery({
    queryKey,
    queryFn: canRead ? async ({ pageParam, signal }) => {
      assertBusinessCommandSession(session);
      const response = await listDisagreementReviewTasks(tenantID, disagreement, pageParam, signal);
      signal.throwIfAborted();
      assertBusinessCommandSession(session);
      return response;
    } : skipToken,
    initialPageParam: "",
    getNextPageParam: (page, _pages, _param, cursors) =>
      page.has_more && page.next_cursor?.trim() && !cursors.includes(page.next_cursor) ? page.next_cursor : undefined,
    gcTime: 0,
    staleTime: 0,
    retry: false,
    networkMode: "always",
    refetchOnReconnect: false,
    refetchOnWindowFocus: false
  });
  const [selection, setSelection] = useState<{ scope: string; id: string }>();
  const notifySelection = useRef(onSelect);
  notifySelection.current = onSelect;
  // 在新范围可以操作前清除父表单的任务。父表单重新渲染产生的新回调不影响当前选择。
  useLayoutEffect(() => {
    setSelection(current => current?.scope === scope ? current : undefined);
    notifySelection.current(undefined);
  }, [scope]);

  const tasksByID = new Map<string, ReviewTask>();
  // 目录一旦读取失败就不能沿用前页任务，权限被收回时也要清除已显示的匿名号。
  const pages = query.data?.pages;
  const stalled = pages?.[pages.length - 1]?.has_more && !query.hasNextPage;
  if (canRead && query.isSuccess && !stalled) {
    for (const page of query.data?.pages ?? []) {
      for (const task of page.tasks) if (!tasksByID.has(task.id)) tasksByID.set(task.id, task);
    }
  }
  const tasks = [...tasksByID.values()];
  const loading = canRead && query.isFetching;
  const error = canRead && query.isError && !loading
    ? getUserErrorMessage(query.error, "任务目录暂不可用；请由该校有阅卷权限的管理员核对后重试。")
    : canRead && stalled ? "任务目录分页未能继续，请重试。" : "";
  const selectedID = selection?.scope === scope ? selection.id : undefined;
  const selected = tasks.find(task => task.id === selectedID);
  function selectTask(id?: string) {
    const task = id !== undefined && isBusinessCommandSessionCurrent(session) ? tasksByID.get(id) : undefined;
    setSelection(task ? { scope, id: task.id } : undefined);
    onSelect(task);
  }
  function loadMore() {
    selectTask();
    void query.fetchNextPage({ cancelRefetch: false });
  }
  function retry() {
    selectTask();
    // 续页失败后从第一页重新核对目录，旧页码不能决定后续的选择范围。
    void client.resetQueries({ queryKey, exact: true });
  }

  return <section>
    <p>只显示当前账号可读且属于同一道题、同一份答卷的任务；没有权限时不会扩大检索范围。</p>
    <Select aria-label="关联人工阅卷任务" showSearch optionFilterProp="label" placeholder="按题号或匿名号选择任务" value={selectedID} loading={loading} disabled={disabled || !canRead || loading || Boolean(error)} options={tasks.map(task => ({ value: task.id, label: `${task.exam_name || "本次考试"} · 第${task.question_no}题 · 匿名号${task.anonymous_code} · ${task.assigned_to ? "已分配" : "待分配"}` }))} onChange={selectTask} />
    {selected ? <p role="status">已核对：第 {selected.question_no} 题 · 匿名号 {selected.anonymous_code} · {selected.assigned_to ? "已有阅卷人" : "尚未分配阅卷人"}。关联只记录处理去向，不提交改分。</p> : null}
    {error ? <Alert type="error" showIcon message={error} action={<Button disabled={disabled} onClick={retry}>重试任务目录</Button>} /> : canRead && !loading && !tasks.length ? <p>当前授权范围内暂无匹配任务，请由学校考试负责人核对正式任务后再关联。</p> : null}
    {canRead && query.hasNextPage ? <Button disabled={disabled || loading} onClick={loadMore}>继续查找本题任务</Button> : null}
  </section>;
}
