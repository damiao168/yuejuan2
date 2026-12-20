import { invokeNative as invoke, invokeNativeScoped, invokeRawSpoolChunk, type NativeResult, type ScopedArgs, type ScopedCommand } from "./nativeInvoke";
import { sha256ForFile, type CaptureUploadSource } from "../api/captureUploads";
import type { OfflineDraftRecord, OfflineSyncStatus, ScanQualityCheck, SyncQueueItem } from "../types";
import { isTauriRuntime, type DesktopAccountScope } from "./localRuntime";

/**
 * Windows 扫描站的原生存储边界。
 *
 * Tauri 实现负责 SQLite、加密和文件系统路径。浏览器开发模式
 * 不能替代此存储；仍支持开发回退的地方，
 * 调用方必须显式选择该回退路径。
 */
export interface DurableStoreStatus {
  ready: boolean;
  databasePath: string;
  spoolPath: string;
  legacyDataPresent: boolean;
}

export interface SpoolAssetInput {
  file: File;
  examId?: string;
  captureBatchId?: string;
  examName?: string;
  captureBatchName?: string;
  captureBatchCreatedAt?: string;
  submissionId?: string;
  pageNo?: number;
  qualityChecks?: ScanQualityCheck[];
}

export interface DurableSpoolFile {
  filename: string;
  mime: string;
  size: number;
  sha256: string;
  chunkSize: number;
}

export interface SpoolAssetSession {
  localAssetId: string;
  chunkSize: number;
  confirmedOffset: number;
  item?: SyncQueueItem;
}

export function hasDurableDesktopStore() {
  return isTauriRuntime();
}

let activeSessionId: string | null = null;
// 退出命令在绑定队列尾部读取该值，涵盖原生绑定成功但尚未发布到页面的续期租约。
let nativeSessionId: string | null = null;
// 原生绑定按顺序执行，版本号只允许最后一次登录接管当前会话，避免快速切换账号时串用本地数据。
let transitionVersion = 0;
let sessionTransition: Promise<void> = Promise.resolve();

function requireSessionId(): string {
  if (!activeSessionId) throw new Error("请先登录，再访问当前账号的本地耐久数据。");
  return activeSessionId;
}

export function invokeScoped<Name extends ScopedCommand>(command: Name, args: ScopedArgs<Name>, sessionId = requireSessionId()): Promise<NativeResult<Name>> {
  if (activeSessionId !== sessionId) return Promise.reject(new Error("登录账号已切换，本地操作已停止。"));
  return invokeNativeScoped(command, args, sessionId);
}

export async function bindDurableSession(server: string, tenantId: string, actorId: string): Promise<string> {
  if (!isTauriRuntime()) return crypto.randomUUID();
  const version = ++transitionVersion;
  activeSessionId = null;
  let boundSessionId: string | null = null;
  sessionTransition = sessionTransition.catch(() => undefined).then(async () => {
    const sessionId = await invoke("bind_durable_session", { server, tenantId, actorId });
    nativeSessionId = sessionId;
    if (version === transitionVersion) {
      activeSessionId = sessionId;
      boundSessionId = sessionId;
    }
  });
  await sessionTransition;
  if (!boundSessionId) throw new Error("登录账号已切换，本地绑定已停止。");
  return boundSessionId;
}

export async function clearDurableSession(scope?: DesktopAccountScope): Promise<void> {
  if (!isTauriRuntime()) return;
  ++transitionVersion;
  activeSessionId = null;
  sessionTransition = sessionTransition.catch(() => undefined).then(async () => {
    if (scope) await invoke("clear_durable_session", { scope, sessionId: nativeSessionId });
    else await invoke("clear_durable_session");
    nativeSessionId = null;
  });
  await sessionTransition;
}

export interface OfflineAccess extends DesktopAccountScope {
  tenantCode: string;
  username: string;
  displayName: string;
  authorizedAt: string;
  expiresAt: string;
}

