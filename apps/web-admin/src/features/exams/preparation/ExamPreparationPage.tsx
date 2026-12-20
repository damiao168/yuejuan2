import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Alert, App, Button, Checkbox, Modal, Space } from "antd";
import { ArrowRight, ClipboardCheck, RefreshCw, Save } from "lucide-react";
import { ApiClientError, getSafeUserText, getUserErrorMessage } from "../../../api/client";
import { confirmExamReadiness, getExamReadiness, type ExamReadiness } from "../../../api/configuration";
import { getExam, refreshExamCandidates, updateExam, type Exam } from "../../../api/exams";
import { listClasses, listGrades, type Grade, type SchoolClass } from "../../../api/org";
import { useAuth } from "../../../auth/AuthContext";
import { sessionAuthorizationKey } from "../../../auth/session";
import { ErrorState, LoadingState } from "../../../components/common/PageState";
import { preparationSteps } from "./preparationSteps";
import { ExamScoringPreparation } from "../../assessment/ExamScoringPreparation";
import { classCohortLabel, gradeCohortGroups, gradeCohortLabel } from "../../members/gradeCohortPresentation";

export function readinessCheckRoute(examId: string, section: string) {
  if (section === "exam") return `/exams?edit_exam=${encodeURIComponent(examId)}&target=scope`;
  const routeSection = preparationSteps.find((step) => step.key === section)?.route ?? "settings";
  return `/exams/${encodeURIComponent(examId)}/${routeSection}`;
}

// 每个年级只替换本组勾选，保留其他年级已选班级。
export function mergeClassSelection(selected: string[], groupIds: string[], groupValues: string[]) {
  const group = new Set(groupIds);
  return [...selected.filter((id) => !group.has(id)), ...groupValues];
}

function formatError(error: unknown) {
  if (error instanceof ApiClientError) {
    console.error(`开考准备操作失败：${error.status} ${error.code}`, error);
    return getUserErrorMessage(error, "操作失败，请稍后重试");
  }
  return getUserErrorMessage(error, "操作失败，请稍后重试");
}

const questionTypeLabels: Record<string, string> = {
  single_choice: "单选题",
  multiple_choice: "多选题",
  true_false: "判断题",
  fill_blank: "填空题",
  numeric: "数值题",
  formula: "公式题",
  short_answer: "简答题",
  calculation: "计算题",
  essay: "作文",
  discussion: "论述题",
  coding: "编程题"
};

interface PreparationFreezeReview {
  examId: string;
  version: number;
  configurationHash: string;
}

function hasReadinessConfirmation(readiness?: ExamReadiness) {
  // 后续阅卷阶段 confirmed 可能为 false；服务端只返回仍匹配当前配置的已通过快照。
  return Boolean(readiness?.confirmed || (readiness?.snapshot_id && readiness.confirmed_at));
}

function assertFreezeReady(readiness: ExamReadiness) {
  if (!readiness.ready || readiness.checks.some(check => !check.passed) || readiness.scoring_preview?.some(item => item.blocking_reason) || hasReadinessConfirmation(readiness)) {
    throw new Error("准备状态已变化，请重新检查后再确认");
  }
}

type ExamStudentScopeProps = Readonly<{ examId: string; canManage: boolean; onExamChanged?: () => void }>;

const noScopeClasses: SchoolClass[] = [];
const noScopeGrades: Grade[] = [];

