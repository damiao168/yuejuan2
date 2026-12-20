import { useCallback, type Dispatch, type RefObject, type SetStateAction } from "react";
import { getCurrentUser } from "../../api/auth";
import type { DesktopApiClient } from "../../api/client";
import { getUserErrorMessage } from "../../api/userError";
import { clearDurableSession } from "../../lib/durableStore";
import type { AuthUser, LocalLogEntry } from "../../types";

interface VerificationOptions {
  client: DesktopApiClient;
  token: string | null;
  user: AuthUser | null;
  loginAttemptRef: RefObject<number>;
  setAuthError: Dispatch<SetStateAction<string | null>>;
  clearLocalIdentity: () => void;
  setUser: Dispatch<SetStateAction<AuthUser | null>>;
  logEvent: (level: LocalLogEntry["level"], message: string, context?: string) => Promise<void>;
}

// 身份变化立即废弃页面会话，随后清理原生绑定；清理结果受同一登录代次保护。
export function useDesktopSessionVerification({ client, token, user, loginAttemptRef, setAuthError,
  clearLocalIdentity, setUser, logEvent }: VerificationOptions) {
  const checkSession = useCallback(async () => {
    if (!token) { setAuthError("本机解锁不包含服务端登录权限，请联网登录后校验。"); return; }
    const attempt = loginAttemptRef.current;
    setAuthError(null);
    try {
      const result = await getCurrentUser(client);
      if (attempt !== loginAttemptRef.current) return;
      if (user && (result.user.id !== user.id || result.user.tenant_id !== user.tenant_id)) {
        const invalidation = ++loginAttemptRef.current;
        clearLocalIdentity();
        const message = "服务端身份已变化，请重新登录。";
        setAuthError(message);
        try {
          await clearDurableSession();
        } catch (error) {
          if (invalidation === loginAttemptRef.current) {
            setAuthError(`${message} ${getUserErrorMessage(error, "本地会话清理失败。")}`);
          }
        }
        await logEvent("warning", "session verification failed", message);
        return;
      }
      setUser(result.user);
      await logEvent("info", "session verified", result.user.username);
    } catch (error) {
      if (attempt !== loginAttemptRef.current) return;
      const message = getUserErrorMessage(error, "登录状态校验失败");
      setAuthError(message);
      await logEvent("warning", "session verification failed", message);
    }
  }, [client, logEvent, token, user, loginAttemptRef, setAuthError, clearLocalIdentity, setUser]);

  return checkSession;
}
