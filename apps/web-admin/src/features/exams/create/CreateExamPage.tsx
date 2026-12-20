import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Alert, App, Button } from "antd";
import { ApiClientError, getUserErrorMessage } from "../../../api/client";
import { createExamSession, recoverExamSessionCommand, type ExamSessionPayload } from "../../../api/exams";
import { listExamTemplates, type ExamTemplate } from "../../../api/examTemplates";
import { listClasses, listGrades, listSchools, type Grade, type School, type SchoolClass } from "../../../api/org";
import type { SessionUser } from "../../../auth/session";
import { ErrorState, LoadingState } from "../../../components/common/PageState";
import { initialCreateExamDraft } from "./createExamDraft";
import { CreateExamComposer } from "./CreateExamComposer";
import { createExamFieldId, type CreateExamValidationIssue, validateCreateExam } from "./createExamValidation";
import type { CreateExamDraft, ExamCreationMode } from "./types";
import { beginExamCreateCommand, commandAfterFailure, commandRecoveryDelayMS, commandSnapshotKey, createExamCreateSubmissionGate, loadExamCreateCommand, nextCommandRecovery, persistExamCreateCommand, recordExamCreateSuccess, type ExamCreateCommandSnapshot } from "./examCreateCommand";

function draftStorageKey(tenant: string, userId: string) {
  return `exam-create-draft:v2:${tenant}:${userId}`;
}

function completionPath(mode: ExamCreationMode, examId?: string) {
  if (!examId) return "/exams";
  return mode === "materials" ? `/exams/${encodeURIComponent(examId)}/paper` : `/exams/${encodeURIComponent(examId)}/students`;
}