function examStudentScopeOptions(examId: string, authorization: string) {
  return queryOptions({
    queryKey: ["exam-student-scope", authorization, examId] as const,
    queryFn: async ({ signal }) => {
      const [examResponse, classResponse, gradeResponse] = await Promise.all([
        getExam(examId, signal), listClasses(undefined, signal), listGrades(undefined, signal)
      ]);
      const exam = examResponse.exam;
      if (exam.id !== examId) throw new Error("返回的学生范围与当前考试不一致，请重新读取。");
      return {
        exam,
        classes: classResponse.classes.filter(item => item.school_id === exam.school_id),
        grades: gradeResponse.grades.filter(item => item.school_id === exam.school_id)
      };
    },
    retry: false,
    staleTime: 0,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
}

export function ExamStudentScopePage(props: ExamStudentScopeProps) {
  const { user } = useAuth();
  const authorization = sessionAuthorizationKey(user);
  // 新考试或授权切换后，旧草稿及已离开页面的命令不能继续更新当前界面。
  return <ExamStudentScopeEditor key={JSON.stringify([authorization, props.examId, props.canManage])} {...props} authorization={authorization} />;
}

function ExamStudentScopeEditor({ examId, canManage, onExamChanged, authorization }: ExamStudentScopeProps & { authorization: string }) {
  const { message } = App.useApp();
  const client = useQueryClient();
  const options = examStudentScopeOptions(examId, authorization);
  const scope = useQuery(options);
  const { exam, classes = noScopeClasses, grades = noScopeGrades } = scope.data ?? {};
  const [draft, setDraft] = useState<{ revision: number; classIds: string[] }>();
  const selected = (draft?.revision === exam?.revision ? draft?.classIds : undefined) ?? exam?.class_ids ?? [];
  const active = useRef(false);
  // 保存范围和同步名单互斥，避免同一时间写入旧范围或在按钮重绘前重复提交。
  const writing = useRef(false);
  useLayoutEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);
  const gradeById = useMemo(() => new Map(grades.map((item) => [item.id, item])), [grades]);
  const cohortGroups = useMemo(() => gradeCohortGroups(grades), [grades]);
  const changed = exam ? [...selected].sort((left, right) => left.localeCompare(right)).join(",") !== [...exam.class_ids].sort((left, right) => left.localeCompare(right)).join(",") : false;
  // 准备确认后名册已经冻结；后续阶段从考试列表查看准备配置时，班级选择保持只读。
  const canEditScope = canManage && !scope.isError && !scope.isFetching && Boolean(exam && ["draft", "configured"].includes(exam.status));
  const latestWriteState = useRef({ canEditScope, revision: exam?.revision });
  // 写请求在事件后执行，只能使用已提交到页面的权限和修订号。
  useLayoutEffect(() => {
    latestWriteState.current = { canEditScope, revision: exam?.revision };
  }, [canEditScope, exam?.revision]);
  function requireCurrentWrite(revision: number) {
    if (!active.current || !latestWriteState.current.canEditScope
      || latestWriteState.current.revision !== revision) {
      throw new Error("学生范围或当前权限已变化，请重新读取后重试。");
    }
  }
  const onWriteError = (error: unknown) => { if (active.current) message.error(formatError(error)); };
  const finishWrite = () => { writing.current = false; };
  const save = useMutation({
    mutationFn: (input: { classIds: string[]; revision: number }) => {
      requireCurrentWrite(input.revision);
      return updateExam(examId, { class_ids: input.classIds, expected_revision: input.revision });
    },
    // 断网时沿用立即失败的语义，切走页面后不能由重连自动续写旧范围。
    networkMode: "always",
    retry: false,
    onSuccess: async ({ exam: saved }) => {
      if (!active.current) return;
      if (saved.id !== examId) throw new Error("保存回执与当前考试不一致，请重新读取。");
      const wasFetching = client.isFetching({ queryKey: options.queryKey, exact: true }) > 0;
      // 丢弃读取中的旧结果；已完成的新版或授权失败仍优先于保存回执。
      await client.cancelQueries({ queryKey: options.queryKey, exact: true });
      if (!active.current) return;
      const scopeAvailable = client.getQueryState(options.queryKey)?.status === "success";
      if (scopeAvailable) {
        client.setQueryData(options.queryKey, current => current && current.exam.revision <= saved.revision ? { ...current, exam: saved } : current);
        message.success("学生范围已保存；开考准备需要重新确认。");
      }
      setDraft(undefined);
      onExamChanged?.();
      if (wasFetching) await client.invalidateQueries({ queryKey: options.queryKey, exact: true });
    },
    onError: onWriteError,
    onSettled: finishWrite
  });
  const sync = useMutation({
    mutationFn: (revision: number) => {
      requireCurrentWrite(revision);
      return refreshExamCandidates(examId);
    },
    networkMode: "always",
    retry: false,
    onSuccess: ({ candidate_refresh: result }) => {
      if (!active.current) return;
      const changes = [result.added_count ? `新增 ${result.added_count} 人` : "", result.removed_count ? `移除 ${result.removed_count} 人` : ""].filter(Boolean).join("，");
      message.success(changes ? `学生名单已同步：${changes}，当前 ${result.after_count} 人` : `学生名单已是最新，共 ${result.after_count} 人`);
    },
    onError: onWriteError,
    onSettled: finishWrite
  });
  const busy = save.isPending || sync.isPending;
  function selectClasses(groupIds: string[], values: string[]) {
    if (!exam || !canEditScope || writing.current) return;
    setDraft(previous => ({
      revision: exam.revision,
      classIds: mergeClassSelection(previous?.revision === exam.revision ? previous.classIds : exam.class_ids, groupIds, values)
    }));
  }
  function startSave() {
    if (!exam || !active.current || !canEditScope || !changed || !selected.length || writing.current) return;
    writing.current = true;
    save.mutate({ classIds: selected, revision: exam.revision });
  }
  function startSync() {
    if (!exam || !active.current || !canEditScope || changed || writing.current) return;
    writing.current = true;
    sync.mutate(exam.revision);
  }

  if (scope.isPending) return <LoadingState label="正在加载学生范围" />;
  if (scope.isError) return <ErrorState message={formatError(scope.error)} onRetry={() => void scope.refetch()} />;
  return (
    <div className="preparation-page">
      <section className="preparation-heading"><div><h2>学生范围</h2><p>{exam && !["draft", "configured"].includes(exam.status) ? "名单已冻结，不能再改范围或同步。名单有误请联系考试负责人；修改学籍不会改变本场名单。" : "选择参考班级；确认准备时，按当前在读学籍冻结本场名单。"}</p></div><Space><Button icon={<RefreshCw size={16} />} disabled={!canEditScope || changed || busy} loading={sync.isPending} onClick={startSync}>同步学生名单</Button><Button type="primary" icon={<Save size={16} />} disabled={!canEditScope || !changed || !selected.length || busy} loading={save.isPending} onClick={startSave}>保存范围</Button></Space></section>
      {!classes.length ? <Alert type="warning" showIcon message="当前学校还没有班级" description="请先在组织与用户中创建年级、班级并导入学生。" /> : (
        <div className="class-scope-list">
          {cohortGroups.map((group) => {
            // 仅合并展示；同届旧年度班级仍用原ID勾选，不能因显示当前年级就迁移或重写考试范围。
            const gradeClasses = classes.filter((item) => group.gradeIds.includes(item.grade_id));
            if (!gradeClasses.length) return null;
            return <section key={group.key}><div><strong>{gradeCohortLabel(group.grade)}</strong></div><Checkbox.Group value={selected} onChange={(values) => selectClasses(gradeClasses.map((item) => item.id), values)} disabled={!canEditScope || busy}>{gradeClasses.map((item) => <Checkbox key={item.id} value={item.id}><span>{classCohortLabel(item, group.grade)}</span><small>{item.code}</small></Checkbox>)}</Checkbox.Group></section>;
          })}
          {classes.filter((item) => !gradeById.has(item.grade_id)).length ? <section><div><strong>未分组班级</strong></div><Checkbox.Group value={selected} onChange={(values) => selectClasses(classes.filter((item) => !gradeById.has(item.grade_id)).map((item) => item.id), values)} disabled={!canEditScope || busy}>{classes.filter((item) => !gradeById.has(item.grade_id)).map((item) => <Checkbox key={item.id} value={item.id}>{item.name}</Checkbox>)}</Checkbox.Group></section> : null}
        </div>
      )}
    </div>
  );
}

function readinessStatusDisplay(confirmed: boolean, editable: boolean, failedCount: number, ready: boolean) {
  if (confirmed) return { label: "考试准备已完成", className: "is-complete" };
  const className = failedCount > 0 ? "is-pending" : "is-neutral";
  if (!editable) return { label: "准备配置只读", className };
  if (failedCount > 0) return { label: `待处理 ${failedCount} 项`, className };
  return { label: ready ? "待确认冻结" : "待重新检查", className };
}

function readinessActionHint(canManage: boolean, editable: boolean, loading: boolean, failedCount: number, ready: boolean) {
  if (!canManage) return "当前账号没有准备确认权限，请联系考试负责人。";
  if (!editable) return "本场已进入后续考试阶段，不能重新冻结考试准备。";
  if (loading) return "正在读取准备状态，请等待检查完成。";
  if (failedCount > 0) return "请先完成待处理项目，再重新检查。";
  if (!ready) return "准备检查尚未通过，请重新检查。";
  return "评分方案已匹配，可以确认准备完成。";
}

function buildReadinessDisplay({ readiness, exam, examId, canManage, loading, working, reviewLoading, freezeError, freezeReview, reviewBeforeFreeze, onNavigate }: {
  readiness: ExamReadiness;
  exam: Exam;
  examId: string;
  canManage: boolean;
  loading: boolean;
  working: boolean;
  reviewLoading: boolean;
  freezeError: string;
  freezeReview: PreparationFreezeReview | null;
  reviewBeforeFreeze: () => Promise<void>;
  onNavigate: (path: string) => void;
}) {
  const confirmed = hasReadinessConfirmation(readiness);
  // 这里统计准备检查项目；评分区另按题目统计，二者不能相加作为待处理数量。
  const failedCount = readiness.checks.filter((check) => !check.passed).length;
  const scoringBlocked = readiness.scoring_preview?.some(item => item.blocking_reason);
  const editable = ["draft", "configured"].includes(exam.status);
  const status = readinessStatusDisplay(confirmed, editable, failedCount, readiness.ready);
  const actionHint = readinessActionHint(canManage, editable, loading, failedCount, readiness.ready);
  // 只读与导入阶段按匹配的确认记录说明当前事实，不能用历史成功提示盖过记录不匹配。
  const stateNotice = confirmed
    ? exam.status === "collecting" ? "正在导入答卷；准备配置已冻结。" : "准备已确认，名单与配置已冻结。"
    : editable ? "确认后将冻结学生名单、题目、答案、评分配置和答题区域，不能直接修改。"
      : "当前阶段只读，准备确认记录与当前配置不匹配；请联系考试负责人核对。";
  return {
    status: <span className={`readiness-status ${status.className}`} role="status">{status.label}</span>,
    actionHint: !confirmed ? actionHint : "",
    freezeAction: !confirmed ? <Button type="primary" icon={<ClipboardCheck size={16} />} disabled={!canManage || loading || working || !readiness.ready || failedCount > 0 || scoringBlocked || !editable} loading={reviewLoading} onClick={() => void reviewBeforeFreeze()}>确认准备完成</Button> : null,
    reviewFailure: freezeError && !freezeReview ? <Alert type="error" showIcon message={confirmed ? "准备已确认，状态刷新未完成" : "暂时无法完成冻结核对"} description={freezeError} /> : null,
    captureAction: confirmed && ["ready", "collecting"].includes(exam.status) ? <div className="exam-setup-actions"><Button type="primary" icon={<ArrowRight size={16} />} onClick={() => onNavigate(`/exams/${encodeURIComponent(examId)}/capture`)}>前往答卷导入</Button></div> : null,
    stateNotice
  };
}

export function ExamReadinessPage({ examId, canManage, canManageAssessment = false, onNavigate, onExamChanged }: Readonly<{ examId: string; canManage: boolean; canManageAssessment?: boolean; onNavigate: (path: string) => void; onExamChanged?: () => void }>) {
  const { message } = App.useApp();
  const [exam, setExam] = useState<Exam>();
  const [readiness, setReadiness] = useState<ExamReadiness>();
  const [loading, setLoading] = useState(true);
  const [working, setWorking] = useState(false);
  const [reviewLoading, setReviewLoading] = useState(false);
  const [freezeReview, setFreezeReview] = useState<PreparationFreezeReview | null>(null);
  const [freezeError, setFreezeError] = useState("");
  const [error, setError] = useState<string>();
  const currentExamId = useRef(examId);
  currentExamId.current = examId;
  const latestFreezeAccess = useRef({ examId, canManage, exam, readiness });
  latestFreezeAccess.current = { examId, canManage, exam, readiness };
  const loadVersion = useRef(0);
  // 关闭窗口、重新核对或切换考试后，旧读取及旧窗口回调不能恢复已经丢弃的核对内容。
  const freezeVersion = useRef(0);
  // state 控制忙碌展示；ref 在同一事件内拦截重复调用及确认开始后尚未重绘的关闭回调。
  const freezeWorking = useRef(false);
  const freezeReviewLoading = useRef(false);

  const load = useCallback(async () => {
    const version = ++loadVersion.current;
    setLoading(true);
    setError(undefined);
    try {
      const [examResponse, readinessResponse] = await Promise.all([getExam(examId), getExamReadiness(examId)]);
      if (version !== loadVersion.current || currentExamId.current !== examId) return false;
      setExam(examResponse.exam);
      setReadiness(readinessResponse.readiness);
      setFreezeError("");
      return true;
    } catch (loadError) {
      if (version === loadVersion.current && currentExamId.current === examId) {
        setError(formatError(loadError));
      }
      return false;
    }
    finally { if (version === loadVersion.current && currentExamId.current === examId) setLoading(false); }
  }, [examId]);

  useEffect(() => {
    freezeWorking.current = false; freezeReviewLoading.current = false;
    setExam(undefined); setReadiness(undefined); setLoading(true); setWorking(false); setFreezeReview(null); setFreezeError(""); setReviewLoading(false);
    void load();
    return () => { loadVersion.current++; freezeVersion.current++; };
  }, [load]);

  const failedChecks = readiness?.checks.filter((check) => !check.passed) ?? [];

  function canFreezeCurrent() {
    const current = latestFreezeAccess.current;
    return current.examId === examId && current.canManage && current.exam?.id === examId
      && ["draft", "configured"].includes(current.exam.status) && Boolean(current.readiness?.ready)
      && !current.readiness?.checks.some((check) => !check.passed) && !current.readiness?.scoring_preview?.some(item => item.blocking_reason)
      && !hasReadinessConfirmation(current.readiness);
  }

  function closeFreezeReview() {
    if (freezeWorking.current) return;
    freezeVersion.current++;
    freezeReviewLoading.current = false;
    setReviewLoading(false);
    setFreezeReview(null);
    setFreezeError("");
  }

  async function reviewBeforeFreeze() {
    // 冻结后名单同步已关闭；后续阶段即使准备记录缺失，也不能再次发起这套准备复核。
    if (!canFreezeCurrent() || freezeWorking.current || freezeReviewLoading.current) return;
    const requestExamId = examId;
    const version = ++freezeVersion.current;
    const isCurrentReview = () => currentExamId.current === requestExamId && version === freezeVersion.current;
    freezeReviewLoading.current = true;
    setReviewLoading(true); setFreezeError("");
    try {
      // 有效评分方案和版本由同次准备检查给出；最终名单在服务端确认事务中生成，不在打开窗口时另做同步。
      const response = await getExamReadiness(requestExamId);
      if (!isCurrentReview() || !canFreezeCurrent()) return;
      setReadiness(response.readiness);
      assertFreezeReady(response.readiness);
      setFreezeReview({ examId: requestExamId, version, configurationHash: response.readiness.configuration_hash });
    } catch (reviewError) {
      if (isCurrentReview()) setFreezeError(formatError(reviewError));
    } finally { if (isCurrentReview()) { freezeReviewLoading.current = false; setReviewLoading(false); } }
  }

  async function confirm() {
    if (!canFreezeCurrent() || freezeWorking.current || exam?.id !== currentExamId.current || freezeReview?.examId !== examId || freezeReview.version !== freezeVersion.current) return;
    const requestExamId = examId;
    const version = freezeReview.version;
    const isCurrentReview = () => currentExamId.current === requestExamId && version === freezeVersion.current;
    freezeWorking.current = true;
    let completed = false;
    setWorking(true);
    setFreezeError("");
    try {
      const latest = await getExamReadiness(examId);
      // 权限或状态可能在预读期间改变；旧窗口的 canManage 闭包不能继续发出冻结写请求。
      if (!isCurrentReview() || !canFreezeCurrent()) return;
      if (!latest.readiness.ready || latest.readiness.checks.some((check) => !check.passed) || latest.readiness.scoring_preview?.some(item => item.blocking_reason) || hasReadinessConfirmation(latest.readiness) || latest.readiness.configuration_hash !== freezeReview.configurationHash) {
        setReadiness(latest.readiness);
        throw new Error("考试准备内容已变化，请关闭确认窗口并重新检查");
      }
      // 服务端在考试锁内比较这个复核版本，覆盖本次预读结束到 POST 到达之间的变化。
      const response = await confirmExamReadiness(examId, freezeReview.configurationHash);
      if (!isCurrentReview()) return;
      setReadiness(response.readiness);
      setFreezeReview(null);
      const refreshed = await load();
      if (!isCurrentReview()) return;
      completed = true;
      onExamChanged?.();
      if (refreshed) message.success("考试准备已确认完成");
      else {
        setFreezeError("考试准备已确认，但页面状态暂未重新读取。请点击“重新检查”读取结果，无需再次确认。");
        message.error("考试准备已确认，状态刷新未完成；请重新检查，无需再次确认。");
      }
    } catch (confirmError) { if (isCurrentReview()) { setFreezeError(formatError(confirmError)); message.error(formatError(confirmError)); } }
    finally { if (isCurrentReview()) { freezeWorking.current = false; setWorking(false); if (completed) freezeVersion.current++; } }
  }

  if ((loading && !readiness) || (exam && exam.id !== examId)) return <LoadingState label="正在执行开考准备检查" />;
  if (error && !readiness) return <ErrorState message={error} onRetry={() => void load()} />;
  if (!readiness || !exam) return null;

  const display = buildReadinessDisplay({ readiness, exam, examId, canManage, loading, working, reviewLoading, freezeError, freezeReview, reviewBeforeFreeze, onNavigate });

  return (
    <div className="preparation-page readiness-page exam-setup-form-page">
      <section className="preparation-heading readiness-heading">
        <div><div className="readiness-heading-title"><h2>确认准备完成</h2>{display.status}</div><p className="readiness-state-note">{display.stateNotice}</p></div>
        <div className="readiness-heading-actions"><Space wrap>{display.freezeAction}<Button icon={<RefreshCw size={16} />} disabled={working || reviewLoading} loading={loading} onClick={() => void load()}>重新检查</Button></Space>{display.actionHint ? <p className="readiness-action-hint">{display.actionHint}</p> : null}</div>
      </section>
      {error ? <Alert type="error" showIcon message="准备状态读取失败" description={error} /> : null}
      {display.reviewFailure}
      {failedChecks.length ? <ul className="exam-setup-inline-issues exam-readiness-issues" aria-label="待处理准备检查">{failedChecks.map((check) => <li key={check.code}>
        <div><strong>{getSafeUserText(check.label, "需要完善")}</strong><span>{getSafeUserText(check.message, "请完成相关设置")}</span></div>
        <Button type="link" onClick={() => onNavigate(readinessCheckRoute(examId, check.section))}>去处理 <ArrowRight size={15} /></Button>
      </li>)}</ul> : null}
      <ExamScoringPreparation key={exam.id} exam={exam} preview={readiness.scoring_preview} canManage={canManageAssessment} onNavigate={onNavigate} />
      {display.captureAction}

      {(readiness.advisories ?? []).map((advisory) => (
        <Alert
          key={advisory.code}
          className="readiness-advisory"
          type={advisory.severity === "warning" ? "warning" : "info"}
          showIcon
          message={<span>{advisory.label}<small>仅提醒，不影响准备确认</small></span>}
          description={
            <>
              <p>{advisory.message}</p>
              {advisory.questions.length ? (
                <ul>
                  {advisory.questions.map((question) => (
                    <li key={question.question_id}><strong>{question.question_no}</strong><span>{questionTypeLabels[question.question_type] ?? question.question_type}</span><span>{question.score.toFixed(2)} 分</span></li>
                  ))}
                </ul>
              ) : null}
            </>
          }
          action={<Button size="small" onClick={() => onNavigate(`/exams/${encodeURIComponent(examId)}/${advisory.section}`)}>查看题目</Button>}
        />
      ))}

      <PreparationFreezeModal freezeReview={freezeReview} working={working} disabled={!canFreezeCurrent() || loading}
        freezeError={freezeError} onCancel={closeFreezeReview} onConfirm={confirm} />
    </div>
  );
}

function PreparationFreezeModal({ freezeReview, working, disabled, freezeError, onCancel, onConfirm }: Readonly<{
  freezeReview: PreparationFreezeReview | null; working: boolean; disabled: boolean;
  freezeError: string; onCancel: () => void;
  onConfirm: () => Promise<void>;
}>) {
  return (
      <Modal title="确认准备完成" width={560} open={Boolean(freezeReview)} confirmLoading={working} okButtonProps={{ disabled: disabled }} maskClosable={!working} closable={!working} okText="确认冻结并完成准备" cancelText="返回修改" onCancel={onCancel} onOk={() => void onConfirm()}>
        {freezeReview ? <>
          <Alert type="warning" showIcon message="确认后将冻结本场准备" description="按当前在读学籍生成最终学生名单，并冻结题目、答案、评分方案、评分细则和答题区域；之后不能直接修改。" />
          {freezeError ? <Alert type="error" showIcon message="冻结未完成，可重新检查或重试" description={freezeError} /> : null}
        </> : null}
      </Modal>
  );
}
