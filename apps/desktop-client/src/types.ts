import type {
  AuthTokenResponse, AuthUser as ApiAuthUser, ExamSessionChild, ObjectiveGradePoint,
  ReviewCommandRubricSelection, ReviewTask as ApiReviewTask,
} from "@edugrade/sdk";

export type AuthUser = Pick<ApiAuthUser,
  "id" | "tenant_id" | "tenant_code" | "username" | "display_name" | "status" | "roles" | "permissions" | "data_scope"
>;

export type LoginResult = Pick<AuthTokenResponse, "access_token" | "expires_at"> & {
  token_type: string;
  user: AuthUser;
};

// 旧离线包可能缺少轮次和更新时间，读取时沿用原有可选字段。
export type ReviewTask = Pick<ApiReviewTask,
  "id" | "revision" | "exam_id" | "question_id" | "question_no" | "answer_segment_id" | "submission_id"
  | "anonymous_code" | "source" | "status" | "priority" | "assigned_to" | "due_at" | "created_at"
> & Partial<Pick<ApiReviewTask, "grade_round" | "updated_at">>;

export type Exam = Pick<ExamSessionChild,
  "id" | "tenant_id" | "school_id" | "name" | "subject" | "exam_type" | "total_score" | "status" | "grading_mode"
> & Partial<Pick<ExamSessionChild, "created_at">>;

export interface FileAsset {
  id: string;
  tenant_id: string;
  owner_type: string;
  owner_id?: string;
  exam_id?: string;
  submission_id?: string;
  original_name: string;
  content_type: string;
  size_bytes: number;
  hash_sha256: string;
  visibility: string;
  uploaded_by: string;
  created_at: string;
}

export interface SubmissionPage {
  id: string;
  tenant_id: string;
  submission_id: string;
  file_asset_id: string;
  page_no: number;
  status: string;
  quality_issues?: string[];
  created_at: string;
}

export interface AnswerSegment {
  id: string;
  tenant_id: string;
  submission_id: string;
  submission_page_id: string;
  question_id: string;
  question_no: string;
  bbox: number[];
  source: string;
  status: string;
  review_notes?: string;
  created_at: string;
}

export interface RubricPoint {
  id: string;
  description: string;
  score: number;
  required: boolean;
}

export interface Rubric {
  id: string;
  question_id: string;
  version: string;
  status: string;
  max_score: number;
  points: RubricPoint[];
  deductions?: Record<string, unknown>[];
  examples?: Record<string, unknown>[];
}

export interface Question {
  id: string;
  tenant_id: string;
  exam_id: string;
  question_no: string;
  question_type: string;
  score: number;
  stem?: string;
  knowledge_points: string[];
  rubric?: Rubric;
}

export type PointResult = Pick<ObjectiveGradePoint, "code" | "label" | "score">;

export interface AiGrade {
  id: string;
  tenant_id: string;
  answer_segment_id: string;
  question_id: string;
  question_no: string;
  suggested_score: number;
  max_score: number;
  confidence: number;
  matched_points: PointResult[];
  missing_points: PointResult[];
  risk_flags: string[];
  mock: boolean;
  student_feedback?: string;
  created_at: string;
}

export type RubricSelection = ReviewCommandRubricSelection;

export interface OfflineTaskPackage {
  task: ReviewTask;
  segment?: AnswerSegment;
  page?: SubmissionPage;
  ocrText: string;
  question?: Question;
  aiGrades: AiGrade[];
  warnings: string[];
  downloadedAt: string;
  rubricVersion?: string;
  // 旧加密草稿可能没有来源标记；界面不能把旧版可编辑题库快照称为任务冻结细则。
  assessmentSource?: "task_context";
  // 原件随草稿正文一同加密；身份与摘要在恢复时重新核对，不能把旧任务的图片用作当前评分材料。
  answerMaterial?: OfflineAnswerMaterial;
}

