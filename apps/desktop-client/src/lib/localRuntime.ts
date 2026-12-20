import { invokeNative as invoke, type JsonCommand, type NativeJsonCallArgs, type NativeResult } from "./nativeInvoke";
import type { CapabilityProbe, LocalCacheSecurityStatus, LocalLogEntry, RuntimeDiagnostics } from "../types";
import type { OfflineAccess } from "./durableStore";

const logKey = "edugrade.desktop.logs";
const redactedValue = "[REDACTED]";
const bearerPattern = /\bBearer\s+[a-z0-9._~+/=-]+/gi;
let runtimeLogs: LocalLogEntry[] = [];

export interface StoredDesktopCredentials {
  server_url: string;
  tenant_code: string;
  username: string;
  password: string;
}

export interface DesktopAccountScope {
  server: string;
  tenantId: string;
  actorId: string;
}

export interface RememberedDesktopAccount {
  id: string;
  serverUrl: string;
  tenantCode: string;
  username: string;
  scope: DesktopAccountScope | null;
  savedLogin: boolean;
  offlineAccess: OfflineAccess | null;
}

export function isTauriRuntime() {
  return typeof window !== "undefined" && Boolean(window.__TAURI_INTERNALS__);
}

export async function getRuntimeDiagnostics(): Promise<RuntimeDiagnostics> {
  const native = await invokeOptional("runtime_diagnostics");
  if (native) {
    return native;
  }
  return {
    runtime: "browser-dev",
    platform: navigator.platform || "unknown",
    appVersion: "0.1.0",
    logPath: "浏览器开发模式 localStorage"
  };
}

export async function getCapabilityStatuses(sessionId?: string): Promise<CapabilityProbe[]> {
  const native = await invokeOptional("capability_statuses", { sessionId: sessionId || null });
  if (native) {
    return native;
  }
  return [
    {
      key: "secure_config",
      name: "本地加密配置存储",
      status: "unavailable",
      detail: "浏览器开发模式不提供系统凭据库；不会降级为 localStorage 保存密码。"
    },
    {
      key: "local_cache",
      name: "SQLite 本地缓存",
      status: "not_configured",
      detail: "未配置/待接入 SQLite schema、加密密钥和离线任务包缓存。"
    },
    {
      key: "device_binding",
      name: "设备绑定",
      status: "not_configured",
      detail: "未配置/待接入后端设备登记、吊销和绑定校验接口。"
    },
    {
      key: "auto_update",
      name: "自动更新",
      status: "not_configured",
      detail: "未配置/待接入内网更新源、签名校验和灰度策略。"
    }
  ];
}

export async function appendLocalLog(entry: Omit<LocalLogEntry, "id" | "at">) {
  // 写入原生日志或浏览器缓存之前统一脱敏，避免调用方漏处理令牌和密码。
  const next = redactLocalLogEntry({
    id: crypto.randomUUID(),
    at: new Date().toISOString(),
    ...entry
  });
  if (isTauriRuntime()) {
    await invoke("append_local_log", { entry: next });
    runtimeLogs = [next, ...runtimeLogs].slice(0, 120);
  } else {
    const current = readLocalLogs();
    window.localStorage.setItem(logKey, JSON.stringify([next, ...current].slice(0, 120)));
  }
  return next;
}

