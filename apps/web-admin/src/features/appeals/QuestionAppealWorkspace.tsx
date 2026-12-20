import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { skipToken, useQuery } from "@tanstack/react-query";
import { Alert, App, Button, Drawer, Typography } from "antd";
import { usePageLoading, usePageVisible } from "../../components/common/pageReadiness";
import {
  decideQuestionAppeal,
  resolveQuestionAppeal,
  restartQuestionAppealReview,
  startQuestionAppealReview,
  submitQuestionAppealReviewOpinion,
  type PublishedQuestionAppeal,
  type PublishedQuestionAppealContext
} from "../../api/questionAppeals";
import { ApiClientError, getUserErrorMessage } from "../../api/client";
import { isBusinessCommandSessionCurrent, type BusinessCommandSession } from "../../api/businessCommand";
import { listRegradeJobs } from "../../api/scoreReleases";
import { useAuth } from "../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../auth/session";
import { QuestionAppealActions, QuestionAppealEvidence, QuestionAppealFeedback, QuestionAppealIdentityHeader, QuestionAppealQueue, QuestionAppealResolution, QuestionAppealSummary, questionAppealBusinessSummary } from "./QuestionAppealViews";
import { questionAppealRubricPoints } from "./questionAppealPresentation";
import { QuestionAppealRegradeLaunch } from "./QuestionAppealRegradeLaunch";
import { useUnsavedChangesGuard } from "../../router/useUnsavedChangesGuard";
import { QuestionAppealReviewOpinionPanel, type ReviewOpinionChoice } from "./QuestionAppealReviewOpinionPanel";
import { loadOpinionDraft, removeOpinionDraft, saveOpinionDraft, useOpinionDraftReloadWarning } from "../../auth/reviewOpinionDraft";
import { PrivateOpinionDraft } from "../shared/PrivateOpinionDraft";
import { routeQueryParam } from "../../router/query";
import { canAssignSubjectTask } from "../../constants/teachingSubjects";
import { useBusinessCommandSession } from "../../query/useBusinessCommandSession";
import { QuestionAppealRestartReview } from "./QuestionAppealRestartReview";
import { useQuestionAppealIdentities, useQuestionAppealMaterials } from "./useQuestionAppealMaterials";
import { useQuestionAppealQueue } from "./useQuestionAppealQueue";

type LocalOpinion = { publicResponse: string; reviewOpinion: ReviewOpinionChoice | ""; suggestedScore?: number; reviewExplanation: string; regradeJobID: string; resolutionID: string };

function appealRegradeJobsKey(userID: string, appeal: PublishedQuestionAppeal | undefined, refresh: number) {
  return ["question-appeal", "regrade-jobs", userID, appeal?.tenant_id, appeal?.exam_id, appeal?.id, appeal?.revision, refresh] as const;
}

function messageFor(error: unknown) {
  return getUserErrorMessage(error, "操作失败，请稍后重试");
}

function reviewOpinionMessage(error: unknown) {
  if (error instanceof ApiClientError && error.code === "appeal_source_release_invalid") return "学校已更新当前公布成绩，意见未提交，填写内容已保留。请联系学校管理员重新核对本申请的成绩版本。";
  if (error instanceof ApiClientError && error.code === "resource_version_conflict") return "本申请已被其他人更新，意见未提交，填写内容已保留。请先复制说明，再刷新申请核对当前分派与处理状态。";
  return messageFor(error);
}

function canSubmitTeacherOpinion(appeal: PublishedQuestionAppeal | undefined, canManage: boolean, canWork: boolean, currentUserId: string) {
  // 教师只可对分派给本人且仍在复核中的申请提交意见；管理员走独立结论入口。
  return !canManage && canWork && Boolean(currentUserId) && appeal?.assigned_to === currentUserId && appeal.status === "under_review";
}

type QuestionAppealWorkspaceProps = Readonly<{
  examId?: string; canManage: boolean; canWork: boolean; canRead?: boolean; canManageScores?: boolean;
  currentUserId?: string; personalScope?: boolean; onNavigate?: (path: string) => void; onChanged?: () => void;
  canReadIdentities?: boolean; examLabels?: Readonly<Record<string, string>>;
  onEditorStateChange?: (state: { dirty: boolean; busy: boolean }) => void;
}>;

