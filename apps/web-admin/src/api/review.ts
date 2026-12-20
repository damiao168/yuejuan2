import { executeBusinessCommand } from "./businessCommand";
import { EduGradeApi } from "@edugrade/sdk";
import type {
  ObjectiveGradeEvidence,
  ObjectiveGradePoint,
  RecordSegmentAnswerInput,
  ReviewCommandFinalGrade,
  ReviewCommandRubricSelection,
  ReviewCommandSubmitGradeInput,
  ReviewCommandSubmitResult,
  ReviewTask,
  SaveReviewDraftRequest,
  ScoringRunItem as GeneratedScoringRunItem,
  SubjectiveAIGrade,
  operations
} from "@edugrade/sdk";
import { apiClient } from "./client";

export type {
  EvidenceIssue,
  EvidenceJob,
  EvidenceResult,
  ReviewAutomationResult as AutomationResult,
  ReviewDraft,
  ReviewTask,
  ReviewTaskContext,
  ReviewWorkspace,
  SegmentAnswer
} from "@edugrade/sdk";

const generatedApi = new EduGradeApi(apiClient);

export type RubricSelection = ReviewCommandRubricSelection;

// 工作台始终显式发送采分点列表，空列表也要保留。
export type SubmitHumanGradePayload = ReviewCommandSubmitGradeInput & { rubric_selections: RubricSelection[] };
export type { ReviewCommandHumanGrade as HumanGrade } from "@edugrade/sdk";

// 工作台按完整快照保存，避免遗漏字段清空旧内容。尚未评分的草稿保留 null，不能转成零分。
export type SaveReviewDraftPayload = {
  [Field in keyof SaveReviewDraftRequest]-?: Field extends "score"
    ? Required<SaveReviewDraftRequest>[Field]
    : NonNullable<SaveReviewDraftRequest[Field]>;
};

export type FinalGrade = Pick<ReviewCommandFinalGrade, "id" | "score" | "max_score" | "source" | "locked">
  & Partial<ReviewCommandFinalGrade>;
export type SubmitHumanGradeResult = ReviewCommandSubmitResult;

export type SegmentAnswerPayload = RecordSegmentAnswerInput
  & Required<Pick<RecordSegmentAnswerInput, "answer_text" | "answer_payload" | "source">>;
export type PointResult = Pick<ObjectiveGradePoint, "code" | "label" | "score">;
export type GradeEvidence = Pick<ObjectiveGradeEvidence, "type" | "answer_segment_id" | "answer_text" | "standard_answer" | "rule" | "bbox">;

export interface AiGrade extends Pick<SubjectiveAIGrade, "math_artifact_id" | "math_artifact_version" | "math_correction_revision" | "math_scoring_version"> {
  id: string;
  tenant_id: string;
  answer_segment_id: string;
  question_id: string;
  question_no: string;
  question_type: string;
  answer_version?: string;
  grader_type: string;
  rule_version?: string;
  model_version?: string;
  prompt_version?: string;
  rubric_version?: string;
  delivery_mode?: "teacher_review" | "teacher_suggestion" | "shadow_only";
  suggested_score: number;
  max_score: number;
  confidence: number;
  matched_points: PointResult[];
  missing_points: PointResult[];
  evidence: GradeEvidence[];
  risk_flags: string[];
  needs_human_review: boolean;
  auto_pass?: boolean;
  mock: boolean;
  status?: string;
  failure_reason?: string;
  student_feedback?: string;
  teacher_note?: string;
  raw_output?: Record<string, unknown>;
  created_by: string;
  created_at: string;
}

export type ReviewTaskFilter = Omit<NonNullable<operations["listReviewTasks"]["args"]["query"]>, "statistics">;

export type ScoringRun = import("@edugrade/sdk").ScoringRun;

export type ScoringQuestionSummary = import("@edugrade/sdk").ScoringQuestionSummary;
export type ScoringSummary = import("@edugrade/sdk").ScoringSummary;
export type ScoringReadinessCheck = import("@edugrade/sdk").ScoringReadinessCheck;
export type ScoringReadiness = import("@edugrade/sdk").ScoringReadiness;

// 历史条目可能没有题目快照标识，试改仍须绑定评分运行返回的冻结快照。
export type ScoringRunItem = Omit<GeneratedScoringRunItem, "assessment_snapshot_id">
  & Partial<Pick<GeneratedScoringRunItem, "assessment_snapshot_id">>;

export type ExamAutomationResults = { items: ScoringRunItem[] };
export type ScoringRunDetail = ExamAutomationResults & Pick<import("@edugrade/sdk").ScoringRunDetailResponse, "scoring_run">;

