import type { OfflineDraftRecord, OfflineSyncStatus } from "../types";
import { MAX_OFFLINE_DRAFT_BYTES } from "./offlineAnswerMaterial";
import {
  hasDurableDesktopStore,
  listDurableDraftEnvelopes,
  loadDurableDraft,
  purgeExpiredDurableDrafts,
  saveDurableDraft,
  updateDurableDraftStatus
} from "./durableStore";
import { draftRequest, withBrowserDraftStores, type EncryptedDraftPayload } from "./offlineDraftDatabase";

const encoder = new TextEncoder();
const decoder = new TextDecoder();

export interface OfflineDraftEnvelope {
  taskId: string;
  anonymousCode: string;
  savedAt: string;
  expiresAt: string;
  syncStatus: OfflineSyncStatus;
  syncMessage?: string;
}

/** 加载持久化的 Tauri 元数据，或显式启用的加密浏览器开发回退数据。 */
export async function listOfflineDraftEnvelopes(expectedSessionId?: string): Promise<OfflineDraftEnvelope[]> {
  if (hasDurableDesktopStore()) {
    return listDurableDraftEnvelopes(expectedSessionId);
  }
  // 列表只读元数据。大体积加密正文在选中草稿或核对过期记录时才读取。
  const items = await withBrowserDraftStores("readonly", (envelopes) => draftRequest<OfflineDraftEnvelope[]>(envelopes.getAll()));
  return items.sort((left, right) => (Date.parse(right.savedAt) || 0) - (Date.parse(left.savedAt) || 0));
}

export async function saveOfflineDraft(record: OfflineDraftRecord, passphrase?: string, expectedSessionId?: string) {
  // 与原生密文正文的 4 MiB 限制一致；浏览器回退也不得在原件扩容后静默截断或丢弃已有材料。
  if (encoder.encode(JSON.stringify(record)).byteLength > MAX_OFFLINE_DRAFT_BYTES) throw new Error("草稿与完整答卷材料超过本机加密保存的 4 MB 上限，请联网提交或减少评语后重试。");
  if (hasDurableDesktopStore()) {
    await saveDurableDraft(record, expectedSessionId);
    return;
  }
  requireBrowserPassphrase(passphrase);
  const encrypted = await encryptJson(record, passphrase);
  const next: OfflineDraftEnvelope = {
    taskId: record.taskId,
    anonymousCode: record.anonymousCode,
    savedAt: record.savedAt,
    expiresAt: record.expiresAt,
    syncStatus: record.syncStatus,
    syncMessage: record.syncMessage
  };
  // 正文和列表元数据一起提交。配额不足时保留此前草稿和未确认命令。
  await withBrowserDraftStores("readwrite", async (envelopes, bodies) => {
    await draftRequest(envelopes.put(next));
    await draftRequest(bodies.put(encrypted, next.taskId));
  });
}

export async function loadOfflineDraft(taskId: string, passphrase?: string, expectedSessionId?: string) {
  if (hasDurableDesktopStore()) {
    return loadDurableDraft(taskId, expectedSessionId);
  }
  requireBrowserPassphrase(passphrase);
  const payload = await withBrowserDraftStores("readonly", (_envelopes, bodies) => draftRequest<EncryptedDraftPayload | undefined>(bodies.get(taskId)));
  return payload ? decryptJson<OfflineDraftRecord>(payload, passphrase) : null;
}

export async function updateOfflineDraftStatus(taskId: string, patch: { syncStatus: OfflineSyncStatus; syncMessage?: string }, expectedSessionId?: string) {
  // 同步状态单独保存在外层元数据中；这里不重写加密正文，读取时不能只相信正文里的旧状态。
  if (hasDurableDesktopStore()) {
    await updateDurableDraftStatus(taskId, patch, expectedSessionId);
    return;
  }
  await withBrowserDraftStores("readwrite", async (envelopes) => {
    const item = await draftRequest<OfflineDraftEnvelope | undefined>(envelopes.get(taskId));
    if (item) await draftRequest(envelopes.put({ ...item, syncStatus: patch.syncStatus, syncMessage: patch.syncMessage, savedAt: new Date().toISOString() }));
  });
}

