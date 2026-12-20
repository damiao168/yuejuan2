import {
  EduGradeApi,
  type AdoptPaperStructureRequest,
  type CreateExamQuestionRequest,
  type CreateExamQuestionRubricRequest,
  type CreatePaperImportSource,
  type ExamPaperFileMetadata,
  type ExamPaperQuestion,
  type ExamPaperRecord,
  type MathRubricDraftSuggestion,
  type QuestionMathRubricDraftRubric,
  type ExamPaperValidationResponse,
  type MathRubricDraftPoint as SuggestedRubricPoint,
  type PaperImportAnswerCandidate as AnswerCandidate,
  type PaperImportAnswerKeyInput as AnswerKeyInput,
  type PaperImportDraftQuestion,
  type PaperImportIssue,
  type PaperImportJob as ApiPaperImportJob,
  type PaperImportRuntimeProgress,
  type PaperImportSource as ApiPaperImportSource,
  type PaperImportQuestionCandidate as QuestionCandidate,
  type PaperImportRole,
  type PaperImportRubricCandidate as RubricCandidate,
  type PaperImportRubricInput as RubricPayload,
  type PaperImportRubricPoint as RubricPoint,
  type PaperImportSolutionCandidate as SolutionCandidate,
  type PaperImportSolutionStep as SolutionStep,
  type PaperImportSourceRef,
  type QuestionRubricSolutionSegment as QuestionRubricSegment,
  type ReplacePaperImportSource,
  type UpdateExamQuestionRequest,
} from "@edugrade/sdk";
import { apiClient } from "./client";
export { uploadFile } from "./files";
export type { FileAsset } from "./files";
export type { QuestionRubricSegment };
export type {
  ExamPaperValidationIssue as ValidationIssue,
  PaperImportRubricCandidatePoint as RubricCandidatePoint,
  PaperImportRubricEvidenceRequirement as RubricEvidenceRequirement,
  PaperImportSolutionInput as SolutionInput,
  PaperStructureChange,
  PaperStructurePreview,
  QuestionRubricDraftJob as RubricDraftJob,
  QuestionRubricDraftJobStatus as RubricDraftJobStatus
} from "@edugrade/sdk";
export type {
  AnswerKeyInput,
  AnswerCandidate,
  PaperImportDraftQuestion,
  PaperImportIssue,
  PaperImportRole,
  PaperImportSourceRef,
  QuestionCandidate,
  RubricCandidate,
  RubricPayload,
  RubricPoint,
  SolutionCandidate,
  SolutionStep,
  SuggestedRubricPoint,
};

const generatedApi = new EduGradeApi(apiClient);

// 本地预览也使用这两个类型，旧来源可缺少用途与存储位置。
export type PaperFile = Omit<ExamPaperFileMetadata, "storage_bucket" | "storage_key"> &
  Partial<Pick<ExamPaperFileMetadata, "storage_bucket" | "storage_key">>;
export type PaperVersion = Omit<ExamPaperRecord, "purpose" | "file"> & {
  purpose?: ExamPaperRecord["purpose"];
  file: PaperFile;
};

export type PaperImportAssessmentArchetype = NonNullable<PaperImportDraftQuestion["assessment_archetype"]>;
// 导入页面只使用资料和检测结果，允许来源记录缺少 created_at。
export type PaperImportSource = Omit<ApiPaperImportSource, "created_at">;
export type SuggestedRubricCandidate = Omit<MathRubricDraftSuggestion, "question_no_normalized" | "provenance">
  & Partial<Pick<MathRubricDraftSuggestion, "question_no_normalized" | "provenance">>;

// Worker 的运行模式、计划来源和解析路径允许扩展，旧任务可能缺少更新时间。
type ImportProgress = Omit<PaperImportRuntimeProgress, "runtime_mode" | "runtime_plan_source" | "parse_route">
  & { runtime_mode?: string; runtime_plan_source?: string; parse_route?: string };
export type PaperImportJob = Omit<ApiPaperImportJob, "tenant_id" | "created_by" | "updated_at" | "sources" | "runtime_progress"> & {
  sources: PaperImportSource[];
  runtime_progress?: ImportProgress;
  updated_at?: string;
};

export interface AnswerKey extends AnswerKeyInput {
  id: string;
  question_id: string;
  answer_version: string;
  paper_import_id?: string;
  paper_import_candidate_id?: string;
  paper_import_source_refs?: PaperImportSourceRef[];
}

export type Rubric = Pick<QuestionMathRubricDraftRubric, "id" | "question_id" | "version" | "status" | "max_score" | "paper_import_id"> & {
  points: RubricPoint[];
  deductions: unknown[];
  examples: unknown[];
  paper_import_source_refs?: PaperImportSourceRef[];
};

// 编辑器只读取试卷题目字段，题库来源快照由独立的题库页面处理。
export type Question = Pick<ExamPaperQuestion,
  "id" | "tenant_id" | "exam_id" | "exam_paper_id" | "question_no" | "question_type" | "score" | "score_source" | "stem"
  | "parent_question_no" | "subquestion_no" | "answer_area" | "sort_order" | "status" | "assessment_archetype" | "paper_import_id"
  | "paper_import_candidate_id" | "paper_import_source_refs" | "reference_materials"