export function QuestionAppealWorkspace(props: QuestionAppealWorkspaceProps) {
  const { user } = useAuth();
  const session = useBusinessCommandSession();
  // 锁屏时页面可能尚未卸载。管理入口可省略操作人，个人队列必须明确指向当前账号。
  if (session.scope !== `${user.tenant}:${user.id}` || (props.currentUserId && props.currentUserId !== user.id) || (props.personalScope && !props.currentUserId)) return null;
  // 同账号重登、学校范围或权限变化时也要丢弃旧队列与编辑状态。
  const authorization = JSON.stringify([sessionAuthorizationKey(user), session.generation, props.currentUserId, props.examId,
    props.personalScope, props.canRead, props.canManage, props.canWork, props.canReadIdentities, props.canManageScores]);
  return <ScopedQuestionAppealWorkspace key={authorization} {...props} authorization={authorization} session={session} />;
}

function ScopedQuestionAppealWorkspace({ authorization, session, examId = "", canManage, canWork, canRead = canManage || canWork, canManageScores = false, canReadIdentities = false, examLabels = {}, currentUserId = "", personalScope = false, onNavigate, onChanged, onEditorStateChange }: QuestionAppealWorkspaceProps & { authorization: string; session: BusinessCommandSession }) {
  const { modal } = App.useApp();
  const queue = useQuestionAppealQueue(authorization, examId, canRead, canManage, personalScope ? currentUserId : undefined);
  const { appeals, reviewers, loading } = queue;
  const error = queue.error ? messageFor(queue.error) : "";
  const reviewersError = queue.reviewersError ? messageFor(queue.reviewersError) : "";
  const [selectedId, setSelectedId] = useState("");
  const [contextRevision, setContextRevision] = useState(0);
  const selected = canRead ? appeals.find((appeal) => appeal.id === selectedId) : undefined;
  const { context: loaded, detail, summary, answerImageURL, retryImage } = useQuestionAppealMaterials(authorization, selected, contextRevision, personalScope ? currentUserId : undefined);
  // 当前材料还包含摘要补读和提交回执。切换时立即隐藏旧快照，不等待表单 effect 清理。
  const [snapshot, setContext] = useState<PublishedQuestionAppealContext | null>(null);
  const context = loaded && snapshot?.appeal.id === loaded.appeal.id ? snapshot : null;
  const [actionError, setContextError] = useState("");
  const contextError = detail.isError ? messageFor(detail.error) : context ? actionError : "";
  const pageVisible = usePageVisible();
  // 初次只读取队列；用户选中记录后，再等待该申请的依据或失败说明。
  usePageLoading(canRead && (loading || Boolean(selected && !context && !contextError)));
  const [actioning, setActioning] = useState(false);
  const [assignedTo, setAssignedTo] = useState("");
  const [regradeJobID, setRegradeJobID] = useState("");
  const [notice, setNotice] = useState("");
  const [publicResponse, setPublicResponse] = useState("");
  const [reviewOpinion, setReviewOpinion] = useState<ReviewOpinionChoice | "">("");
  const [suggestedScore, setSuggestedScore] = useState<number | undefined>();
  const [reviewExplanation, setReviewExplanation] = useState("");
  const [resolutionID, setResolutionID] = useState("");
  const [draftTouched, setDraftTouched] = useState(false);
  const [draftConflict, setDraftConflict] = useState<LocalOpinion>();
  const [memorySaved, setMemorySaved] = useState(false);
  const identities = useQuestionAppealIdentities(authorization, appeals, queue.updatedAt, canRead && canReadIdentities && !personalScope);
  const studentLabels = identities.isSuccess && !identities.isFetching ? identities.data : {};
  const identityError = identities.isError ? messageFor(identities.error) : "";
  const selectedIdRef = useRef(selectedId);
  selectedIdRef.current = selectedId;
  const busyRef = useRef(false);
  // 写入可能在锁屏或换授权后才完成，旧回执不能清除新会话的草稿或触发下一轮读取。
  const mounted = useRef(true);
  const isCurrent = useCallback(() => mounted.current && isBusinessCommandSessionCurrent(session), [session]);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  useUnsavedChangesGuard({ dirty: draftTouched && !memorySaved, busy: actioning, description: "当前意见尚未保存，离开后无法恢复。" });
  useOpinionDraftReloadWarning(draftTouched && memorySaved);
  const rememberOpinion = () => context && saveOpinionDraft("question-appeal", context.appeal.id, context.appeal.review_source_release_id || context.appeal.source_release_id, context.appeal.revision, { publicResponse, reviewOpinion, suggestedScore, reviewExplanation, regradeJobID, resolutionID });
  // 仅缓存当前已载入申请的主动输入；读取新申请时不携带上一条意见。
  useEffect(() => {
    if (draftTouched && context?.appeal.id === selectedId) setMemorySaved(Boolean(rememberOpinion()));
  });
  useEffect(() => { onEditorStateChange?.({ dirty: draftTouched, busy: actioning }); }, [draftTouched, actioning, onEditorStateChange]);

  const changeSelection = (next: () => void) => {
    if (busyRef.current) return;
    if (!draftTouched || rememberOpinion()) { setDraftTouched(false); next(); return; }
    modal.confirm({ title: "放弃未提交内容？", content: "当前意见、回复和复评选择尚未提交，离开后无法恢复。", okText: "放弃并继续", cancelText: "继续编辑", onOk: () => { if (isCurrent()) { setDraftTouched(false); next(); } } });
  };

  useEffect(() => {
    // 旧书签也只能预选当前授权队列中的申请，不能据地址参数直接读取材料。
    const linked = routeQueryParam("appeal");
    setSelectedId(current => appeals.some(item => item.id === current) ? current : appeals.some(item => item.id === linked) ? linked : "");
  }, [appeals]);
  // 仅完整读取材料时初始化表单。重试图像、补读摘要和提交回执都不得冲掉编辑中的输入。
  useEffect(() => {
    setContext(loaded);
    setContextError("");
    const appeal = loaded?.appeal;
    const saved = appeal && loadOpinionDraft<LocalOpinion>("question-appeal", appeal.id, appeal.review_source_release_id || appeal.source_release_id, appeal.revision);
    const draft = saved && !saved.needsReview ? saved.values : undefined;
    const eligible = loaded?.release_history.filter(release => release.eligible_for_resolution) ?? [];
    setAssignedTo(appeal?.assigned_to ?? "");
    setPublicResponse(draft?.publicResponse ?? appeal?.public_response ?? "");
    setReviewOpinion(draft?.reviewOpinion ?? appeal?.review_opinion?.opinion ?? "");
    setSuggestedScore(draft ? draft.suggestedScore : appeal?.review_opinion?.suggested_score);
    setReviewExplanation(draft?.reviewExplanation ?? appeal?.review_opinion?.explanation ?? "");
    setRegradeJobID(draft?.regradeJobID ?? "");
    setResolutionID(draft && eligible.some(release => release.id === draft.resolutionID) ? draft.resolutionID : eligible.length === 1 ? eligible[0].id : "");
    setDraftConflict(saved?.needsReview ? saved.values : undefined);
    setDraftTouched(Boolean(draft));
    setMemorySaved(Boolean(draft));
  }, [loaded]);

  const regradeAppeal = context && context.appeal.id === selectedId ? context.appeal : undefined;
  const canReadRegrades = canManageScores && regradeAppeal !== undefined;
  const regradeQuery = useQuery({
    queryKey: appealRegradeJobsKey(currentUserId, regradeAppeal, contextRevision),
    queryFn: canManageScores && regradeAppeal ? ({ signal }) => listRegradeJobs(regradeAppeal.exam_id, signal) : skipToken,
    staleTime: 0,
    gcTime: 0,
    retry: false
  });
  // 在重新读取完成前隐藏旧选项。缓存按当前用户及申诉修订隔离，刷新任务不会重置回复草稿。
  const regradeJobs = canReadRegrades && regradeAppeal && !regradeQuery.isFetching && !regradeQuery.isError
    ? (regradeQuery.data?.regrade_jobs ?? []).filter((job) => {
      const submissions = job.selector?.submission_ids;
      const band = job.selector?.score_band;
      const score = regradeAppeal.review_source_score ?? regradeAppeal.source_score;
      return job.status !== "cancelled" && job.question_id === regradeAppeal.question_id
        && job.source_release_id === (regradeAppeal.review_source_release_id || regradeAppeal.source_release_id)
        && (!submissions?.length || submissions.includes(regradeAppeal.submission_id))
        && (band?.min == null || score >= band.min) && (band?.max == null || score <= band.max);
    }) : [];
  const regradeError = canReadRegrades && !regradeQuery.isFetching && regradeQuery.isError ? messageFor(regradeQuery.error) : "";
  const reloadRegrades = () => { if (canReadRegrades) void regradeQuery.refetch(); };

  const selectedSubject = context?.appeal.id === selectedId ? context.appeal.exam_subject : selected?.exam_subject;
  const eligibleReviewers = useMemo(() => reviewers.filter(user => canAssignSubjectTask(user, selectedSubject, "teacher")), [reviewers, selectedSubject]);
  const nextPending = appeals.find(appeal => appeal.id !== selectedId && ["submitted", "under_review", "upheld_pending_regrade"].includes(appeal.status) && (canManage || !appeal.review_opinion));
  const points = questionAppealRubricPoints(context?.rubric_snapshot);
  // 结论仅由管理员提交；教师通过独立意见入口移交，不以工作权限直接结案。
  const canDecide = canManage;
  const canSubmitOpinion = canSubmitTeacherOpinion(context?.appeal, canManage, canWork, currentUserId);
  const resolutionOptions = context?.release_history.filter((release) => release.id && release.eligible_for_resolution).map((release) => ({ value: release.id, label: `第 ${release.version} 版 · ${release.reason}` })) ?? [];
  const refreshQueue = async () => {
    if (!canRead || !isCurrent()) return;
    const result = await queue.refreshQueue();
    if (isCurrent() && result.isSuccess && !result.data.denied) await queue.refreshReviewers?.();
  };
  const refreshSelected = async () => {
    // 写入已受理，等队列和目录刷新后再重读材料并通知父页面。读取失败单独提示，不重发写入。
    await refreshQueue();
    if (!isCurrent()) return;
    setContextRevision((value) => value + 1); onChanged?.();
  };
  const rereadSelectedSummary = async () => {
    if (!context || busyRef.current || summary.isFetching) return;
    const result = await summary.refetch({ cancelRefetch: false });
    // 重读失败时保留缺名称的提示和重试入口，其他材料与草稿仍可用。
    if (!isCurrent() || !result.isSuccess || result.data.id !== context.appeal.id || selectedIdRef.current !== result.data.id) return;
    const { id, exam_name, exam_subject } = result.data;
    setContext((current) => current?.appeal.id === id ? { ...current, appeal: { ...current.appeal, exam_name, exam_subject } } : current);
    queue.updateAppeal(id, item => ({ ...item, exam_name, exam_subject }));
  };
  const assign = async () => {
    if (!selected || !eligibleReviewers.some(user => user.id === assignedTo) || !canManage || busyRef.current) return;
    busyRef.current = true; setActioning(true);
    try {
      // 分派依据当前队列版本，独立加载的详情不能替代 selected.revision。
      await startQuestionAppealReview(selected.id, { assigned_to: assignedTo, expected_revision: selected.revision });
      if (!isCurrent()) return;
      setNotice("已分派给阅卷教师处理。"); await refreshSelected();
    } catch (error_) { setContextError(messageFor(error_)); }
    finally { busyRef.current = false; setActioning(false); }
  };
  const decide = async (decision: "reject" | "refer_regrade") => {
    if (!context || !canDecide || busyRef.current) return;
    if (!publicResponse.trim()) { setContextError("请填写给学生的复核回复。"); return; }
    if (decision === "refer_regrade" && (!canManageScores || !regradeJobs.some((job) => job.id === regradeJobID))) { setContextError("请先创建或选择同题同发布版本的复评任务。"); return; }
    const appealID = context.appeal.id;
    busyRef.current = true; setActioning(true);
    try {
      // 处理结论依据当前展示的详情版本，不使用可能已经刷新的队列版本。
      await decideQuestionAppeal(context.appeal.id, {
        decision,
        public_response: publicResponse.trim(),
        ...(decision === "refer_regrade" ? { regrade_job_id: regradeJobID.trim() } : {}),
        expected_revision: context.appeal.revision
      });
      if (!isCurrent() || selectedIdRef.current !== appealID) return;
      removeOpinionDraft("question-appeal", appealID, context.appeal.review_source_release_id || context.appeal.source_release_id);
      setDraftTouched(false); setNotice(decision === "reject" ? "已答复学生，原成绩保持不变。" : "已关联受治理的题目级复评任务。"); await refreshSelected();
    } catch (error_) { setContextError(messageFor(error_)); }
    finally { busyRef.current = false; setActioning(false); }
  };

  const restartReview = async (reason: string) => {
    if (!context || !canManage || context.appeal.status !== "upheld_pending_regrade" || busyRef.current) return;
    const appeal = context.appeal;
    busyRef.current = true; setActioning(true); setContextError("");
    try {
      await restartQuestionAppealReview(appeal.id, { expected_revision: appeal.revision, reason });
      if (!isCurrent() || selectedIdRef.current !== appeal.id) return;
      // 原申请不变；旧轮次草稿不能在最新成绩的复核中自动成为新意见。
      removeOpinionDraft("question-appeal", appeal.id, appeal.source_release_id);
      if (appeal.review_source_release_id) removeOpinionDraft("question-appeal", appeal.id, appeal.review_source_release_id);
      setDraftTouched(false); setDraftConflict(undefined); setMemorySaved(false);
      setReviewOpinion(""); setReviewExplanation(""); setSuggestedScore(undefined); setPublicResponse(""); setRegradeJobID(""); setResolutionID("");
      setNotice("已基于最新公布成绩重新处理，请重新核对并提交本轮复核意见。原申请和历史意见仍保留。");
      await refreshSelected();
    } catch (cause) { setContextError(messageFor(cause)); }
    finally { busyRef.current = false; setActioning(false); }
  };

  const submitOpinion = async () => {
    if (!context || !canSubmitOpinion || busyRef.current) return;
    if (!reviewOpinion || !reviewExplanation.trim()) { setContextError("请选择复核意见并填写依据与说明。"); return; }
    if (suggestedScore !== undefined && (!Number.isFinite(suggestedScore) || suggestedScore < 0 || suggestedScore > (context.appeal.review_source_max_score ?? context.appeal.source_max_score))) { setContextError("建议分值必须在本题零分与满分之间。"); return; }
    const appealID = context.appeal.id;
    busyRef.current = true; setActioning(true); setContextError("");
    try {
      // 按教师实际核对的详情修订提交；冲突或当前成绩换版时保留输入，不自动改用新版重发意见。
      const response = await submitQuestionAppealReviewOpinion(appealID, { opinion: reviewOpinion, ...(suggestedScore === undefined ? {} : { suggested_score: suggestedScore }), explanation: reviewExplanation.trim(), expected_revision: context.appeal.revision });
      if (!isCurrent() || selectedIdRef.current !== appealID) return;
      removeOpinionDraft("question-appeal", appealID, context.appeal.review_source_release_id || context.appeal.source_release_id);
      setContext((current) => current?.appeal.id === appealID ? { ...current, appeal: response.appeal } : current);
      queue.updateAppeal(appealID, () => response.appeal, true);
      setDraftTouched(false); setNotice(`${questionAppealBusinessSummary(response.appeal, examLabels)}：复核意见已保存并移交学校管理员。成绩尚未改变，请等待管理员继续处理。`); onChanged?.();
    } catch (cause) { setContextError(reviewOpinionMessage(cause)); }
    finally { busyRef.current = false; setActioning(false); }
  };

  const resolve = async () => {
    if (!context || !canManage || busyRef.current || !resolutionID || !publicResponse.trim()) return;
    busyRef.current = true; setActioning(true);
    try {
      await resolveQuestionAppeal(context.appeal.id, { new_release_id: resolutionID, public_response: publicResponse.trim(), expected_revision: context.appeal.revision });
      if (!isCurrent()) return;
      removeOpinionDraft("question-appeal", context.appeal.id, context.appeal.review_source_release_id || context.appeal.source_release_id);
      setDraftTouched(false); setNotice("结果已公布，学生可以在我的复核申请中查看回复和成绩版本。"); await refreshSelected();
    } catch (cause) { setContextError(messageFor(cause)); }
    finally { busyRef.current = false; setActioning(false); }
  };

  if (!canRead) return null;
  return <section className="question-appeal-workspace" aria-labelledby="question-appeal-title">
    {/* 普通刷新只更新队列、姓名和目录，不替换正在核对的材料及未提交意见。 */}
    <QuestionAppealSummary appeals={appeals} loading={loading} actioning={actioning} error={error} identityError={identityError} examLabels={examLabels} onRefresh={() => { if (!busyRef.current && !loading) void refreshQueue(); }} />
    <QuestionAppealQueue appeals={appeals} selectedId={selectedId} personalScope={personalScope} examLabels={examLabels} studentLabels={studentLabels} onSelect={(id) => changeSelection(() => setSelectedId(id))} />
    {/* Drawer 默认挂到 body；候选页面尚未显示时保持关闭，避免绕过隐藏容器提前弹出材料。 */}
    <Drawer width={760} open={pageVisible && Boolean(selected)} title={selected ? `${questionAppealBusinessSummary(selected, examLabels)}复核材料` : "复核材料"} onClose={() => changeSelection(() => setSelectedId(""))}>
      {selected && error ? <Alert type="warning" showIcon message="申请队列刷新失败" description={error} /> : null}
      {contextError ? <Alert type="error" showIcon message="无法处理此申诉" description={contextError} action={selected && detail.isError ? <Button onClick={() => void detail.refetch()}>重新读取复核材料</Button> : undefined} /> : null}
      {!context && !contextError ? <Typography.Text type="secondary">正在加载发布版本依据…</Typography.Text> : null}
      {context ? <div className="question-appeal-context">
        {draftConflict ? <Alert type="warning" showIcon message="已有另一版未提交意见，请核对后恢复" description="请核对当前材料后决定是否继续使用旧输入；恢复后仍需显式提交，服务端继续校验当前修订。" action={<><Button disabled={actioning} onClick={() => { setPublicResponse(draftConflict.publicResponse); setReviewOpinion(draftConflict.reviewOpinion); setSuggestedScore(draftConflict.suggestedScore); setReviewExplanation(draftConflict.reviewExplanation); setRegradeJobID(draftConflict.regradeJobID); setResolutionID(draftConflict.resolutionID); setDraftTouched(true); setDraftConflict(undefined); }}>已核对，恢复旧输入</Button><Button disabled={actioning} onClick={() => { removeOpinionDraft("question-appeal", context.appeal.id, context.appeal.review_source_release_id || context.appeal.source_release_id); setDraftConflict(undefined); }}>放弃旧输入</Button></>} /> : null}
        {notice && nextPending ? <Button disabled={actioning} onClick={() => changeSelection(() => { setNotice(""); setSelectedId(nextPending.id); })}>下一条待办</Button> : null}
        <QuestionAppealIdentityHeader appeal={context.appeal} examLabels={examLabels} studentLabels={studentLabels} personalScope={personalScope} summaryLoading={summary.isFetching} onReloadSummary={() => void rereadSelectedSummary()} />
        <QuestionAppealEvidence context={context} answerImageURL={answerImageURL} points={points} />
        {retryImage ? <Button onClick={retryImage}>重新读取答题图</Button> : null}
        <QuestionAppealFeedback notice={notice} reviewersError={reviewersError} publicResponse={context.appeal.public_response} />
        {canSubmitOpinion || (canManage && ["under_review", "upheld_pending_regrade"].includes(context.appeal.status)) ? <output className="question-appeal-draft-note" role="status"><Typography.Text type={draftTouched ? "warning" : "secondary"}>{draftTouched ? memorySaved ? "未提交；本次会话已暂存，需保存私有草稿才能在刷新后恢复。" : "有未提交内容；离开后无法恢复。" : "提交后才会正式保存。"}</Typography.Text></output> : null}
        {canSubmitOpinion || (canManage && ["under_review", "upheld_pending_regrade"].includes(context.appeal.status)) ? <PrivateOpinionDraft<LocalOpinion> key={`${context.appeal.id}:${context.appeal.revision}`} kind="question-appeal" recordId={context.appeal.id} source={context.appeal.source_release_id} sourceRevision={context.appeal.revision} dirty={draftTouched} busy={actioning} values={{publicResponse,reviewOpinion,suggestedScore,reviewExplanation,regradeJobID,resolutionID}} onRestore={(values,needsReview)=>{if(needsReview){setDraftConflict(values);return;}setPublicResponse(values.publicResponse);setReviewOpinion(values.reviewOpinion);setSuggestedScore(values.suggestedScore);setReviewExplanation(values.reviewExplanation);setRegradeJobID(values.regradeJobID);setResolutionID(values.resolutionID);setDraftTouched(true);}} /> : null}
        {context.appeal.review_source_release_id && context.appeal.review_source_release_id !== context.appeal.source_release_id ? <Alert type="info" showIcon message={`本轮复核基于最新公布成绩：${context.appeal.review_source_score ?? "—"} / ${context.appeal.review_source_max_score ?? "—"}`} description="原申请的成绩与原复核意见仍保留在历史记录中，不作为本轮意见。" /> : null}
        <QuestionAppealReviewOpinionPanel saved={context.appeal.review_opinion} pending={context.appeal.status === "under_review"} canSubmit={canSubmitOpinion} opinion={reviewOpinion} suggestedScore={suggestedScore} explanation={reviewExplanation} maxScore={context.appeal.review_source_max_score ?? context.appeal.source_max_score} busy={actioning}
          onOpinionChange={(value) => { setReviewOpinion(value); setDraftTouched(true); }} onScoreChange={(value) => { setSuggestedScore(value); setDraftTouched(true); }} onExplanationChange={(value) => { setReviewExplanation(value); setDraftTouched(true); }} onSubmit={() => void submitOpinion()} />
        <QuestionAppealActions status={context.appeal.status} canManage={canManage} assignedTo={eligibleReviewers.some(user => user.id === assignedTo) ? assignedTo : ""} reviewers={eligibleReviewers}
          canDecide={canDecide} canManageScores={canManageScores} publicResponse={publicResponse} onPublicResponseChange={(value) => { setPublicResponse(value); setDraftTouched(true); }} onReloadRegrades={reloadRegrades} regradeOptions={regradeJobs.map((job) => ({ value: job.id, label: `${job.reason_text} · ${job.affected_count} 份答卷` }))} regradeError={regradeError}
          actioning={actioning} regradeJobID={regradeJobID} onAssignedToChange={setAssignedTo} onRegradeJobIDChange={(id) => { setRegradeJobID(id); setDraftTouched(true); }}
          onAssign={() => { void assign(); }} onDecide={(decision) => { void decide(decision); }} />
        {canManage && canManageScores && context.appeal.status === "under_review" ? <QuestionAppealRegradeLaunch onRecoveredResponse={setPublicResponse} currentUserId={currentUserId} key={`${context.appeal.id}:${context.appeal.review_source_release_id || context.appeal.source_release_id}`} appeal={context.appeal} reviewers={reviewers} response={publicResponse} busy={actioning} onWorkingChange={(working) => { busyRef.current = working; setActioning(working); }} onCreated={(id) => { setRegradeJobID(id); reloadRegrades(); setDraftTouched(true); }} onLinked={() => { removeOpinionDraft("question-appeal", context.appeal.id, context.appeal.review_source_release_id || context.appeal.source_release_id); setDraftTouched(false); setNotice("已创建并关联本次复评，请到考试成绩工作台继续处理。"); void refreshSelected(); }} /> : null}
        {canManage && context.appeal.status === "upheld_pending_regrade" ? <QuestionAppealRestartReview key={context.appeal.id} busy={actioning} onRestart={restartReview} /> : null}
        {canManage && context.appeal.status === "upheld_pending_regrade" ? <QuestionAppealResolution options={resolutionOptions} resolutionID={resolutionID} publicResponse={publicResponse} actioning={actioning} onResolutionChange={(value) => { setResolutionID(value); setDraftTouched(true); }} onPublicResponseChange={(value) => { setPublicResponse(value); setDraftTouched(true); }} onResolve={() => void resolve()} /> : null}
        {canManageScores && onNavigate && ["under_review", "upheld_pending_regrade"].includes(context.appeal.status) ? <Button disabled={actioning} onClick={() => changeSelection(() => onNavigate(`/exams/${encodeURIComponent(context.appeal.exam_id)}/scores?appeal=${encodeURIComponent(context.appeal.id)}${context.appeal.regrade_job_id ? `&regrade=${encodeURIComponent(context.appeal.regrade_job_id)}` : ""}`))}>继续本次复评与发布</Button> : null}
      </div> : null}
    </Drawer>
  </section>;
}
