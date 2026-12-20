import { EduGradeApi, type AuditLog, type operations } from "@edugrade/sdk";
import { downloadAsyncExport, type AsyncExportAttempt } from "./asyncExport";
import { apiClient } from "./client";

const auditListApi = new EduGradeApi(apiClient);

// 导出同时涉及敏感查询和文件读取，固定走网关路由，拒绝重定向到其他地址。
const auditApi = new EduGradeApi({
  request: (path, options) => apiClient.request(path, { ...options, cache: "no-store", redirect: "error" }),
  requestBlob: (path, options) => apiClient.requestBlob(path, { ...options, cache: "no-store", redirect: "error" })
});

export type { AuditLog };

export type AuditLogFilter = NonNullable<operations["listAuditLogs"]["args"]["query"]>;

export async function listAuditLogs(filter: AuditLogFilter = {}, signal?: AbortSignal) {
  return auditListApi.listAuditLogs({ query: { ...filter, limit: filter.limit || undefined }, signal });
}

export { AsyncExportTerminalError as AuditLogExportTerminalError } from "./asyncExport";
export type AuditLogExportAttempt = AsyncExportAttempt;

export function exportAuditLogs(filter: AuditLogFilter, attempt: AuditLogExportAttempt, signal: AbortSignal) {
  const { cursor: _cursor, ...query } = filter;
  return downloadAsyncExport("操作记录", attempt, signal,
    () => auditApi.createAuditLogExport({ query, headers: { "Idempotency-Key": attempt.idempotencyKey }, signal }),
    exportId => auditApi.getAuditLogExport({ path: { exportId }, signal }),
    exportId => auditApi.downloadAuditLogExport({ path: { exportId }, signal }),
    () => auditApi.exportAuditLogs({ query, signal })
  );
}
