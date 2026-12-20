import { EduGradeApi } from "@edugrade/sdk";
import { downloadAsyncExport, type AsyncExportAttempt } from "./asyncExport";
import { assertBusinessCommandSession, executeBusinessCommand, getBusinessCommandSession, hasPersistedBusinessCommand, type BusinessCommandAttempt } from "./businessCommand";
import { apiClient } from "./client";

const reportReadApi = new EduGradeApi(apiClient);

// 异步导出需要禁用缓存并拒绝重定向，普通报表查询沿用管理端的请求选项。
const reportApi = new EduGradeApi({
  request: (path, options) => apiClient.request(path, { ...options, cache: "no-store", redirect: "error" }),
  requestBlob: (path, options) => apiClient.requestBlob(path, { ...options, cache: "no-store", redirect: "error" })
});

export type {
  ClassComparison, ClassReport, ErrorClue, GradingQualityReport, KnowledgeMastery, OptionCount,
  OverviewReport, QuestionAnalysis, QuestionWeakness, ReportEmptyState, ReportMetric,
  ScoreDistributionBucket, ScoreStats
} from "@edugrade/sdk";

export async function getReportOverview(examId: string, signal?: AbortSignal) {
  return reportReadApi.getReportOverview({ path: { examId }, ...(signal ? { signal } : {}) });
}

export async function listClassReports(examId: string, signal?: AbortSignal) {
  return reportReadApi.listClassReports({ path: { examId }, ...(signal ? { signal } : {}) });
}

export async function listQuestionReports(examId: string, signal?: AbortSignal) {
  return reportReadApi.listQuestionReports({ path: { examId }, ...(signal ? { signal } : {}) });
}

export async function getGradingQualityReport(examId: string, signal?: AbortSignal) {
  return reportReadApi.getGradingQualityReport({ path: { examId }, ...(signal ? { signal } : {}) });
}

export async function exportLearningReport(examId: string, attempt?: BusinessCommandAttempt) {
  return executeBusinessCommand("report.export", examId, null,
    commandId => apiClient.requestBlob(`/api/v1/exams/${encodeURIComponent(examId)}/reports/export`, { method: "POST", headers: { "Idempotency-Key": commandId } }),
    value => {
      // 命令恢复回执里的文件是 Base64；还原成与首次 Blob 下载相同的返回形状。
      const result = value as { Content: string; ContentType: string; Filename: string; Watermark: string };
      // atob 的每个字符都是一个字节，不涉及 UTF-16 代理对合并。
      const bytes = Uint8Array.from(atob(result.Content), character => character.codePointAt(0) ?? 0);
      return { blob: new Blob([bytes], { type: result.ContentType }), contentType: result.ContentType, filename: result.Filename, watermark: result.Watermark };
    }, attempt);
}

type LearningReportExportAttempt = AsyncExportAttempt & { legacyCommand?: BusinessCommandAttempt };

export async function exportLearningReportAsync(examId: string, attempt: LearningReportExportAttempt, signal: AbortSignal) {
  const session = getBusinessCommandSession();
  const ensureCurrent = () => {
    signal.throwIfAborted();
    assertBusinessCommandSession(session);
  };
  const legacy = () => {
    ensureCurrent();
    // 另一个页面可能已清理共享记录，同一次导出仍按最初的同步命令 ID 恢复。
    attempt.legacyCommand ??= {};
    return exportLearningReport(examId, attempt.legacyCommand);
  };
  ensureCurrent();
  // 新尝试优先接续该考试的旧命令。异步尝试即使未拿到任务号，也继续使用原入口。
  if (!attempt.exportId && attempt.route === undefined && hasPersistedBusinessCommand("report.export", examId, session)) {
    attempt.route = "legacy";
  }
  const result = await downloadAsyncExport("学情报告", attempt, signal,
    () => reportApi.createExamReportExport({ path: { examId }, headers: { "Idempotency-Key": attempt.idempotencyKey }, signal }),
    exportId => {
      ensureCurrent();
      return reportApi.getExamReportExport({ path: { examId, exportId }, signal });
    },
    exportId => {
      ensureCurrent();
      return reportApi.downloadExamReportExport({ path: { examId, exportId }, signal });
    },
    legacy
  );
  ensureCurrent();
  return result;
}