export interface OfflineAnswerMaterial {
  version: 1;
  taskId: string;
  taskRevision: number;
  questionId: string;
  answerSegmentId: string;
  contentType: string;
  filename?: string;
  byteLength: number;
  sha256: string;
  base64: string;
}

export interface OfflineGradeDraft {
  taskId: string;
  score: number | null;
  rubricSelections: Record<string, number>;
  comments: string;
  studentFeedback: string;
  privateNote: string;
  reason: string;
}

export type OfflineSyncStatus = "draft" | "syncing" | "synced" | "failed" | "conflict";

export interface OfflineDraftRecord {
  taskId: string;
  anonymousCode: string;
  savedAt: string;
  expiresAt: string;
  syncStatus: OfflineSyncStatus;
  syncMessage?: string;
  packageSnapshot: OfflineTaskPackage;
  draft: OfflineGradeDraft;
  // 可选以兼容旧草稿；首次发送前写入加密正文，重启后仍用同一命令和输入核对回执。
  submissionCommand?: OfflineGradeCommand;
}

export interface OfflineGradeCommand {
  id: string;
  taskId: string;
  server: string;
  tenantId: string;
  actorId: string;
  payload: import("./api/review").SubmitHumanGradePayload;
}

export type { SubmissionQualityIssue, SubmissionQualityResult } from "@edugrade/sdk";

export type WorkspaceKey = "connect" | "tasks" | "scan" | "offline" | "sync" | "diagnostics" | "logs";

export type QueueStatus = "pending" | "uploading" | "succeeded" | "failed" | "conflict" | "not_configured";

export type UploadState =
  | { status: "pending" }
  | { status: "uploading"; progress: number }
  | { status: "failed"; error: string }
  | { status: "conflict"; reason: string }
  | { status: "succeeded"; fileAssetId: string };

export type ScanQualityStatus = "passed" | "warning" | "failed" | "not_configured";

export interface ScanQualityCheck {
  key: string;
  label: string;
  status: ScanQualityStatus;
  detail: string;
}

export interface SyncQueueItem {
  id: string;
  title: string;
  kind: "scan_upload" | "offline_grade" | "system";
  status: QueueStatus;
  progress: number;
  detail: string;
  updatedAt: string;
  examId?: string;
  captureBatchId?: string;
  examName?: string;
  /** 名称只辅助核对；上传归属始终沿用 examId/captureBatchId。 */
  captureBatchName?: string;
  captureBatchCreatedAt?: string;
  submissionId?: string;
  pageNo?: number;
  fileName?: string;
  fileSize?: number;
  contentType?: string;
  previewUrl?: string;
  fileAssetId?: string;
  serverStatus?: string;
  requiresReselect?: boolean;
  qualityChecks?: ScanQualityCheck[];
  /** 原生 SQLite 和暂存区中的标识，不是文件系统路径。 */
  localAssetId?: string;
  /** 由资产哈希和答题页上下文派生的稳定上传标识。 */
  idempotencyKey?: string;
  retryCount?: number;
  confirmedOffset?: number;
  remoteUploadId?: string;
}

export type CapabilityStatus = "ready" | "not_configured" | "browser_fallback" | "unavailable" | "legacy_data";

export interface CapabilityProbe {
  key: string;
  name: string;
  status: CapabilityStatus;
  detail: string;
}

export interface RuntimeDiagnostics {
  runtime: string;
  platform: string;
  appVersion: string;
  logPath?: string;
}

export interface LocalCacheSecurityIssue {
  key: string;
  severity: "warning" | "critical";
  message: string;
}

export interface LocalCacheSecurityStatus {
  status: "passed" | "warning";
  checkedAt: string;
  scannedKeys: number;
  issues: LocalCacheSecurityIssue[];
}

export type { SystemDependencyStatus as DependencyStatus, SystemStatusResponse as SystemStatus } from "@edugrade/sdk";

export interface LocalLogEntry {
  id: string;
  at: string;
  level: "info" | "warning" | "error";
  message: string;
  context?: string;
}
