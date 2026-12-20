import {
  EduGradeApi,
  type CreateExamSessionRequest,
  type ExamSession as GeneratedExamSession,
  type ExamSessionSubjectRequest,
  type ExamSessionChild,
  type ExamSessionCommand,
  type ManagementArchiveCommandResult,
  type ManagementArchiveRequest,
  type ManagementExam as GeneratedManagementExam,
  type ManagementExamPage,
  type ManagementProgress,
  type ManagementUpdateRequest,
  type SingleExamCreateRequest,
  type SingleExamStatusRequest,
  type SingleExamUpdateRequest,
  type operations
} from "@edugrade/sdk";
import { apiClient } from "./client";

const examApi = new EduGradeApi(apiClient);

export type ExamStatus = SingleExamStatusRequest["status"];
export type GradingMode = SingleExamCreateRequest["grading_mode"];
export type { CandidateRefreshResult } from "@edugrade/sdk";

// 旧列表允许缺少时间字段。响应的状态和模式仍为字符串，新增值不受写入枚举限制。
export type Exam = Omit<ExamSessionChild, "created_at" | "updated_at"> & Partial<Pick<ExamSessionChild, "created_at" | "updated_at">>;

export type ExamListFilter = NonNullable<operations["listExams"]["args"]["query"]>;

export type ExamPayload = SingleExamCreateRequest;

// 命令号在提交时绑定。表单必须显式提供场次和学科的班级范围。
type SessionSubject = ExamSessionSubjectRequest & Required<Pick<ExamSessionSubjectRequest, "candidate_rule" | "class_ids">>;
export type ExamSessionPayload = Omit<CreateExamSessionRequest, "command_id" | "subjects">
  & Required<Pick<CreateExamSessionRequest, "appeal_enabled" | "class_ids">>
  & { subjects: SessionSubject[] };

// 旧版回执只持有场次摘要，不能要求它补齐新版本的完整场次和学科时间字段。
export type ExamSession = Pick<GeneratedExamSession,
  "id" | "school_id" | "grade_id" | "template_id" | "template_version" | "name" | "exam_type" | "status"
> & { exams: Exam[] };

export async function listExams(filter: ExamListFilter = {}, signal?: AbortSignal): Promise<{ exams: Exam[]; next_cursor?: string; has_more?: boolean }> {
  // 旧调用以 limit=0 表示使用网关默认分页，生成 SDK 会发送显式零值。
  return examApi.listExams({ query: { ...filter, limit: filter.limit === 0 ? undefined : filter.limit }, ...(signal ? { signal } : {}) });
}

/**
 * 考试选择器需要读取全部分页，避免后续页的考试无法进入阅卷、发布或分析。
 * 任一页请求失败或游标异常都会拒绝；调用方不能把已读取的部分考试当作完整列表。
 */
export async function listAllExams(filter: Omit<ExamListFilter, "limit" | "cursor"> = {}, signal?: AbortSignal): Promise<{ exams: Exam[] }> {
  const exams = new Map<string, Exam>();
  const seenCursors = new Set<string>();
  let cursor: string | undefined;
  while (true) {
    const page = await listExams({ ...filter, limit: 100, cursor }, signal);
    // 切换授权后即使上一页已返回，也不能继续读取下一页或交付旧目录。
    signal?.throwIfAborted();
    for (const exam of page.exams) exams.set(exam.id, exam);
    if (!page.has_more) break;
    // 服务端仍声明有下一页时，空或重复游标代表分页异常，不能静默返回半份列表或反复请求同一页。
    if (!page.next_cursor || seenCursors.has(page.next_cursor)) throw new Error("考试分页异常，请刷新后重试");
    seenCursors.add(page.next_cursor);
    cursor = page.next_cursor;
  }
  return { exams: [...exams.values()] };
}

export async function getExam(id: string, signal?: AbortSignal) {
  return examApi.getExam({ path: { id }, ...(signal ? { signal } : {}) });
}

export async function createExam(payload: ExamPayload) {
  // 旧组织向导的单科创建也经过生产幂等门禁，每次显式提交保留一个请求键。
  return examApi.createExam({ headers: { "Idempotency-Key": crypto.randomUUID() }, body: payload });
}

export async function createExamSession(payload: ExamSessionPayload, commandId: string): Promise<{ exam_session: ExamSession }> {
  // 重试沿用持久化的原命令和原正文，保留旧学科载荷中省略的分区字段。
  return examApi.createExamSession({
    headers: { "Idempotency-Key": commandId },
    body: { ...payload, command_id: commandId }
  });
}

export type ExamSessionCommandResult = Omit<ExamSessionCommand, "exam_session"> & { exam_session?: ExamSession };

export async function recoverExamSessionCommand(commandId: string): Promise<{ command: ExamSessionCommandResult }> {
  // 通过原命令 ID 读取回执，未决状态由创建页决定是否继续查询。
  return examApi.recoverExamSessionCommand({ path: { commandId } });
}

export async function updateExam(id: string, payload: SingleExamUpdateRequest) {
  return examApi.updateExam({ path: { id }, body: payload });
}

