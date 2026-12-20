import { EduGradeApi, type BusinessCommandReceipt } from "@edugrade/sdk";
import { apiClient, ApiClientError } from "./client";

const commandApi = new EduGradeApi(apiClient);
export type BusinessCommandSession = Readonly<{ scope: string; generation: number }>;
let session: BusinessCommandSession = { scope: "", generation: 0 };

// 同一账号退出后重登也属于新会话；旧回执查询不能借用后来会话的 Cookie 继续提交。
export function setBusinessCommandScope(tenant: string, actor: string) {
  session = { scope: tenant && actor ? `${tenant}:${actor}` : "", generation: session.generation + 1 };
  if (typeof window !== "undefined") window.dispatchEvent(new Event("business-command-scope-changed"));
}

export function getBusinessCommandSession(): BusinessCommandSession { return session; }

function persistedCommandKey(expected: BusinessCommandSession, operation: string, target: string): string {
  return `business-command:${expected.scope}:${operation}:${target}`;
}

export function hasPersistedBusinessCommand(operation: string, target: string, expected: BusinessCommandSession): boolean {
  assertBusinessCommandSession(expected);
  return localStorage.getItem(persistedCommandKey(expected, operation, target)) !== null;
}

export function isBusinessCommandSessionCurrent(expected: BusinessCommandSession): boolean {
  return Boolean(expected.scope) && expected.scope === session.scope && expected.generation === session.generation;
}

export class BusinessCommandSessionChangedError extends Error {
  constructor() {
    super("登录状态已变化，请在当前账号下重新确认操作结果");
    this.name = "BusinessCommandSessionChangedError";
  }
}

export function assertBusinessCommandSession(expected: BusinessCommandSession): void {
  if (!isBusinessCommandSessionCurrent(expected)) throw new BusinessCommandSessionChangedError();
}

export function captureBusinessCommandSession(tenant?: string, actor?: string): BusinessCommandSession {
  const expected = session;
  assertBusinessCommandSession(expected);
  if (tenant !== undefined && actor !== undefined && expected.scope !== `${tenant}:${actor}`) {
    throw new BusinessCommandSessionChangedError();
  }
  return expected;
}

// 浏览器只持久化不透明的命令 ID，
// 不可变载荷保存在服务端的幂等预留记录中。
export type PersistedBusinessCommand = { id: string };
export type BusinessCommandAttempt = { commandId?: string };
type RecoveryFallback = { payload: unknown };
const active = new Map<string, {
  session: BusinessCommandSession;
  promise: Promise<unknown>;
  commandId?: string;
  attempts: Set<BusinessCommandAttempt>;
}>();

function matchesPersistedBusinessCommand(raw: string | null, commandId: string): boolean {
  try {
    return raw !== null && (JSON.parse(raw) as Partial<PersistedBusinessCommand> | null)?.id === commandId;
  } catch {
    return false;
  }
}

export function loadPersistedBusinessCommand(storage: Storage, key: string, raw: string): { command: PersistedBusinessCommand; fallback?: RecoveryFallback } {
  let parsed: { id?: unknown; payload?: unknown };
  try {
    parsed = JSON.parse(raw) as { id?: unknown; payload?: unknown };
  } catch {
    storage.removeItem(key);
    throw new Error("本地待确认操作记录无效");
  }
  if (typeof parsed.id !== "string" || !parsed.id) {
    storage.removeItem(key);
    throw new Error("本地待确认操作记录无效");
  }
  const command = { id: parsed.id };
  if ("payload" in parsed) {
    // 对旧客户端写入的记录进行一次性迁移：本次恢复只在内存中
    // 保留旧载荷，并立即从磁盘记录中清除它。
    storage.setItem(key, JSON.stringify(command));
    return { command, fallback: { payload: parsed.payload } };
  }
  return { command };
}

export function businessCommandRecoveryError(receipt: BusinessCommandReceipt) {
  if (receipt.status === "processing") {
    return new ApiClientError(409, "operation_in_progress", "原操作仍在处理中，请稍后继续确认");
  }
  if (receipt.status === "unknown") {
    return new ApiClientError(receipt.http_status ?? 409, receipt.error_code ?? "operation_outcome_unknown", "原操作结果暂时无法确认，请保留记录并稍后重试");
  }
  return new ApiClientError(receipt.http_status ?? 400, receipt.error_code ?? "command_rejected", "原操作已被明确拒绝，请修改后重新提交");
}

