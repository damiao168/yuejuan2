import { useEffect, useState } from "react";
import { Button, Space } from "antd";
import type { QuestionBankSearchPage } from "@edugrade/sdk";
import { questionBankApi } from "../../api/questionBank";
import { getUserErrorMessage } from "../../api/client";
import { hasEveryPermission, sessionAuthorizationKey, type SessionUser } from "../../auth/session";
import { ErrorState } from "../../components/common/PageState";

type HandoffAction = "review" | "publish";
type HandoffPosition = { action: HandoffAction; cursorPath: string[] };

export function QuestionBankHandoffs({ user, onNavigate }: Readonly<{ user: SessionUser; onNavigate: (path: string) => void }>) {
  const canReview = hasEveryPermission(user, ["question_bank:read", "question_bank:review"]);
  const canPublish = hasEveryPermission(user, ["question_bank:read", "question_bank:publish"]);
  if (!canReview && !canPublish) return null;
  // 授权范围变化时丢弃已显示结果和游标，避免把原范围的页传给新请求。
  return <HandoffQueue key={sessionAuthorizationKey(user)} canReview={canReview} canPublish={canPublish} onNavigate={onNavigate} />;
}

function HandoffQueue({ canReview, canPublish, onNavigate }: Readonly<{
  canReview: boolean; canPublish: boolean; onNavigate: (path: string) => void;
}>) {
  const [position, setPosition] = useState<HandoffPosition>({ action: canReview ? "review" : "publish", cursorPath: [] });
  const { action, cursorPath } = position;
  const hasPreviousPage = cursorPath.length > 0;
  // 网关用 start 识别游标首页；省略 cursor 会进入旧偏移路径并失去后续游标。
  const cursor = cursorPath[cursorPath.length - 1] ?? "start";
  const [ownedResult, setOwnedResult] = useState<{ owner: HandoffPosition; page?: QuestionBankSearchPage; error?: string }>();
  const result = ownedResult?.owner === position ? ownedResult : undefined;
  const { page, error } = result ?? {};
  const nextCursor = page?.next_cursor;
  const retry = () => setPosition(current => ({ ...current }));

  useEffect(() => {
    const controller = new AbortController();
    // 每次翻页仍由服务端按实时职责筛选。回退只复用页入口游标，失败后可重试当前页。
    void questionBankApi.searchQuestionBankItems({ query: { pending_action: action, limit: 5, cursor }, signal: controller.signal })
      .then(page => { if (!controller.signal.aborted) setOwnedResult({ owner: position, page }); })
      .catch(cause => { if (!controller.signal.aborted) setOwnedResult({ owner: position, error: getUserErrorMessage(cause, "题库待办读取失败") }); });
    return () => controller.abort();
  }, [action, cursor, position]);

  function selectAction(nextAction: HandoffAction) {
    setPosition(current => current.action === nextAction && !current.cursorPath.length
      ? current
      : { action: nextAction, cursorPath: [] });
  }

  return <section aria-label="题库待办"><h2>题库待办</h2><Space wrap>
    {canReview ? <Button type={action === "review" ? "primary" : "default"} onClick={() => selectAction("review")}>待我审核</Button> : null}
    {canPublish ? <Button type={action === "publish" ? "primary" : "default"} onClick={() => selectAction("publish")}>待我发布</Button> : null}
    <Button loading={!result} onClick={retry}>刷新题库待办</Button>
  </Space>
    {error ? <ErrorState message={error} onRetry={retry} /> : <>
      {page?.items.length === 0 ? <p>{hasPreviousPage ? "当前页没有待办题目，可以返回上一页。" : `当前没有${action === "review" ? "待审核" : "待发布"}题目。`}</p> : null}
      <ul>{page?.items.map(entry => <li key={entry.version.id}><Button type="link" onClick={() => onNavigate(`/question-bank?bank=${encodeURIComponent(entry.item.bank_id)}&item=${encodeURIComponent(entry.item.id)}&version=${encodeURIComponent(entry.version.id)}`)}>{entry.version.stem.slice(0, 120) || entry.item.item_code}</Button> · {entry.version.handoff?.claimed_by ? "已领取" : (action === "review" ? entry.version.handoff?.reviewer_id : entry.version.handoff?.publisher_id) ? "已指派给我" : "待领取"}</li>)}</ul>
    </>}
    {hasPreviousPage || nextCursor ? <Space>
      <Button disabled={!hasPreviousPage} onClick={() => setPosition(current => ({ ...current, cursorPath: current.cursorPath.slice(0, -1) }))}>上一页</Button>
      <span>第 {cursorPath.length + 1} 页</span>
      <Button disabled={!nextCursor} onClick={() => { if (nextCursor) setPosition(current => ({ ...current, cursorPath: [...current.cursorPath, nextCursor] })); }}>下一页</Button>
    </Space> : null}
  </section>;
}