export async function updateExamStatus(id: string, status: ExamStatus, expectedRevision: number) {
  return examApi.updateExamStatus({ path: { id }, body: { status, expected_revision: expectedRevision } });
}

export async function refreshExamCandidates(id: string) {
  return examApi.refreshExamCandidates({ path: { examId: id } });
}

/** @deprecated 旧入口不执行归档。整场归档需先检查全部学科，不能用单科修订号自动重试。 */
export async function archiveExam(id: string, expectedRevision: number) {
  return examApi.archiveExam({ path: { id }, body: { expected_revision: expectedRevision } });
}

export type ManagementExamKind = GeneratedManagementExam["kind"];
export type { ManagementArchiveBlocker as ExamArchiveBlocker } from "@edugrade/sdk";

type LegacyOptionalManagementFields = "created_at" | "updated_at" | "legacy_archived" | "archived_subject_ids";

/**
 * 整场查询保留完整学科范围。沿用旧响应的可选字段，新增进度由界面按已知状态处理。
 */
export type ManagementExam = Omit<GeneratedManagementExam, LegacyOptionalManagementFields | "exams" | "progress">
  & Partial<Pick<GeneratedManagementExam, LegacyOptionalManagementFields>>
  & {
    exams: Exam[];
    progress: Omit<ManagementProgress, "status" | "facts_available"> & { status: string; facts_available?: boolean };
  };

export type ManagementExamFilter = Omit<NonNullable<operations["listManagementExams"]["args"]["query"]>, "exam_type">;

export type ManagementExamVersion = Required<Pick<ManagementArchiveRequest, "expected_revision" | "expected_subject_revisions">>;
export type ManagementExamUpdate = ManagementExamVersion & Pick<ManagementUpdateRequest, "name" | "class_ids">;

type ManagementExamList = Partial<Pick<ManagementExamPage, "next_cursor" | "has_more">> & { exams: ManagementExam[] };
type ManagementExamResult = { exam: ManagementExam };
// 已有调用方保守处理未决回执，只有确认成功或网关未接收时才会推进操作。
type ManagementExamCommand = Omit<ManagementArchiveCommandResult, "status" | "exam"> & {
  status: ManagementArchiveCommandResult["status"] | "processing" | "rejected" | "unknown";
  exam?: ManagementExam;
};

export function managementExamVersion(exam: ManagementExam): ManagementExamVersion {
  return { expected_revision: exam.revision, expected_subject_revisions: Object.fromEntries(exam.exams.map((subject) => [subject.id, subject.revision])) };
}

export async function listManagementExams(filter: ManagementExamFilter = {}): Promise<ManagementExamList> {
  // 旧列表以 limit=0 表示使用网关默认分页，生成客户端会保留显式零值。
  return examApi.listManagementExams({ query: { ...filter, limit: filter.limit === 0 ? undefined : filter.limit } });
}

export async function listAllManagementExams(filter: Omit<ManagementExamFilter, "limit" | "cursor"> = {}) {
  const exams = new Map<string, ManagementExam>();
  const seenCursors = new Set<string>();
  let cursor: string | undefined;
  while (true) {
    const result = await listManagementExams({ ...filter, limit: 100, cursor });
    for (const exam of result.exams) exams.set(`${exam.kind}:${exam.id}`, exam);
    if (!result.has_more) break;
    // 分页按整场进行；异常游标不能让半份列表被当作完整考试范围。
    if (!result.next_cursor || seenCursors.has(result.next_cursor)) throw new Error("考试分页异常，请刷新后重试");
    seenCursors.add(result.next_cursor);
    cursor = result.next_cursor;
  }
  return { exams: [...exams.values()] };
}

export async function getManagementExam(kind: ManagementExamKind, id: string): Promise<ManagementExamResult> {
  return examApi.getManagementExam({ path: { kind, id } });
}

export async function updateManagementExam(exam: Pick<ManagementExam, "kind" | "id">, payload: ManagementExamUpdate, commandId: string): Promise<ManagementExamResult> {
  return examApi.updateManagementExam({ path: exam, headers: { "Idempotency-Key": commandId }, body: payload });
}

export async function checkManagementExamArchive(exam: Pick<ManagementExam, "kind" | "id">) {
  return examApi.checkManagementArchive({ path: exam });
}

// 归档和恢复的命令键同时用于网关幂等与业务回执，重试必须继续使用调用方保留的原键。
export async function archiveManagementExam(exam: Pick<ManagementExam, "kind" | "id">, version: ManagementExamVersion, commandId: string): Promise<ManagementExamResult> {
  return examApi.archiveManagementExam({ path: exam, headers: { "Idempotency-Key": commandId }, body: { ...version, command_id: commandId } });
}

export async function restoreManagementExam(exam: Pick<ManagementExam, "kind" | "id">, version: ManagementExamVersion, commandId: string): Promise<ManagementExamResult> {
  return examApi.restoreManagementExam({ path: exam, headers: { "Idempotency-Key": commandId }, body: { ...version, command_id: commandId } });
}

export async function recoverManagementExamCommand(commandId: string): Promise<{ command: ManagementExamCommand }> {
  return examApi.recoverManagementArchiveCommand({ path: { commandID: commandId } });
}