function readBusinessCommandReceipt(operation: string, commandId: string): Promise<BusinessCommandReceipt> {
  const domain = operation.split(".")[0];
  const path = { commandId };
  switch (domain) {
    case "review": return commandApi.recoverReviewCommand({ path });
    case "score": return commandApi.recoverScoreCommand({ path });
    case "report": return commandApi.recoverReportCommand({ path });
    default:
      // 旧记录可能来自其他版本。没有对应的回执契约时保留命令 ID，不能猜测请求地址或重新提交。
      throw new Error("无法识别原操作类型，已保留待确认记录，请联系管理员核对");
  }
}

// 全局入口先只读回执供用户核对。查看不能顺带重新发送冻结载荷。
export async function inspectPersistedBusinessCommand(operation: string, target: string, expectedSession: BusinessCommandSession) {
  assertBusinessCommandSession(expectedSession);
  const key = persistedCommandKey(expectedSession, operation, target);
  const raw = localStorage.getItem(key);
  if (!raw) throw new Error("待确认操作记录已不存在");
  const { command } = loadPersistedBusinessCommand(localStorage, key, raw);
  const receipt = await readBusinessCommandReceipt(operation, command.id);
  assertBusinessCommandSession(expectedSession);
  if (receipt.command_id !== command.id || (receipt.operation && receipt.operation !== operation) || (receipt.target_id && receipt.target_id !== target)) throw new Error("操作恢复结果不匹配");
  return receipt;
}

// 原始页面和全局待处理命令入口共用这个决策点。
// 过期预留只能通过 POST 冻结的命令 ID 和载荷恢复，
// 由服务端按条件获取该预留。
export async function recoverBusinessCommand<T>(
  operation: string,
  command: PersistedBusinessCommand,
  send: (id: string, original: unknown) => Promise<T>,
  recover: (result: unknown) => T,
  onRejected?: () => void,
  fallback?: RecoveryFallback,
  expectedSession: BusinessCommandSession = captureBusinessCommandSession(),
): Promise<T> {
  assertBusinessCommandSession(expectedSession);
  const receipt = await readBusinessCommandReceipt(operation, command.id);
  assertBusinessCommandSession(expectedSession);
  if (receipt.command_id !== command.id) throw new Error("操作恢复结果不匹配");
  if (receipt.status === "succeeded") return recover(receipt.result);
  const resend = async (payload: unknown) => {
    // 回执查询是异步的；新写请求前和返回后都检查，已发送的旧请求不能被当成本地撤销。
    assertBusinessCommandSession(expectedSession);
    const result = await send(command.id, payload);
    assertBusinessCommandSession(expectedSession);
    return result;
  };
  if (receipt.status === "not_accepted") {
    if (fallback) return resend(fallback.payload);
    onRejected?.();
    throw new ApiClientError(409, "command_not_accepted", "原操作未被服务器接收，请返回业务页面重新提交");
  }
  if (receipt.status === "takeover_ready") {
    if ("payload" in receipt) return resend(receipt.payload);
    if (fallback) return resend(fallback.payload);
    throw new ApiClientError(409, "business_command_payload_missing", "原操作缺少可恢复输入，请联系管理员核对，暂勿重复提交");
  }
  if (receipt.status === "rejected") onRejected?.();
  throw businessCommandRecoveryError(receipt);
}

/** 请求结果明确前以原请求为准。传入 attempt 的调用方在重试时沿用先前命令 ID，即使其他入口已清理本地记录。 */
export function executeBusinessCommand<T>(operation: string, target: string, payload: unknown, send: (id: string, original: unknown) => Promise<T>, recover: (result: unknown) => T, attempt?: BusinessCommandAttempt): Promise<T> {
  return runBusinessCommand(operation, target, payload, send, recover, false, getBusinessCommandSession(), attempt);
}

// 全局恢复入口与原业务页面共用进行中的 Promise，避免同一个命令同时触发两次续发。
export function resumePersistedBusinessCommand<T>(operation: string, target: string, send: (id: string, original: unknown) => Promise<T>, recover: (result: unknown) => T, expectedSession: BusinessCommandSession): Promise<T> {
  return runBusinessCommand(operation, target, undefined, send, recover, true, expectedSession);
}

