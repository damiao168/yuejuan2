import { describeUserError, getDesktopApiErrorMessage } from "@edugrade/auth-client";

export { DEFAULT_USER_ERROR_MESSAGE, getDesktopApiErrorMessage as getApiErrorMessage, getSafeUserText, NETWORK_USER_ERROR_MESSAGE } from "@edugrade/auth-client";

export function getUserErrorMessage(error: unknown, fallback?: string): string {
  return describeUserError(error, getDesktopApiErrorMessage, fallback);
}
