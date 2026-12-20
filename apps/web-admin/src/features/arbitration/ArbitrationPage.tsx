import { PrivateOpinionDraft } from "../shared/PrivateOpinionDraft";
import { useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { Alert, App, Button, Space } from "antd";
import { RefreshCw } from "lucide-react";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { getBusinessCommandSession } from "../../api/businessCommand";
import { assignArbitrationTask, submitArbitration, type ArbitrationTask } from "../../api/review";
import { sessionAuthorizationKey, type SessionUser } from "../../auth/session";
import { useArbitrationDecision, useArbitrationQueue } from "./arbitrationQueries";
import { hashQueryParam } from "../../router/query";
import { useUnsavedChangesGuard } from "../../router/useUnsavedChangesGuard";
import { loadOpinionDraft, removeOpinionDraft, saveOpinionDraft, useOpinionDraftReloadWarning } from "../../auth/reviewOpinionDraft";
import { GoldCoverageGaps } from "../gold-papers";
import { AnswerGroupingDrawer } from "../answer-groups";
import { ArbitrationTaskRail } from "./ArbitrationTaskRail";
import { ArbitrationWorkspaceMain } from "./ArbitrationWorkspaceMain";
import { ArbitrationDecisionPanel } from "./ArbitrationDecisionPanel";
import {
  arbitrationStatusOptions,
  arbitrationTaskAssignee,
  filterArbitrationTasks,
  type ArbitrationScopeFilter as ScopeFilter,
  type ArbitrationStatusFilter as StatusFilter,
  type ArbitrationDecisionDraft as DecisionDraft
} from "./arbitrationQueue.model";

export function isCurrentArbitrationDetail(detailTaskId: string | undefined, selectedTaskId: string, detailLoading: boolean): boolean {
  return !detailLoading && Boolean(detailTaskId) && detailTaskId === selectedTaskId;
}

export function parseArbitrationScore(value: number | null, maxScore: number): number | null {
  if (value === null) return null;
  const score = Number(value);
  return Number.isFinite(score) && maxScore > 0 && score >= 0 && score <= maxScore ? score : null;
}

function formatError(error: unknown) {
  if (error instanceof ApiClientError) {
    console.warn("仲裁页请求失败", error.status, error.code, error.message);
    return getUserErrorMessage(error, "操作失败，请稍后重试");
  }
  return getUserErrorMessage(error, "操作失败，请稍后重试");
}

function createInitialDraft(task?: ArbitrationTask): DecisionDraft {
  return {
    finalScore: task?.final_score ?? null,
    reason: task?.reason ?? "",
    studentFeedback: task?.student_feedback ?? ""
  };
}
const arbitrationOpinionSource = (task: ArbitrationTask) => `${task.exam_id}:${task.question_id}`;

type ArbitrationProps = Readonly<{ canAssign: boolean; canWork: boolean; canReadAudit: boolean; canReadExams: boolean; currentUser: SessionUser; initialExamId?: string; personalScope?: boolean }>;

function watchSession(notify: () => void) {
  window.addEventListener("business-command-scope-changed", notify);
  return () => window.removeEventListener("business-command-scope-changed", notify);
}

export function ArbitrationPage(props: ArbitrationProps) {
  const session = useSyncExternalStore(watchSession, getBusinessCommandSession, getBusinessCommandSession);
  // 同一用户重新登录也要切断旧裁决和确认框。考试名称和审计另按各自权限读取。
  const authorization = JSON.stringify([sessionAuthorizationKey(props.currentUser), session.generation, props.personalScope, props.canAssign, props.canWork]);
  return <ArbitrationWorkspace key={JSON.stringify([authorization, props.initialExamId])} {...props} authorization={authorization} />;
}

function ArbitrationWorkspace({ authorization, canAssign, canWork, canReadAudit, canReadExams, currentUser, initialExamId = "", personalScope = false }: ArbitrationProps & { authorization: string }) {
  const { message, modal } = App.useApp();
  const actorId = currentUser.id;
  const [scope, setScope] = useState<ScopeFilter>(hashQueryParam("exam") && canAssign ? "all" : "mine");
  const [statusFilter, setStatusFilter] = useState<StatusFilter>(() => {
    const status = hashQueryParam("status");
    return arbitrationStatusOptions.some((option) => option.value === status) ? status as StatusFilter : "active";
  });
  const [keyword, setKeyword] = useState("");
  const assignedTo = arbitrationTaskAssignee(personalScope, currentUser.id, scope, actorId);
  const queue = useArbitrationQueue(authorization, initialExamId, assignedTo, statusFilter, canReadExams);
  const { tasks, examNames, selectedId: selectedTaskId, loading: loadingTasks } = queue;
  const decision = useArbitrationDecision(authorization, initialExamId, assignedTo, selectedTaskId, canReadAudit);
  const { detail, loading: detailLoading, audit } = decision;
  const finalGrade = detail?.finalGrade ?? null;
  const [draftSource, setDraftSource] = useState<typeof detail>(null);
  const [draft, setDraft] = useState<DecisionDraft>(() => createInitialDraft());
  const [draftTouched, setDraftTouched] = useState(false);
  const [draftToReview, setDraftToReview] = useState<DecisionDraft>();
  const [memorySaved, setMemorySaved] = useState(false);
  // 在显示新详情前同步换掉编辑值。否则暂存 effect 可能把上一题的分数写进新题。
  if (draftSource !== detail) {
    const task = detail?.task;
    const saved = task && !detail.fromCommand && task.status !== "submitted"
      ? loadOpinionDraft<DecisionDraft>("arbitration", task.id, arbitrationOpinionSource(task), task.revision)
      : undefined;
    const restored = saved && !saved.needsReview;
    setDraftSource(detail);
    setDraft(restored ? saved.values : createInitialDraft(task));
    setDraftTouched(Boolean(restored));
    setMemorySaved(Boolean(restored));
    setDraftToReview(saved?.needsReview ? saved.values : undefined);
  }
  useOpinionDraftReloadWarning(draftTouched && memorySaved);
  const rememberDraft = () => detail && saveOpinionDraft("arbitration", detail.task.id, arbitrationOpinionSource(detail.task), detail.task.revision, draft);
  useEffect(() => { if (draftTouched && detail?.task.id === selectedTaskId) setMemorySaved(Boolean(rememberDraft())); });
  const [actioning, setActioning] = useState<string | null>(null);
  const [answerGroupingOpen, setAnswerGroupingOpen] = useState(false);
  // 请求取消只覆盖读取。旧确认和写回执还要核对当时的详情，卸载后不能操作新会话的草稿或缓存。
  const current = useRef<typeof detail>(null);
  const confirmation = useRef<ReturnType<typeof modal.confirm> | null>(null);
  useLayoutEffect(() => {
    current.current = detail;
    return () => {
      current.current = null;
      confirmation.current?.destroy();
      confirmation.current = null;
    };
  }, [detail]);
  const canSubmit = canWork && (!personalScope || detail?.task.assigned_to === currentUser.id);

  const filteredTasks = useMemo(() => filterArbitrationTasks(tasks, examNames, initialExamId, statusFilter, keyword), [examNames, initialExamId, keyword, statusFilter, tasks]);

  const selectedTask = useMemo(() => tasks.find((task) => task.id === selectedTaskId), [selectedTaskId, tasks]);
  const maxScore = detail?.question?.score ?? detail?.question?.rubric?.max_score ?? 0;
  const materialsReady = maxScore > 0 && Boolean(detail?.question?.rubric) && detail?.question?.rubric?.status !== "missing";
  const editingDisabled = loadingTasks || Boolean(actioning) || !isCurrentArbitrationDetail(detail?.task.id, selectedTaskId, detailLoading) || detail?.task.status === "submitted";

  useUnsavedChangesGuard({ dirty: draftTouched && !memorySaved, busy: Boolean(actioning), description: "最终分、仲裁说明和学生反馈尚未提交，离开后无法恢复这些内容。" });

  const confirmDraftDiscard = (action: () => void, actionLabel: string) => {
    if (actioning) { message.warning("仲裁操作正在提交，请等待完成后再切换或刷新。"); return; }
    if (!draftTouched || rememberDraft()) { action(); return; }
    confirmation.current = modal.confirm({
      title: "放弃当前未提交的仲裁内容？",
      content: "最终分、仲裁说明和学生反馈目前只在本页，离开当前任务后无法恢复。",
      okText: actionLabel,
      cancelText: "继续编辑",
      onOk: () => { if (detail && current.current === detail) action(); }
    });
  };

  const refreshCurrent = async () => {
    confirmDraftDiscard(() => { void refreshWithoutDraft(); }, "放弃并刷新");
  };

  const refreshWithoutDraft = async () => {
    const result = await queue.refresh();
    // 刷新可能已改选首项。新任务由查询自动加载，不能再请求旧详情覆盖它。
    if (result.isSuccess && result.data.tasks.some(task => task.id === selectedTaskId) && current.current === detail) {
      await decision.refresh();
    }
  };

  const assignToMe = async (discardDraft = false) => {
    if (actioning) return;
    if (draftTouched && !discardDraft) {
      confirmDraftDiscard(() => { void assignToMe(true); }, "放弃并分配");
      return;
    }
    if (!canAssign) {
      message.error("当前账号不能分配仲裁任务");
      return;
    }
    if (!detail?.task) {
      message.error("请先选择仲裁任务");
      return;
    }
    if (!isCurrentArbitrationDetail(detail.task.id, current.current?.task.id ?? "", loadingTasks || detailLoading) || current.current !== detail) {
      message.error("仲裁详情正在切换，请等待当前任务加载完成");
      return;
    }
    if (!actorId) {
      message.error("无法识别当前登录用户，请刷新页面后重试");
      return;
    }
    const taskId = detail.task.id;
    setActioning("assign");
    try {
      const result = await assignArbitrationTask(taskId, {
        assigned_to: actorId,
        expected_revision: detail.task.revision
      });
      if (current.current !== detail) return;
      decision.accept(result.arbitration_task);
      message.success("仲裁任务已分配");
      await queue.refresh();
    } catch (error) {
      if (current.current === detail) message.error(formatError(error));
    } finally {
      setActioning(null);
    }
  };

  const submitDecision = async () => {
    if (actioning) return;
    if (!detail?.task) {
      message.error(detailLoading ? "仲裁详情正在切换，请等待当前任务加载完成" : "请先选择仲裁任务");
      return;
    }
    if (!isCurrentArbitrationDetail(detail.task.id, current.current?.task.id ?? "", loadingTasks || detailLoading) || current.current !== detail) {
      message.error("仲裁详情正在切换，请等待当前任务加载完成");
      return;
    }
    const taskId = detail.task.id;
    const expectedRevision = detail.task.revision;
    if (!materialsReady) {
      message.error("本题冻结评分材料不完整，请联系本场考试负责人补齐后重试");
      return;
    }
    if (draft.finalScore === null) {
      message.error("请输入仲裁最终分");
      return;
    }
    const score = parseArbitrationScore(draft.finalScore, maxScore);
    if (score === null) {
      message.error("仲裁最终分必须在 0 到题目满分之间");
      return;
    }
    if (!draft.reason.trim()) {
      message.error("请填写仲裁说明");
      return;
    }
    setActioning("submit");
    try {
      const result = await submitArbitration(taskId, {
        final_score: score,
        reason: draft.reason.trim(),
        student_feedback: draft.studentFeedback.trim(),
        expected_revision: expectedRevision
      });
      if (current.current !== detail) return;
      removeOpinionDraft("arbitration", taskId, arbitrationOpinionSource(detail.task));
      decision.accept(result.arbitration_task, result.final_grade);
      message.success("仲裁结果已提交");
      await queue.refresh();
    } catch (error) {
      if (current.current === detail) message.error(formatError(error));
    } finally {
      setActioning(null);
    }
  };

  const selectTask = (taskId: string) => {
    if (taskId === selectedTaskId) return;
    confirmDraftDiscard(() => { current.current = null; queue.select(taskId); }, "放弃并切换");
  };

  return (
    <div className={tasks.length === 0 && !loadingTasks ? "arbitration-shell empty" : "arbitration-shell"}>
      {detail && detail.task.status !== "submitted" && detail.task.assigned_to === currentUser.id ? <PrivateOpinionDraft<DecisionDraft> key={`${detail.task.id}:${detail.task.revision}`} kind="arbitration" recordId={detail.task.id} source={arbitrationOpinionSource(detail.task)} sourceRevision={detail.task.revision} dirty={draftTouched} busy={Boolean(actioning)} values={draft} onRestore={(values,needsReview)=>{if(needsReview){setDraftToReview(values);return;}setDraft(values);setDraftTouched(true);}} /> : null}
      {draftToReview && detail ? <Alert type="warning" message="已有另一版未提交裁决，请核对后恢复" description="核对当前材料后，可恢复旧输入；恢复不会自动提交或跳过当前修订校验。" action={<><Button onClick={() => { setDraft(draftToReview); setDraftTouched(true); setDraftToReview(undefined); }}>已核对，恢复旧输入</Button><Button onClick={() => { removeOpinionDraft("arbitration", detail.task.id, arbitrationOpinionSource(detail.task)); setDraftToReview(undefined); }}>放弃旧输入</Button></>} /> : null}
      <section className="arbitration-topbar">
        <div>
          <Space>
            <h1>{personalScope ? "我的仲裁任务" : "双评仲裁"}</h1>
          </Space>
          <p>对比两次评分及其依据，确认最终得分。</p>
        </div>
        <Space wrap>
          {!personalScope ? (
            <Button disabled={!selectedTask?.exam_id && !initialExamId} onClick={() => setAnswerGroupingOpen(true)}>
              相似答案分组
            </Button>
          ) : null}
          <Button disabled={Boolean(actioning)} icon={<RefreshCw size={16} />} onClick={() => void refreshCurrent()} loading={loadingTasks || detailLoading}>
            刷新
          </Button>
        </Space>
      </section>

      {!personalScope ? <GoldCoverageGaps examId={initialExamId} /> : null}

      <div className="arbitration-body">
        <ArbitrationTaskRail personalScope={personalScope} scope={scope} statusFilter={statusFilter} keyword={keyword}
          totalTasks={tasks.length} tasks={filteredTasks} selectedTaskId={selectedTaskId} examNames={examNames}
          canReadExams={canReadExams} actioning={Boolean(actioning)} loading={loadingTasks} error={queue.error ? formatError(queue.error) : null}
          hasMoreTasks={queue.hasMore} loadingMoreTasks={queue.loadingMore}
          onScopeChange={(value) => confirmDraftDiscard(() => setScope(value), "放弃并筛选")}
          onStatusChange={(value) => confirmDraftDiscard(() => setStatusFilter(value), "放弃并筛选")}
          onKeywordChange={setKeyword} onSelect={selectTask} onRetry={() => { void queue.refresh(); }}
          onLoadMore={() => { void queue.loadMore().then(result => { if (result.error && current.current === detail) message.error(formatError(result.error)); }); }} />
        <section className="arbitration-workspace">
          <ArbitrationWorkspaceMain detail={detail} loading={detailLoading} error={decision.error ? formatError(decision.error) : null} examNames={examNames}
            canReadExams={canReadExams} currentUserId={currentUser.id} maxScore={maxScore} onRetry={() => { void decision.refresh(); }} />
          <ArbitrationDecisionPanel selectedTask={selectedTask} detail={detail} draft={draft} draftTouched={draftTouched}
            finalGrade={finalGrade} maxScore={maxScore} actioning={actioning} editingDisabled={editingDisabled}
            canAssign={canAssign} canSubmit={canSubmit && materialsReady} auditLoading={audit.isFetching} auditError={audit.error ? formatError(audit.error) : null} auditLogs={audit.isSuccess ? audit.data : []}
            setDraft={setDraft} setDraftTouched={setDraftTouched} memorySaved={memorySaved} onAssign={() => { void assignToMe(); }} onSubmit={() => { void submitDecision(); }}
            onAuditRetry={() => { if (canReadAudit && detail) void audit.refetch(); }} />
        </section>
      </div>
      <AnswerGroupingDrawer
        open={answerGroupingOpen}
        examId={selectedTask?.exam_id || initialExamId}
        initialQuestionId={selectedTask?.question_id ?? ""}
        canManage={canAssign}
        onClose={() => setAnswerGroupingOpen(false)}
      />
    </div>
  );
}