function runBusinessCommand<T>(operation: string, target: string, payload: unknown, send: (id: string, original: unknown) => Promise<T>, recover: (result: unknown) => T, requirePersisted: boolean, expectedSession: BusinessCommandSession, attempt?: BusinessCommandAttempt): Promise<T> {
  try { assertBusinessCommandSession(expectedSession); } catch (error) { return Promise.reject(error); }
  const key = persistedCommandKey(expectedSession, operation, target);
  const boundId = attempt?.commandId;
  const shared = active.get(key);
  let existing = shared?.session.generation === expectedSession.generation ? shared : undefined;

  let activeKey = key;
  let boundRecord: string | null = null;
  if (boundId !== undefined && existing?.commandId !== boundId) {
    const boundKey = JSON.stringify([key, boundId]);
    const recovering = active.get(boundKey);
    if (recovering?.session.generation === expectedSession.generation) {
      existing = recovering;
    } else {
      let current: string | null;
      try { current = localStorage.getItem(key); } catch (error) { return Promise.reject(error); }
      if (matchesPersistedBusinessCommand(current, boundId)) boundRecord = current;
      // 其他入口可能已经清除或替换了本地记录。原命令仍可查询回执，不能占用新命令的等待槽。
      if (boundRecord === null || existing) activeKey = boundKey;
      existing = undefined;
    }
  }
  if (existing) {
    if (attempt) {
      attempt.commandId = existing.commandId;
      existing.attempts.add(attempt);
    }
    return existing.promise as Promise<T>;
  }

  let commandId: string | undefined;
  const attempts = new Set<BusinessCommandAttempt>(attempt ? [attempt] : []);
  const work = (async () => {
    const raw = boundId === undefined ? localStorage.getItem(key) : boundRecord;
    if (!raw && requirePersisted) throw new Error("待确认操作记录已不存在");
    const loaded = raw ? loadPersistedBusinessCommand(localStorage, key, raw) : undefined;
    const command = loaded?.command ?? { id: boundId ?? crypto.randomUUID() };
    const recovering = Boolean(raw) || boundId !== undefined;
    const initialPayload = recovering ? undefined : { payload: structuredClone(payload) };
    if (!recovering) localStorage.setItem(key, JSON.stringify(command));
    commandId = command.id;
    if (attempt) attempt.commandId = command.id;
    const removeOriginalRecord = () => {
      assertBusinessCommandSession(expectedSession);
      // 同一持久化键可能已经被另一页或后来的操作替换，只能清除本次命令 ID。
      const current = localStorage.getItem(key);
      if (matchesPersistedBusinessCommand(current, command.id)) localStorage.removeItem(key);
    };
    const releaseRejectedCommand = () => {
      removeOriginalRecord();
      // 服务端明确拒绝后才允许调用方在下一次提交时分配新 ID。
      for (const current of attempts) {
        if (current.commandId === command.id) delete current.commandId;
      }
    };
    try {
      let result: T;
      if (recovering) {
        result = await recoverBusinessCommand(operation, command, send, recover, releaseRejectedCommand, loaded?.fallback, expectedSession);
      } else {
        assertBusinessCommandSession(expectedSession);
        result = await send(command.id, initialPayload!.payload);
      }
      assertBusinessCommandSession(expectedSession);
      try { removeOriginalRecord(); } catch { /* 保留已接受的回执，以便恢复。 */ }
      if (typeof window !== "undefined") window.dispatchEvent(new Event("business-command-changed"));
      return result;
    } catch (error) {
      // 身份变更后的结果只保留原记录，不清缓存、不发新请求，也不更新后来会话的恢复入口。
      assertBusinessCommandSession(expectedSession);
      // 输入或修订号被明确拒绝时，可以编辑为新命令；
      // 传输失败、限流或与其他命令冲突时则不能。
      if (error instanceof ApiClientError && (
        error.status === 400
        || error.code === "recent_auth_required"
        || ["review_revision_conflict", "review_task_revision_conflict", "arbitration_revision_conflict"].includes(error.code)
      )) releaseRejectedCommand();
      if (typeof window !== "undefined") window.dispatchEvent(new Event("business-command-changed"));
      throw error;
    }
  })();
  active.set(activeKey, { session: expectedSession, promise: work, commandId, attempts });
  void work.finally(() => { if (active.get(activeKey)?.promise === work) active.delete(activeKey); }).catch(() => undefined);
  return work;
}
