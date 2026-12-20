const storageNames = ["localStorage", "sessionStorage"] as const;

// Cookie 退出可能在响应前中断。各应用沿用自己的标记键，刷新时先处理未确认的退出。
export function createPendingLogoutMarker(key: string) {
  const probeKey = `${key}.probe`;

  function hasPendingLogout(): boolean {
    let durable = false;
    for (const name of storageNames) {
      try {
        const storage = window[name];
        if (storage.getItem(key) === "1") return true;
        // 只读检查发现不了配额耗尽，必须确认退出意图可以跨刷新保存。
        storage.setItem(probeKey, "1");
        durable ||= storage.getItem(probeKey) === "1";
        storage.removeItem(probeKey);
      } catch { /* 继续尝试另一种跨刷新存储。 */ }
    }
    // 无法保存退出意图时，启动先撤销 Cookie，避免恢复上一个会话。
    return !durable;
  }

  function rememberPendingLogout(pending: boolean): void {
    // 标记不含身份或凭据；双写使一种存储被禁用时仍可能保留退出意图。
    for (const name of storageNames) {
      try {
        if (pending) window[name].setItem(key, "1");
        else window[name].removeItem(key);
      } catch { /* 完全不可写时由启动检查先撤销会话。 */ }
    }
  }

  return { hasPendingLogout, rememberPendingLogout };
}
