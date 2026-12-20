import { useSyncExternalStore } from "react";
import { getBusinessCommandSession } from "../api/businessCommand";

function subscribeSession(notify: () => void) {
  window.addEventListener("business-command-scope-changed", notify);
  return () => window.removeEventListener("business-command-scope-changed", notify);
}

// 锁屏和退出会先清空命令范围。订阅代次才能在业务页面尚未卸载时停止旧身份的请求。
export function useBusinessCommandSession() {
  return useSyncExternalStore(subscribeSession, getBusinessCommandSession, getBusinessCommandSession);
}