export type ArbitrationContext = import("@edugrade/sdk").ReviewCommandReviewContext;
export type ArbitrationTask = import("@edugrade/sdk").ReviewCommandArbitrationTask;
export type CreateArbitrationTaskPayload = import("@edugrade/sdk").ReviewCommandCreateArbitrationTaskInput;

export type ArbitrationTaskFilter = NonNullable<operations["listArbitrationTasks"]["args"]["query"]>;

export type AssignArbitrationPayload = import("@edugrade/sdk").ReviewCommandAssignArbitrationInput;

export type SubmitArbitrationPayload = import("@edugrade/sdk").ReviewCommandSubmitArbitrationInput;
export type SubmitArbitrationResult = import("@edugrade/sdk").ReviewCommandArbitrationSubmitResult;

export async function listReviewTasks(filter: ReviewTaskFilter = {}) {
  return generatedApi.listReviewTasks({ query: filter });
}

export async function getReviewTask(id: string) {
  return generatedApi.getReviewTask({ path: { id } });
}

export async function getReviewTaskContext(id: string, signal?: AbortSignal) {
  const result = await generatedApi.getReviewTaskContext({ path: { taskId: id }, signal });
  return { context: result.context };
}

export async function getReviewWorkspace(id: string) {
  return generatedApi.getReviewWorkspace({ path: { id } });
}

export async function assignReviewTask(id: string, assignedTo: string, expectedRevision: number) {
  return generatedApi.assignReviewTask({ path: { id }, body: { assigned_to: assignedTo, expected_revision: expectedRevision } });
}

export async function batchAssignReviewTasks(tasks: Array<Pick<ReviewTask, "id" | "revision">>, assignedTo: string) {
  // 保留选择顺序和逐条修订，服务端以同一事务核对整批分派。
  return generatedApi.batchAssignReviewTasks({
    body: {
      task_ids: tasks.map((task) => task.id),
      assigned_to: assignedTo,
      expected_revisions: Object.fromEntries(tasks.map((task) => [task.id, task.revision]))
    }
  });
}

export async function downloadReviewWorkspaceImage(path: string) {
  return apiClient.requestBlob(path);
}

export async function claimNextReviewTask(examId = "", questionId = "") {
  // 网关在生产环境要求领取命令键，继续为每次显式领取生成一个键。
  return generatedApi.claimNextReviewTask({
    headers: { "Idempotency-Key": crypto.randomUUID() },
    body: { exam_id: examId, question_id: questionId }
  });
}

export async function renewReviewTask(taskId: string) {
  return generatedApi.renewReviewTask({ path: { id: taskId } });
}

export async function releaseReviewTask(taskId: string) {
  return generatedApi.releaseReviewTask({ path: { id: taskId } });
}

export async function submitHumanGrade(taskId: string, payload: SubmitHumanGradePayload, expectedTenantId: string) {
  // 首次提交和断线恢复都要核对任务。结果不匹配时保留原命令，防止下一次点击生成新的交分命令。
  function readReceipt(value: unknown): SubmitHumanGradeResult {
    const receipt = value as SubmitHumanGradeResult | undefined;
    const task = receipt?.task;
    if (!receipt || task?.id !== taskId || typeof task.status !== "string" || !task.status || !Number.isSafeInteger(task.revision)
      || ("tenant_id" in task && task.tenant_id !== expectedTenantId)
      || (receipt.human_grade && (receipt.human_grade.review_task_id !== taskId || receipt.human_grade.tenant_id !== expectedTenantId))) {
      throw new Error("交分回执与当前任务不匹配，请刷新后核对。");
    }
    return receipt;
  }
  return executeBusinessCommand<SubmitHumanGradeResult>("review.submit", taskId, payload, async (commandId, original) =>
    readReceipt(await generatedApi.submitHumanGrade({
      path: { id: taskId }, headers: { "Idempotency-Key": commandId }, body: original as ReviewCommandSubmitGradeInput
    })), readReceipt);
}

export async function returnReviewTask(taskId: string, reason: string, expectedRevision: number) {
  return generatedApi.returnReviewTask({ path: { id: taskId }, body: { reason, expected_revision: expectedRevision } });
}

export async function getReviewDraft(taskId: string) {
  return generatedApi.getReviewDraft({ path: { id: taskId } });
}

export async function saveReviewDraft(taskId: string, payload: SaveReviewDraftPayload) {
  // expected_revision 属于当前阅卷人的草稿，与任务修订号、客户端编辑时间相互独立。
  return generatedApi.saveReviewDraft({ path: { id: taskId }, body: payload });
}