> & {
  options: string[];
  knowledge_points: string[];
  answer_key?: AnswerKey;
  solution?: { id: string; question_id: string; paper_import_id?: string; solution_version: string; raw_text: string; steps: SolutionStep[]; source_refs: PaperImportSourceRef[]; verification_status: "machine" | "human_confirmed" | "conflicted" };
  rubric?: Rubric;
};

// 新建表单总是提交完整的题干、知识点和答题区，旧题型字符串也可用于原题编辑。
export type QuestionPayload = Pick<Question, "exam_paper_id" | "question_no" | "question_type" | "score" | "parent_question_no" | "subquestion_no" | "knowledge_points" | "sort_order">
  & Required<Pick<Question, "stem" | "answer_area">>
  & { options?: string[]; answer_key: AnswerKeyInput };

export type ValidationResult = ExamPaperValidationResponse["result"];

export async function registerPaperFromFile(examId: string, fileAssetId: string, purpose: "question_paper" | "answer_sheet" = "question_paper") {
  return generatedApi.registerExamPaper({
    path: { examId },
    body: { file_asset_id: fileAssetId, ...(purpose === "answer_sheet" ? { purpose } : {}) }
  });
}

export async function listPapers(examId: string, purpose: "question_paper" | "answer_sheet" = "question_paper") {
  return generatedApi.listExamPapers({ path: { examId }, query: purpose === "answer_sheet" ? { purpose } : undefined });
}

export async function listPaperImports(examId: string) {
  return generatedApi.listPaperImports({ path: { examId } });
}

export async function getPaperImport(importId: string): Promise<{ import: PaperImportJob }> {
  return generatedApi.getPaperImport({ path: { id: importId } });
}

export async function createPaperImport(examId: string, payload: { exam_paper_id?: string; subject: string; sources: CreatePaperImportSource[]; paper_file_asset_id?: string; answer_file_asset_id?: string }, commandId: string): Promise<{ import: PaperImportJob }> {
  // 同一次导入命令重发时由调用方复用原键，网关据此识别重复创建。
  return generatedApi.createPaperImport({
    path: { examId },
    headers: { "Idempotency-Key": commandId },
    body: payload
  });
}

export async function addPaperImportSources(importId: string, expectedGeneration: number, sources: CreatePaperImportSource[], commandId: string): Promise<{ import: PaperImportJob }> {
  // 网关用命令键识别重发，并用代次校验新的资料变更是否基于当前任务。
  return generatedApi.addPaperImportSources({
    path: { id: importId },
    headers: { "Idempotency-Key": commandId },
    body: { sources, expected_generation: expectedGeneration }
  });
}

export async function replacePaperImportSources(importId: string, expectedGeneration: number, sources: ReplacePaperImportSource[], commandId: string): Promise<{ import: PaperImportJob }> {
  // 空数组表示删除当前代次的全部资料，必须照常发送。
  return generatedApi.replacePaperImportSources({
    path: { id: importId },
    headers: { "Idempotency-Key": commandId },
    body: { sources, expected_generation: expectedGeneration }
  });
}

export async function savePaperImportReview(importId: string, expectedGeneration: number, questions: PaperImportDraftQuestion[], expectedUpdatedAt: string) {
	return generatedApi.savePaperImportReview({ path: { id: importId }, body: { expected_generation: expectedGeneration, expected_updated_at: expectedUpdatedAt, questions } });
}

export async function generatePaperImportRubricDraft(importId: string, candidateId: string, expectedGeneration: number, expectedUpdatedAt: string): Promise<{ suggested_rubric_candidates: SuggestedRubricCandidate[] }> {
  // 保存复核不会推进代次，网关还要核对更新时间，避免基于旧的复核内容生成建议。
  return generatedApi.suggestPaperImportMathRubricDraft({
    path: { id: importId },
    body: { candidate_id: candidateId, expected_generation: expectedGeneration, expected_updated_at: expectedUpdatedAt }
  });
}

export async function applyPaperImport(importId: string) {
  return generatedApi.applyPaperImport({ path: { id: importId } });
}

export async function fillPaperImportContent(importId: string, expectedGeneration: number) {
  return generatedApi.fillPaperImportContent({ path: { id: importId }, body: { expected_generation: expectedGeneration } });
}

export function previewPaperStructure(importId: string, signal?: AbortSignal) { return generatedApi.previewPaperStructure({path:{id:importId},signal}); }
export function adoptPaperStructure(importId: string, payload: AdoptPaperStructureRequest) { return generatedApi.adoptPaperStructure({path:{id:importId},body:payload}); }

