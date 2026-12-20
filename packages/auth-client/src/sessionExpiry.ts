export const SESSION_EXPIRED_EVENT = "edugrade:session-expired";

type RequestFailure = { status: number; code?: string };

export function isSessionExpiryResponse(path: string, { status, code }: RequestFailure): boolean {
  if (status !== 401) return false;
  const pathname = path.split("?", 1)[0];
  if (!pathname.startsWith("/api/v1/") || pathname.startsWith("/api/v1/public/")) return false;
  // 登录、激活、恢复与退出由各自流程处理，表单校验失败不会作废仍有效的会话。
  if (/^\/api\/v1\/auth\/(?:login|logout(?:-all)?|token|wechat|activation|recovery)(?:\/|$)/.test(pathname)) return false;
  return !(pathname === "/api/v1/auth/password" && code === "current_password_invalid") &&
    !(pathname === "/api/v1/auth/reauthenticate" && code === "reauthentication_failed");
}

function announceSessionExpiry() {
  if (typeof window !== "undefined") window.dispatchEvent(new Event(SESSION_EXPIRED_EVENT));
}

// createSessionExpiryMonitor 在请求发出时捕获会话，同账号重登也换标识。清理和并发 401 只能影响原会话。
export function createSessionExpiryMonitor(onExpired = announceSessionExpiry) {
  let active: { locked: boolean } | undefined;

  return {
    activate(locked = false) {
      const session = { locked };
      active = session;
      return () => {
        if (active === session) active = undefined;
      };
    },
    clear() {
      active = undefined;
    },
    watch(path: string, credentials?: RequestCredentials) {
      const session = active;
      const pathname = path.split("?", 1)[0];
      return (error: RequestFailure) => {
        if (!session || active !== session || credentials === "omit" || !isSessionExpiryResponse(path, error)) return;
        // 公用电脑锁定后，旧业务请求可能收到预期的 401。只接受当前会话锁定或解锁入口的失效响应。
        if (session.locked && pathname !== "/api/v1/auth/lock" && pathname !== "/api/v1/auth/reauthenticate") return;
        active = undefined;
        onExpired();
      };
    }
  };
}
