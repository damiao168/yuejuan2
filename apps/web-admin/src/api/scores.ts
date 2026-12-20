import {
  EduGradeApi,
  type ApiBlobResponse,
  type operations,
  type ScoreCommandConfirmInput,
  type ScoreCommandPublishInput,
  type ScoreCommandPublishResult,
  type ScoreCommandSubmissionGrade,
  type ScoreGradeQualityCheckResult,
  type ScoreRosterEntry,
} from "@edugrade/sdk";
import { downloadAsyncExport, isMissingExportRoute, type AsyncExportAttempt } from "./asyncExport";
import { assertBusinessCommandSession, captureBusinessCommandSession, executeBusinessCommand } from "./businessCommand";
import { apiClient, ApiClientError } from "./client";

const scoreApi = new EduGradeApi(apiClient);

// 异步成绩导出的回执和文件使用固定网关路由，避免缓存与重定向下载。
const scoreExportApi = new EduGradeApi({
  request: (path, options) => apiClient.request(path, { ...options, cache: "no-store", redirect: "error" }),
  requestBlob: (path, options) => apiClient.requestBlob(path, { ...options, cache: "no-store", redirect: "error" })
});

export type {
  ScoreCommandFinalGrade as FinalGrade,
  ScoreCommandQualityIssue as QualityIssue,
  ScoreCommandSubmissionGrade as SubmissionGrade,
  ScoreFinalizeResult as FinalizeResult,
  ScoreGradeQualityCheckResult as QualityCheckResult,
  ScoreGradeQualityReport as QualityReport,
} from "@edugrade/sdk";

export type RosterStatus = ScoreRosterEntry["status"];
export type { ScoreRosterEntry as RosterEntry, ScoreRosterReport as RosterReport, ScoreRosterSummary as RosterSummary } from "@edugrade/sdk";

export type PublishResult = ScoreCommandPublishResult;

type GradeFilter = NonNullable<operations["listExamGrades"]["args"]["query"]>;

export type ScoreExport = ApiBlobResponse;

export async function finalizeExamGrades(examId: string) {
  // 汇总沿用传输层为本次请求生成的幂等键，不复用下方确认或发布的命令标识。
  return scoreApi.finalizeExamGrades({ path: { examId } });
}

export async function listExamGrades(examId: string, filter: GradeFilter = {}) {
  // 旧查询用 0 表示采用默认页大小。SDK 会保留 0，而网关只接受 1 至 200。
  return scoreApi.listExamGrades({
    path: { examId },
    query: { ...filter, limit: filter.limit === 0 ? undefined : filter.limit },
  });
}

export async function checkExamGradeQuality(examId: string, stage: ScoreGradeQualityCheckResult["stage"] = "publish") {
  // 管理端默认查看发布条件。网关省略 stage 时只检查确认条件。
  return scoreApi.checkExamGradeQuality({
    path: { examId },
    query: stage === "publish" ? { stage } : undefined,
  });
}

export async function listExamRoster(examId: string) {
  return scoreApi.getExamRosterReport({ path: { examId } });
}

// 兼容续发使用服务端冻结的原命令载荷，SDK 不在客户端补字段或重建原因。
export async function confirmExamGrades(examId: string, reason: string) {
  return executeBusinessCommand("score.confirm", examId, { reason },
    (commandId, original) => scoreApi.confirmExamGrades({
      path: { examId }, headers: { "Idempotency-Key": commandId }, body: original as ScoreCommandConfirmInput
    }),
    result => ({ grades: result as ScoreCommandSubmissionGrade[] })
  );
}

export async function publishExamGrades(examId: string, reason: string) {
  return executeBusinessCommand("score.publish", examId, { reason },
    (commandId, original) => scoreApi.publishExamGrades({
      path: { examId }, headers: { "Idempotency-Key": commandId }, body: original as ScoreCommandPublishInput
    }),
    result => result as PublishResult
  );
}

export async function exportExamGrades(examId: string, signal?: AbortSignal): Promise<ScoreExport> {
  return apiClient.requestBlob(`/api/v1/exams/${encodeURIComponent(examId)}/grades/export`, { signal });
}

/** 内部核验表包含尚未发布的成绩；正式交付使用发布快照导出。 */
export async function exportExamGradeReport(examId: string, signal?: AbortSignal): Promise<ScoreExport> {
  return apiClient.requestBlob(`/api/v1/exams/${encodeURIComponent(examId)}/grades/export/report`, { signal });
}

/** 每科均已发布时，按冻结班级生成教师 Excel；旧 CSV 接口仍保持原格式。 */
export async function exportPublishedExamGrades(examId: string, signal?: AbortSignal): Promise<ScoreExport> {
  return apiClient.requestBlob(`/api/v1/exams/${encodeURIComponent(examId)}/score-releases/export?format=xlsx`, { signal });
}

/** 同一导出在回执丢失时复用提交键，拿到任务编号后只查询原任务。 */
export async function exportPublishedExamGradesAsync(examId: string, attempt: AsyncExportAttempt, signal: AbortSignal): Promise<ScoreExport> {
  const session = captureBusinessCommandSession();
  const inSession = async <T>(request: () => Promise<T>) => {
    // 查询与下载可能在后续轮询开始。切换账号后不能借用新会话读取旧任务。
    assertBusinessCommandSession(session);
    const result = await request();
    assertBusinessCommandSession(session);
    return result;
  };
  return downloadAsyncExport("教师成绩表", attempt, signal,
    () => inSession(() => scoreExportApi.createExamScoreReleaseExport({ path: { examId }, headers: { "Idempotency-Key": attempt.idempotencyKey }, signal })),
    exportId => inSession(() => scoreExportApi.getExamScoreReleaseExport({ path: { examId, exportId }, signal })),
    exportId => inSession(() => scoreExportApi.downloadExamScoreReleaseExport({ path: { examId, exportId }, signal })),
    () => inSession(() => exportPublishedExamGrades(examId, signal)),
    // 部分旧网关用 405 表示未注册 POST；业务错误不能触发兼容下载。
    error => isMissingExportRoute(error) || (error instanceof ApiClientError && error.status === 405)
  );
}
