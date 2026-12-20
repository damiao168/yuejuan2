import { getStudentApiErrorMessage, type StudentErrorContext } from "@edugrade/auth-client";
import { PortalApiError } from "./api";

export function friendlyError(reason: unknown, context: StudentErrorContext = "result") {
  const error = reason instanceof PortalApiError ? reason : undefined;
  return getStudentApiErrorMessage(error?.code, error?.status, context);
}

export function sessionExpired(reason: unknown) {
  return reason instanceof PortalApiError && reason.status === 401 && reason.code !== "invalid_credentials";
}

export function studentReleaseChanged(reason: unknown) {
  return reason instanceof PortalApiError && reason.code === "student_release_changed";
}