export async function authorizeOfflineAccess(access: OfflineAccess, sessionId: string): Promise<OfflineAccess> {
  requireDurableRuntime();
  return invokeScoped("authorize_offline_access", { access }, sessionId);
}
export async function revokeOfflineAccess(scope: DesktopAccountScope, sessionId?: string): Promise<void> {
  requireDurableRuntime();
  if (sessionId) await invokeScoped("revoke_offline_access", { scope }, sessionId);
  else await invoke("revoke_offline_access", { scope, sessionId: null });
}
export async function unlockOfflineAccess(access: OfflineAccess): Promise<{ sessionId: string; access: OfflineAccess }> {
  requireDurableRuntime();
  const version = ++transitionVersion;
  activeSessionId = null;
  let result: { sessionId: string; access: OfflineAccess } | null = null;
  sessionTransition = sessionTransition.catch(() => undefined).then(async () => {
    const [sessionId, stored] = await invoke("unlock_offline_access", { server: access.server, tenantId: access.tenantId, actorId: access.actorId });
    nativeSessionId = sessionId;
    if (version === transitionVersion) { activeSessionId = sessionId; result = { sessionId, access: stored }; }
  });
  await sessionTransition;
  if (!result) throw new Error("账号已切换，本机解锁已停止。");
  return result;
}

export async function claimLegacyDurableStore(expectedSessionId: string): Promise<void> {
  requireDurableRuntime();
  await invokeScoped("claim_legacy_durable_store", {}, expectedSessionId);
}

const LEGACY_UPLOAD_PART_BYTES = 4 * 1024 * 1024;
const NATIVE_UPLOAD_PART_BYTES = 5 * 1024 * 1024;

export async function spoolScanAsset(input: SpoolAssetInput, expectedSessionId?: string): Promise<SyncQueueItem> {
  requireDurableRuntime();
  const sessionId = expectedSessionId ?? requireSessionId();
  const sha256 = await sha256ForFile(input.file);
  const session = await invokeScoped("begin_spool_local_asset", {
    input: {
      filename: input.file.name,
      mime: input.file.type || inferContentType(input.file.name),
      size: input.file.size,
      sha256,
      examId: input.examId,
      captureBatchId: input.captureBatchId,
      examName: input.examName,
      captureBatchName: input.captureBatchName,
      captureBatchCreatedAt: input.captureBatchCreatedAt,
      submissionId: input.submissionId,
      pageNo: input.pageNo,
      qualityChecks: input.qualityChecks
    }
  }, sessionId);
  if (session.item) return session.item;
  let offset = session.confirmedOffset;
  // 续写位置以原生存储已确认的偏移为准；只有完整写入后才把扫描原件加入队列。
  while (offset < input.file.size) {
    // 写片不要跨越两种网关分片的边界，避免续传相邻分片时反复解密同一个密文块。
    const end = Math.min(
      input.file.size,
      offset + session.chunkSize,
      offset + LEGACY_UPLOAD_PART_BYTES - (offset % LEGACY_UPLOAD_PART_BYTES),
      offset + NATIVE_UPLOAD_PART_BYTES - (offset % NATIVE_UPLOAD_PART_BYTES)
    );
    const bytes = await input.file.slice(offset, end).arrayBuffer();
    // 文件切片等待期间可能已经换了账号。会话 ID 放在请求头，正文只传原始字节。
    if (activeSessionId !== sessionId) throw new Error("登录账号已切换，本地操作已停止。");
    offset = await invokeRawSpoolChunk(bytes, {
      "x-edugrade-session-id": sessionId,
      "x-edugrade-local-asset-id": session.localAssetId,
      "x-edugrade-chunk-offset": String(offset)
    });
  }
  return invokeScoped("complete_spool_local_asset", { localAssetId: session.localAssetId }, sessionId);
}

export async function listDurableScanQueue(expectedSessionId?: string): Promise<SyncQueueItem[]> {
  requireDurableRuntime();
  return invokeScoped("list_durable_scan_queue", {}, expectedSessionId);
}

export interface DurableStorageUsage { spoolBytes: number; databaseBytes: number; freeBytes: number | null; assetCount: number }
export interface ArchivedCleanupCandidate { id: string; filename: string; confirmedAt: string; sizeBytes: number }
export async function getDurableStorageUsage(expectedSessionId: string): Promise<DurableStorageUsage> {
  requireDurableRuntime();
  return invokeScoped("durable_storage_usage", {}, expectedSessionId);
}
export async function listArchivedCleanupCandidates(retainDays: number, expectedSessionId: string): Promise<ArchivedCleanupCandidate[]> {
  requireDurableRuntime();
  return invokeScoped("list_archived_cleanup_candidates", { retainDays }, expectedSessionId);
}
export async function cleanupArchivedOriginals(retainDays: number, ids: string[], expectedSessionId: string): Promise<{ removed: number; failures: string[] }> {
  requireDurableRuntime();
  return invokeScoped("cleanup_archived_originals", { retainDays, ids }, expectedSessionId);
}