export async function cancelPaperImport(importId: string, expectedGeneration: number, commandId: string): Promise<{ import: PaperImportJob }> {
  // 网关校验代次，避免旧页面取消已经换过资料的识别任务。
  return generatedApi.cancelPaperImport({
    path: { id: importId },
    query: { expected_generation: expectedGeneration },
    headers: { "Idempotency-Key": commandId }
  });
}

export async function retryPaperImportParse(importId: string, expectedGeneration: number): Promise<{ import: PaperImportJob }> {
  // ApiClient 仍为本次请求补键；网关按任务代次定位已有解析任务。
  return generatedApi.retryPaperImportParse({
    path: { id: importId },
    query: { expected_generation: expectedGeneration }
  });
}

// 量规草稿会校验原题目快照。页面沿用既有类型，历史 JSON 的空值原样传回。
export async function listQuestions(examId: string): Promise<{ questions: Question[] }> {
  return generatedApi.listExamQuestions({ path: { examId } }) as Promise<{ questions: Question[] }>;
}

export async function createQuestion(examId: string, payload: QuestionPayload): Promise<{ question: Question }> {
  return generatedApi.createExamQuestion({ path: { examId }, body: payload as CreateExamQuestionRequest }) as Promise<{ question: Question }>;
}

export async function updateQuestion(questionId: string, payload: Partial<QuestionPayload>): Promise<{ question: Question }> {
  // 创建和编辑共用表单字段。试卷关联只能在创建时提交；PATCH 会拒绝未知字段，空数组和零值需保留。
  const body: UpdateExamQuestionRequest = {
    question_no: payload.question_no,
    question_type: payload.question_type as UpdateExamQuestionRequest["question_type"],
    score: payload.score,
    stem: payload.stem,
    options: payload.options,
    parent_question_no: payload.parent_question_no,
    subquestion_no: payload.subquestion_no,
    knowledge_points: payload.knowledge_points,
    answer_area: payload.answer_area,
    sort_order: payload.sort_order,
    answer_key: payload.answer_key,
  };
  return generatedApi.updateExamQuestion({ path: { id: questionId }, body }) as Promise<{ question: Question }>;
}

export async function deleteQuestion(questionId: string) {
  return generatedApi.deleteExamQuestion({ path: { id: questionId } });
}

export async function createRubric(questionId: string, payload: RubricPayload): Promise<{ rubric: Rubric }> {
  return generatedApi.createExamQuestionRubric({ path: { id: questionId }, body: payload as CreateExamQuestionRubricRequest }) as Promise<{ rubric: Rubric }>;
}

export function createQuestionRubricDraftJob(question: Question, segments: QuestionRubricSegment[], requestId: string, regenerate = false) {
  // 调用方重试时复用原 ID。网关分别用请求头识别请求重发，用请求体中的 ID 识别任务。
  return generatedApi.createQuestionRubricDraftJob({
    path: { examId: question.exam_id, questionId: question.id },
    headers: { "Idempotency-Key": requestId },
    body: { expected_question: question, solution_segments: segments, request_id: requestId, regenerate }
  });
}
export function listQuestionRubricDraftJobs(examId: string, signal?: AbortSignal) {
  return generatedApi.listQuestionRubricDraftJobs({ path: { examId }, signal });
}
export function getQuestionRubricDraftJob(examId: string, jobId: string) {
  return generatedApi.getQuestionRubricDraftJob({ path: { examId, jobId } });
}
export function cancelQuestionRubricDraftJob(examId: string, jobId: string) {
  // 任务由路径定位。每次取消操作沿用新的传输键，不发送请求体。
  return generatedApi.cancelQuestionRubricDraftJob({
    path: { examId, jobId },
    headers: { "Idempotency-Key": crypto.randomUUID() }
  });
}

export async function generateQuestionRubricDraft(question: Question, signal?: AbortSignal, solutionSegments?: QuestionRubricSegment[]): Promise<{ suggested_rubric_candidates: SuggestedRubricCandidate[] }> {
  // 网关用题目快照拒绝过期请求。省略分段时，网关使用已保存的解答步骤。
  return generatedApi.suggestQuestionMathRubricDraft({
    path: { examId: question.exam_id, questionId: question.id },
    body: { expected_question: question, ...(solutionSegments ? { solution_segments: solutionSegments } : {}) },
    signal
  });
}

export async function validatePaperConfig(examId: string) {
  return generatedApi.validateExamPaperConfig({ path: { examId } });
}

export async function listScoringRules(questionId: string, signal?: AbortSignal) {
  return generatedApi.listScoringRules({ path: { id: questionId }, signal });
}

export async function createScoringRule(questionId: string, ruleType: string, config: Record<string, unknown>) {
  return generatedApi.createScoringRule({ path: { id: questionId }, body: { rule_type: ruleType, config } });
}

export async function updateScoringRule(ruleId: string, config: Record<string, unknown>, expectedRevision: number) {
  return generatedApi.updateScoringRule({ path: { id: ruleId }, body: { config, expected_revision: expectedRevision } });
}

export async function publishScoringRule(ruleId: string) {
  return generatedApi.publishScoringRule({ path: { id: ruleId } });
}