export function readLocalLogs(): LocalLogEntry[] {
  if (isTauriRuntime()) {
    return [...runtimeLogs];
  }
  try {
    const raw = window.localStorage.getItem(logKey);
    if (!raw) {
      return [];
    }
    const parsed = JSON.parse(raw) as LocalLogEntry[];
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

export async function clearLocalLogs() {
  if (isTauriRuntime()) {
    await invoke("clear_local_logs");
    runtimeLogs = [];
    return;
  }
  window.localStorage.removeItem(logKey);
}

export async function listRememberedDesktopAccounts(): Promise<RememberedDesktopAccount[]> {
  requireTauriCredentialStore();
  return invoke("list_desktop_accounts");
}

export async function loadStoredCredentials(id: string): Promise<StoredDesktopCredentials | null> {
  requireTauriCredentialStore();
  return invoke("load_desktop_credentials", { id });
}

export async function saveStoredCredentials(credentials: StoredDesktopCredentials, scope: DesktopAccountScope, sessionId: string, migrateLegacy: boolean): Promise<void> {
  requireTauriCredentialStore();
  await invoke("save_desktop_credentials", { credentials, scope, sessionId, migrateLegacy });
}

export async function deleteStoredCredentials(
  account: DesktopAccountScope | { id: string },
  sessionId?: string,
  verifiedCredentials?: StoredDesktopCredentials
): Promise<void> {
  requireTauriCredentialStore();
  await invoke("delete_desktop_credentials", { account, sessionId: sessionId ?? null, verifiedCredentials: verifiedCredentials ?? null });
}

export function redactSensitiveText(value: string): string {
  return redactSensitiveAssignments(value.replace(bearerPattern, `Bearer ${redactedValue}`));
}

function redactSensitiveAssignments(value: string): string {
  // 每次调用新建正则，避免 lastIndex 串到下一条日志；引号值仍按双引号、单引号、裸值的顺序尝试。
  // token 字段共用可选分隔符，捕获组仍保留完整键名，供脱敏后原样展示大小写。
  const prefixPattern = /["']?\b(authorization|(?:access|refresh|id)[_-]?token|password|secret|credential)\b["']?\s*[:=]\s*/gi;
  const valuePattern = /(?:"[^"]*"|'[^']*'|[^\s,;}]+)/y;
  const parts: string[] = [];
  let copiedThrough = 0;
  for (let prefixMatch = prefixPattern.exec(value); prefixMatch !== null; prefixMatch = prefixPattern.exec(value)) {
    // 值必须紧接前缀；缺值时保留原文，不能搜到远处的另一个值。
    valuePattern.lastIndex = prefixPattern.lastIndex;
    const valueMatch = valuePattern.exec(value);
    if (!valueMatch) {
      continue;
    }
    parts.push(value.slice(copiedThrough, prefixMatch.index), `${prefixMatch[1]}=${redactedValue}`);
    copiedThrough = valuePattern.lastIndex;
    // 已消费的引号内容可能含敏感字段，下一次只从整个值之后继续。
    prefixPattern.lastIndex = copiedThrough;
  }
  parts.push(value.slice(copiedThrough));
  return parts.join("");
}

export function redactLocalLogEntry(entry: LocalLogEntry): LocalLogEntry {
  return {
    ...entry,
    message: redactSensitiveText(entry.message),
    context: entry.context ? redactSensitiveText(entry.context) : entry.context
  };
}

export function scanLocalCacheSecurity(): LocalCacheSecurityStatus {
  const issues: LocalCacheSecurityStatus["issues"] = [];
  let scannedKeys = 0;
  const sensitiveKeyPattern = /(access[_-]?token|refresh[_-]?token|id[_-]?token|auth|session|password|secret|credential)/i;
  const sensitiveValuePattern = /"(access_token|refresh_token|id_token|password|secret|credential|authorization)"\s*:/i;
  for (let index = 0; index < window.localStorage.length; index += 1) {
    const key = window.localStorage.key(index);
    if (!key?.startsWith("edugrade.desktop.")) {
      continue;
    }
    scannedKeys += 1;
    if (sensitiveKeyPattern.test(key)) {
      issues.push({
        key,
        severity: "critical",
        message: "本地缓存键名疑似保存认证或密钥数据，请迁移到内存或安全存储。"
      });
    }
    const value = window.localStorage.getItem(key) ?? "";
    if (sensitiveValuePattern.test(value)) {
      issues.push({
        key,
        severity: "critical",
        message: "本地缓存内容疑似包含认证或密钥字段，诊断页已隐藏具体值。"
      });
    }
  }
  return {
    status: issues.length ? "warning" : "passed",
    checkedAt: new Date().toISOString(),
    scannedKeys,
    issues
  };
}

async function invokeOptional<Name extends JsonCommand>(command: Name, ...args: NativeJsonCallArgs<Name>): Promise<NativeResult<Name> | null> {
  // 仅供可降级的诊断信息使用；凭据和草稿等必要存储不能通过这里吞掉原生调用失败。
  if (!isTauriRuntime()) {
    return null;
  }
  try {
    return await invoke(command, ...args);
  } catch {
    return null;
  }
}

function requireTauriCredentialStore() {
  if (!isTauriRuntime()) {
    throw new Error("系统凭据库仅在 Windows 桌面客户端中可用；已拒绝不安全降级。");
  }
}