export async function persistDurableScanQueueItem(item: SyncQueueItem, expectedSessionId?: string): Promise<void> {
  requireDurableRuntime();
  await invokeScoped("persist_durable_scan_queue_item", { item: withoutPreview(item) }, expectedSessionId);
}

export async function archiveDurableScanQueueItems(ids: string[], expectedSessionId?: string): Promise<void> {
  requireDurableRuntime();
  await invokeScoped("archive_durable_scan_queue_items", { ids }, expectedSessionId);
}
export async function removeUnstartedScanQueueItem(id: string, sessionId: string): Promise<void> {
  requireDurableRuntime();
  await invokeScoped("remove_unstarted_scan_queue_item", { id }, sessionId);
}

export async function loadDurableSpoolFile(localAssetId: string, expectedSessionId?: string): Promise<CaptureUploadSource> {
  requireDurableRuntime();
  const sessionId = expectedSessionId ?? requireSessionId();
  const stored = await invokeScoped("read_durable_local_asset", { localAssetId }, sessionId);
  return {
    name: stored.filename,
    type: stored.mime,
    size: stored.size,
    sha256: stored.sha256,
    async slice(start: number, end: number) {
      if (start < 0 || end < start || end > stored.size) throw new Error("本地扫描原件读取范围无效");
      const parts: BlobPart[] = [];
      let offset = start;
      while (offset < end) {
        const length = Math.min(stored.chunkSize, end - offset);
        const bytes = await invokeScoped("read_durable_local_asset_chunk", { localAssetId, offset, length }, sessionId);
        if (!(bytes instanceof ArrayBuffer) || bytes.byteLength !== length) throw new Error("本地扫描原件分块不完整");
        parts.push(bytes);
        offset += bytes.byteLength;
      }
      return new Blob(parts, { type: stored.mime });
    }
  };
}

export async function saveDurableDraft(record: OfflineDraftRecord, expectedSessionId?: string): Promise<void> {
  requireDurableRuntime();
  await invokeScoped("save_durable_draft", { record }, expectedSessionId);
}

export async function listDurableDraftEnvelopes(expectedSessionId?: string): Promise<DurableDraftEnvelope[]> {
  requireDurableRuntime();
  return invokeScoped("list_durable_drafts", {}, expectedSessionId);
}

export async function loadDurableDraft(taskId: string, expectedSessionId?: string): Promise<OfflineDraftRecord | null> {
  requireDurableRuntime();
  return invokeScoped("load_durable_draft", { taskId }, expectedSessionId);
}

export async function updateDurableDraftStatus(taskId: string, patch: { syncStatus: OfflineSyncStatus; syncMessage?: string }, expectedSessionId?: string): Promise<void> {
  requireDurableRuntime();
  await invokeScoped("update_durable_draft_status", { taskId, syncStatus: patch.syncStatus, syncMessage: patch.syncMessage }, expectedSessionId);
}

export async function purgeExpiredDurableDrafts(now = new Date(), expectedSessionId?: string): Promise<number> {
  requireDurableRuntime();
  return invokeScoped("purge_expired_durable_drafts", { now: now.toISOString() }, expectedSessionId);
}

export interface DurableDraftEnvelope {
  taskId: string;
  anonymousCode: string;
  savedAt: string;
  expiresAt: string;
  syncStatus: OfflineSyncStatus;
  syncMessage?: string;
}

function withoutPreview(item: SyncQueueItem): SyncQueueItem {
  // Blob 预览地址只在当前 WebView 有效，不能作为重启后可恢复的数据保存。
  const { previewUrl: _previewUrl, ...stored } = item;
  return stored;
}

function requireDurableRuntime() {
  if (!isTauriRuntime()) {
    throw new Error("耐久扫描存储仅在 Windows 桌面客户端可用；浏览器开发模式不能作为生产扫描队列。");
  }
}

function inferContentType(filename: string) {
  const extension = filename.slice(filename.lastIndexOf(".")).toLowerCase();
  if (extension === ".pdf") return "application/pdf";
  if (extension === ".png") return "image/png";
  if (extension === ".jpg" || extension === ".jpeg") return "image/jpeg";
  if (extension === ".tif" || extension === ".tiff") return "image/tiff";
  return "application/octet-stream";
}
