import { administrationErrorMessages } from "./administrationErrorMessages";
import { getHttpApiErrorMessage, getSharedApiErrorMessage, lookupErrorMessage } from "./errorMessages";
import { studentResultErrorMessages } from "./studentResultErrorMessages";

export { getWebAdminApiErrorMessage, translatePaperImportIssueCodes } from "./administrationErrorMessages";
export { subscribeBeforeUnload } from "./browserLifecycle";
export { DEFAULT_USER_ERROR_MESSAGE, describeUserError, getDesktopApiErrorMessage, getSafeUserText, NETWORK_USER_ERROR_MESSAGE } from "./errorMessages";
export { createPendingLogoutMarker } from "./pendingLogout";
export { isWithinUtf8ByteLimit, newPasswordProblem, passwordMinimumForRoles, PASSWORD_MAXIMUM_BYTES } from "./passwordPolicy";
export { createSSEParser, type ServerSentEvent } from "./sseParser";
export { createSessionExpiryMonitor, isSessionExpiryResponse, SESSION_EXPIRED_EVENT } from "./sessionExpiry";
export { getStudentApiErrorMessage, type StudentErrorContext } from "./studentResultErrorMessages";
export { ApiClientError, createEduGradeTransport, normalizeApiError, parseRetryAfterSeconds, readTransportError, readUploadError, type ApiErrorPayload, type TransportErrorDetails } from "./transport";

/** 按公开错误码查找中文文案。应用入口选择对应端的文案和 HTTP 兜底。 */
export function getApiErrorMessage(code?: string, status?: number): string {
  return getSharedApiErrorMessage(code) ??
    lookupErrorMessage(administrationErrorMessages, code) ??
    lookupErrorMessage(studentResultErrorMessages, code) ??
    getHttpApiErrorMessage(status);
}