export async function purgeExpiredOfflineDrafts(now = new Date(), expectedSessionId?: string, passphrase?: string) {
  if (hasDurableDesktopStore()) {
    return purgeExpiredDurableDrafts(now, expectedSessionId);
  }
  const items = await listOfflineDraftEnvelopes();
  const removable: { item: OfflineDraftEnvelope; salt: string; iv: string }[] = [];
  // 评分响应可能丢失；保留期到了也不能删除尚未确认的命令 ID 和原载荷。
  // 先完成全部候选的解密检查，密钥错误或密文损坏时不执行部分清理。
  for (const item of items) {
    if (!(Date.parse(item.expiresAt) <= now.getTime())) continue;
    const [current, payload] = await withBrowserDraftStores("readonly", (envelopes, bodies) => Promise.all([
      draftRequest<OfflineDraftEnvelope | undefined>(envelopes.get(item.taskId)),
      draftRequest<EncryptedDraftPayload | undefined>(bodies.get(item.taskId))
    ]));
    if (JSON.stringify(current) !== JSON.stringify(item)) continue;
    requireBrowserPassphrase(passphrase);
    if (!payload) throw new Error("过期草稿缺少加密正文，已停止清理并保留本地记录。");
    const record = await decryptJson<OfflineDraftRecord>(payload, passphrase);
    if (!record || typeof record !== "object" || Array.isArray(record)) {
      throw new Error("过期草稿正文无法识别，已停止清理并保留本地记录。");
    }
    // 外层状态是最新持久化的服务端确认结果，正文可能仍是网络发送前的 syncing。
    // 普通未提交草稿可能是教师唯一的评分副本；自动清理只删除服务端已确认的已同步记录。
    if (item.syncStatus !== "synced") continue;
    removable.push({ item, salt: payload.salt, iv: payload.iv });
  }
  if (!removable.length) return 0;
  // 每次保存生成新的 salt 和 iv。清理时按条读取正文，只删除仍为原加密版本且回执未变的记录。
  return withBrowserDraftStores("readwrite", async (envelopes, bodies) => {
    let removed = 0;
    for (const { item, salt, iv } of removable) {
      const [current, payload] = await Promise.all([
        draftRequest<OfflineDraftEnvelope | undefined>(envelopes.get(item.taskId)),
        draftRequest<EncryptedDraftPayload | undefined>(bodies.get(item.taskId))
      ]);
      if (payload?.salt !== salt || payload.iv !== iv || JSON.stringify(current) !== JSON.stringify(item)) continue;
      await Promise.all([draftRequest(envelopes.delete(item.taskId)), draftRequest(bodies.delete(item.taskId))]);
      removed += 1;
    }
    return removed;
  });
}

function requireBrowserPassphrase(passphrase: string | undefined): asserts passphrase is string {
  if (!passphrase || passphrase.trim().length < 8) {
    throw new Error("浏览器开发模式需要至少 8 位离线密钥；生产桌面端使用 Windows 受保护主密钥。");
  }
}

async function encryptJson(value: unknown, passphrase: string): Promise<EncryptedDraftPayload> {
  const salt = crypto.getRandomValues(new Uint8Array(16));
  const iv = crypto.getRandomValues(new Uint8Array(12));
  const key = await deriveKey(passphrase, salt);
  const plaintext = encoder.encode(JSON.stringify(value));
  const encrypted = await crypto.subtle.encrypt({ name: "AES-GCM", iv: toArrayBuffer(iv) }, key, plaintext);
  return {
    version: 1,
    salt: base64(salt),
    iv: base64(iv),
    data: base64(new Uint8Array(encrypted))
  };
}

async function decryptJson<T>(payload: EncryptedDraftPayload, passphrase: string): Promise<T> {
  const salt = fromBase64(payload.salt);
  const iv = fromBase64(payload.iv);
  const data = fromBase64(payload.data);
  const key = await deriveKey(passphrase, salt);
  const decrypted = await crypto.subtle.decrypt({ name: "AES-GCM", iv: toArrayBuffer(iv) }, key, toArrayBuffer(data));
  return JSON.parse(decoder.decode(decrypted)) as T;
}

async function deriveKey(passphrase: string, salt: Uint8Array) {
  // 解密旧草稿也使用这些参数；修改迭代次数或算法时，需要同时设计旧版本的读取方式。
  const material = await crypto.subtle.importKey("raw", encoder.encode(passphrase), "PBKDF2", false, ["deriveKey"]);
  return crypto.subtle.deriveKey(
    {
      name: "PBKDF2",
      salt: toArrayBuffer(salt),
      iterations: 120000,
      hash: "SHA-256"
    },
    material,
    { name: "AES-GCM", length: 256 },
    false,
    ["encrypt", "decrypt"]
  );
}

function base64(bytes: Uint8Array) {
  let binary = "";
  for (const byte of bytes) {
    binary += String.fromCodePoint(byte);
  }
  return window.btoa(binary);
}

function fromBase64(value: string) {
  const binary = window.atob(value);
  const bytes = new Uint8Array(binary.length);
  // atob 返回的每个字符都是 0..255 的单字节值，不涉及 UTF-16 代理对；旧加密载荷保持兼容。
  for (let index = 0; index < binary.length; index += 1) {
    bytes[index] = binary.codePointAt(index) ?? 0;
  }
  return bytes;
}

function toArrayBuffer(bytes: Uint8Array) {
  const buffer = new ArrayBuffer(bytes.byteLength);
  new Uint8Array(buffer).set(bytes);
  return buffer;
}