export async function listArbitrationTasks(filter: ArbitrationTaskFilter = {}, signal?: AbortSignal) {
  // 沿用旧查询的字段顺序和默认分页。显式传 0 会被网关拒绝。
  const { status, assigned_to, exam_id, limit, cursor } = filter;
  return generatedApi.listArbitrationTasks({ query: { status, assigned_to, exam_id, limit: limit || undefined, cursor }, signal });
}

export async function createArbitrationTask(payload: CreateArbitrationTaskPayload) {
  return generatedApi.createArbitrationTask({ body: payload });
}

export async function getArbitrationTask(id: string, signal?: AbortSignal) {
  return generatedApi.getArbitrationTask({ path: { id }, ...(signal ? { signal } : {}) });
}

export async function assignArbitrationTask(id: string, payload: AssignArbitrationPayload) {
  return generatedApi.assignArbitrationTask({ path: { id }, body: payload });
}

export async function submitArbitration(id: string, payload: SubmitArbitrationPayload) {
  if (!id) throw new Error("仲裁任务 ID 不能为空");
  return executeBusinessCommand("review.arbitrate", id, payload, (commandId, original) => generatedApi.submitArbitration({
    path: { id },
    headers: { "Idempotency-Key": commandId },
    body: original as SubmitArbitrationPayload
  }), result => result as SubmitArbitrationResult);
}

export async function recordSegmentAnswer(segmentId: string, payload: SegmentAnswerPayload) {
  return generatedApi.recordSegmentAnswer({ path: { id: segmentId }, body: payload });
}

export async function createRuleGrade(segmentId: string) {
  return generatedApi.createRuleGrade({ path: { id: segmentId } });
}

export async function createSubjectiveAiGrade(segmentId: string): Promise<{ grade: AiGrade }> {
  // 模型治理和生产默认值由网关负责；
  // 工作台不能选择模拟部署或覆盖成绩的权威来源。
  const result = await generatedApi.createSubjectiveAIGrade({ path: { id: segmentId }, body: {} });
  const mode = result.grade.delivery_mode;
  if (mode !== "teacher_suggestion" && mode !== "teacher_review" && mode !== "shadow_only") throw new Error("Unexpected AI delivery mode");
  return { grade: { ...result.grade, delivery_mode: mode } };
}

export async function listAiGrades(segmentId: string, query?: { limit?: number; cursor?: string; scoring_run_item_id?: string }, signal?: AbortSignal) {
  return generatedApi.listSegmentAIGrades({ path: { id: segmentId }, query, signal });
}

export async function verifyEvidence(gradeId: string) {
  return generatedApi.verifyEvidence({ path: { id: gradeId }, body: {} });
}

export async function recoverScoringCommand(examId: string, commandId: string) {
  return generatedApi.recoverScoringCommand({ path: { examId, commandId } });
}

export async function startScoringRun(examId: string, idempotencyKey: string) {
  return generatedApi.startScoringRun({
    path: { examId },
    headers: { "Idempotency-Key": idempotencyKey },
    body: { idempotency_key: idempotencyKey }
  });
}

export async function getScoringReadiness(examId: string) {
  return generatedApi.getExamScoringReadiness({ path: { examId } });
}

export async function getScoringSummary(examId: string) {
  return generatedApi.getExamScoringSummary({ path: { examId } });
}

export async function getExamAutomationResults(examId: string) {
  return generatedApi.getExamAutomationResults({ path: { examId } });
}

export async function getScoringRun(runId: string) {
  return generatedApi.getScoringRun({ path: { runId } });
}

export async function downloadScoringResultImage(segmentId: string) {
  return apiClient.requestBlob(`/api/v1/answer-segments/${encodeURIComponent(segmentId)}/image`);
}

export async function cancelScoringRun(runId: string) {
  return generatedApi.cancelScoringRun({ path: { runId } });
}

export async function retryFailedScoringRun(runId: string) {
  return generatedApi.retryFailedScoringRun({ path: { runId } });
}

export async function resumeScoringRun(runId: string) {
  return generatedApi.resumeScoringRun({ path: { runId } });
}

export async function reprocessSegmentScore(segmentId: string, idempotencyKey: string) {
  // 重评按答题段和正文业务键恢复。共享传输层仍单独为每次请求生成 HTTP 幂等键。
  return generatedApi.reprocessSegmentScore({ path: { id: segmentId }, body: { idempotency_key: idempotencyKey } });
}