export function CreateExamPage({ user, onNavigate }: Readonly<{ user: SessionUser; onNavigate: (path: string) => void }>) {
  const { message } = App.useApp();
  const [draft, setDraft] = useState<CreateExamDraft>(() => initialCreateExamDraft());
  const [schools, setSchools] = useState<School[]>([]);
  const [grades, setGrades] = useState<Grade[]>([]);
  const [classes, setClasses] = useState<SchoolClass[]>([]);
  const [templates, setTemplates] = useState<ExamTemplate[]>([]);
  const [loading, setLoading] = useState(true);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const [issues, setIssues] = useState<CreateExamValidationIssue[]>([]);
  const draftKey = draftStorageKey(user.tenant, user.id);
  const commandStorageKey = commandSnapshotKey(user.tenant, user.id);
  const [command, setCommand] = useState<ExamCreateCommandSnapshot | null>(() => loadExamCreateCommand(localStorage, commandStorageKey));
  const submissionGate = useRef(createExamCreateSubmissionGate());

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const schoolResult = await listSchools();
      const activeSchools = schoolResult.schools.filter((school) => school.status === "active");
      if (!activeSchools.length) throw new Error("当前账号范围内没有可用学校，请先完成组织设置");
      const organizationScope = user.organizationScope;
      const scopedSchools = organizationScope.resolved && !organizationScope.tenantWide
        ? activeSchools.filter((item) => organizationScope.schoolIds.includes(item.id))
        : activeSchools;
      if (!scopedSchools.length) throw new Error("当前身份尚未分配可管理的学校，请联系学校管理员");
      const school = scopedSchools.find((item) => item.name === user.school) ?? (scopedSchools.length === 1 ? scopedSchools[0] : undefined);
      const [gradeResult, classResult, templateResult] = await Promise.all([listGrades(), listClasses(), listExamTemplates()]);
      const activeGrades = gradeResult.grades.filter((grade) => grade.status === "active" && scopedSchools.some((item) => item.id === grade.school_id));
      const scopedGrades = organizationScope.resolved && !organizationScope.tenantWide && organizationScope.gradeIds.length
        ? activeGrades.filter((grade) => organizationScope.gradeIds.includes(grade.id))
        : activeGrades;
      const defaultGrade = school ? scopedGrades.find((grade) => grade.school_id === school.id) : scopedGrades[0];
      const activeClasses = classResult.classes.filter((item) => scopedGrades.some((grade) => grade.id === item.grade_id));
      const scopedClasses = organizationScope.resolved && !organizationScope.tenantWide && !organizationScope.gradeIds.length && organizationScope.classIds.length
        ? activeClasses.filter((item) => organizationScope.classIds.includes(item.id))
        : activeClasses;
      setSchools(scopedSchools);
      setGrades(scopedGrades);
      setClasses(scopedClasses);
      setTemplates(templateResult.exam_templates);
      const fallback = initialCreateExamDraft(school?.id ?? "", defaultGrade);
      try {
        const stored = localStorage.getItem(draftKey);
        const restored = stored ? JSON.parse(stored) as CreateExamDraft & { examType?: unknown } : null;
        // 只移除旧编辑草稿的废弃字段；已提交命令仍保留原正文，用于查询和重试同一次创建。
        if (restored) delete restored.examType;
        setDraft(restored?.version === 2 && scopedSchools.some((item) => item.id === restored.schoolId) && scopedGrades.some((item) => item.id === restored.gradeId)
          ? { ...fallback, ...restored, templateId: restored.templateId ?? "" }
          : fallback);
      } catch {
        setDraft(fallback);
      }
    } catch (loadError) {
      setError(getUserErrorMessage(loadError, "考试创建信息加载失败"));
    } finally {
      setLoading(false);
    }
  }, [draftKey, user.organizationScope, user.school]);

  useEffect(() => { void load(); }, [load]);

  const visibleGrades = useMemo(() => grades.filter((grade) => grade.school_id === draft.schoolId), [draft.schoolId, grades]);
  const visibleClasses = useMemo(() => classes.filter((item) => item.school_id === draft.schoolId), [classes, draft.schoolId]);

  useEffect(() => {
    if (loading) return;
    const timer = window.setTimeout(() => {
      localStorage.setItem(draftKey, JSON.stringify(draft));
    }, 450);
    return () => window.clearTimeout(timer);
  }, [draft, draftKey, loading]);

  useEffect(() => {
    if (!command) return;
    try {
      persistExamCreateCommand(localStorage, commandStorageKey, command);
    } catch {
      // 提交路径仍是持久化边界；
      // 同步持久化失败时，拒绝发送请求。
    }
  }, [command, commandStorageKey]);

  useEffect(() => {
    if (loading || !command || !["submitting", "unknown"].includes(command.state)) return;
    let active = true;
    let timer: number | undefined;
    const recover = () => void recoverExamSessionCommand(command.commandId).then(({ command: recovered }) => {
      if (!active) return;
      if (recovered.status === "succeeded" && recovered.exam_session) {
        const completed = recordExamCreateSuccess(localStorage, commandStorageKey, draftKey, command, recovered.exam_session);
        setCommand(completed);
        const firstExam = recovered.exam_session.exams[0];
        message.success("已恢复之前提交的考试创建结果");
        onNavigate(completionPath(command.creationMode ?? draft.creationMode, firstExam?.id));
        return;
      }
      if (recovered.status === "rejected") {
        const next = commandAfterFailure(command, new ApiClientError(recovered.http_status ?? 400, recovered.error_code ?? "request_rejected", "创建命令已被明确拒绝"));
        setCommand(next);
        try {
          if (next) persistExamCreateCommand(localStorage, commandStorageKey, next);
          else localStorage.removeItem(commandStorageKey);
        } catch {
          // 本页面存续期间仍以内存中的结果为准。
        }
        return;
      }
      if (recovered.status === "processing" || recovered.status === "unknown") {
        const next = nextCommandRecovery(command);
        if (next) timer = window.setTimeout(() => active && setCommand(next), commandRecoveryDelayMS(next));
      }
    }).catch((recoveryError: unknown) => {
      if (!active) return;
      // GET 失败不能否定原始写入结果，但它仍可能要求
      // 延后所有后续恢复请求，包括显式重试。
      const delayed = recoveryError instanceof ApiClientError && recoveryError.retryAfterSeconds
        ? { ...command, retryNotBefore: new Date(Date.now() + recoveryError.retryAfterSeconds * 1000).toISOString() }
        : command;
      const next = nextCommandRecovery(delayed);
      if (next) setCommand(next);
    });
    timer = window.setTimeout(recover, commandRecoveryDelayMS(command));
    return () => { active = false; if (timer !== undefined) window.clearTimeout(timer); };
  }, [command, commandStorageKey, draft.creationMode, draftKey, loading, message, onNavigate]);

  const submit = async () => {
    if (!submissionGate.current.enter()) return;
    // 完成的命令只作为恢复回执保留。开始新的创建操作时，
    // 必须建立新的不可变命令快照。
    const persisted = loadExamCreateCommand(localStorage, commandStorageKey);
    const pending = persisted && persisted.state !== "succeeded" ? persisted : command;
    const activeCommand = pending?.state === "succeeded" ? null : pending;
    if (activeCommand?.retryNotBefore && Date.parse(activeCommand.retryNotBefore) > Date.now()) {
      submissionGate.current.leave();
      message.info("服务正在处理，请稍后继续确认原操作");
      return;
    }
    const nextIssues = activeCommand ? [] : validateCreateExam(draft);
    if (nextIssues.length) {
      setIssues(nextIssues);
      submissionGate.current.leave();
      window.setTimeout(() => {
        const target = document.getElementById(createExamFieldId(nextIssues[0].field));
        const container = target ?? document.querySelector<HTMLElement>(`[data-exam-field="${nextIssues[0].field}"]`);
        container?.scrollIntoView({ behavior: "smooth", block: "center" });
        (target ?? container?.querySelector<HTMLElement>("input, button, [tabindex]"))?.focus();
      }, 20);
      return;
    }
    setSubmitting(true);
    const payload: ExamSessionPayload = activeCommand?.payload ?? {
      creation_mode: draft.creationMode,
      school_id: draft.schoolId,
      grade_id: draft.gradeId,
      template_id: draft.creationMode!=="template" || draft.templateId === "custom" ? undefined : draft.templateId,
      name: draft.name.trim(),
      grading_mode: draft.gradingMode,
      appeal_enabled: draft.appealEnabled,
      publish_policy: draft.publishPolicy,
      class_ids: draft.classIds,
      subjects: draft.subjects.map((subject) => ({ subject: subject.subject, total_score: subject.totalScore, duration_minutes: subject.durationMinutes, candidate_rule: subject.candidateRule, class_ids: subject.candidateRule === "subject_selected_classes" ? subject.classIds : [], sections: draft.creationMode==="template"?subject.sections.map((section) => ({ title: section.title.trim(), question_type: section.questionType, question_count: section.questionCount, score_per_question: section.scorePerQuestion })):[] }))
    };
    const submitted = activeCommand ?? beginExamCreateCommand(payload, undefined, draft.creationMode);
    setCommand(submitted);
    try {
      // 发送任何网络数据前先同步持久化。React 状态
      // 更新后的 effect 有意不作为此命令的持久化边界。
      persistExamCreateCommand(localStorage, commandStorageKey, submitted);
      const result = await createExamSession(submitted.payload, submitted.commandId);
      const completed = recordExamCreateSuccess(localStorage, commandStorageKey, draftKey, submitted, result.exam_session);
      setCommand(completed);
      const firstExam = result.exam_session.exams[0];
      message.success("考试创建成功");
      onNavigate(completionPath(submitted.creationMode ?? draft.creationMode, firstExam?.id));
    } catch (submitError) {
      const next = commandAfterFailure(submitted, submitError);
      setCommand(next);
      try {
        if (next) persistExamCreateCommand(localStorage, commandStorageKey, next);
        else localStorage.removeItem(commandStorageKey);
      } catch {
        // 存储可能因隐私模式或配额不可用。首次写入成功前
        // 不会发送请求；本页面存续期间，内存回执仍能
        // 防止意外更换命令。
      }
      message.error(getUserErrorMessage(submitError, "考试创建失败"));
    } finally {
      setSubmitting(false);
      submissionGate.current.leave();
    }
  };

  if (loading) return <LoadingState label="正在准备考试创建流程" />;
  if (error) return <ErrorState message={error} onRetry={() => void load()} />;
  return (
    <div className="create-exam-page">
      {command && command.state !== "succeeded" ? <Alert type={command.state === "conflict" ? "error" : "info"} showIcon message="正在恢复上一次考试创建命令" description="为避免重复创建，本次确认会继续使用首次提交时保存的内容和操作编号。" action={<Button loading={submitting} onClick={() => void submit()}>继续确认原操作</Button>} /> : null}
      {!grades.length ? <Alert type="warning" showIcon message="当前学校还没有可用年级" description="请先到成员管理建立年级和班级。" /> : null}
      <CreateExamComposer draft={draft} schools={schools} grades={visibleGrades} classes={visibleClasses} templates={templates} submitting={submitting} issues={issues} onChange={(patch) => { setIssues([]); setDraft((current) => ({ ...current, ...patch })); }} onSubmit={() => void submit()} />
    </div>
  );
}
