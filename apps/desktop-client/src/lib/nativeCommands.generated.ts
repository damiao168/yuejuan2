// 由 Rust 命令签名生成。更新方式见桌面客户端 README。
import type { CapabilityProbe, LocalLogEntry, OfflineDraftRecord, RuntimeDiagnostics, SyncQueueItem } from "../types";
import type { ArchivedCleanupCandidate, DurableDraftEnvelope, DurableSpoolFile, DurableStorageUsage, OfflineAccess, SpoolAssetInput, SpoolAssetSession } from "./durableStore";
import type { DesktopAccountScope, RememberedDesktopAccount, StoredDesktopCredentials } from "./localRuntime";
import type { SaveScannerProfileInput, ScannerDevice, ScannerIntegrationStatus, ScannerPreflightRequest, ScannerPreflightResult, ScannerProfile } from "./scannerProfile";

type SpoolMetadata = Omit<SpoolAssetInput, "file"> & { filename: string; mime: string; size: number; sha256: string };

export interface NativeCommands {
  append_local_log: { args: { entry: LocalLogEntry }; result: void };
  archive_durable_scan_queue_items: { args: { sessionId: string; ids: Array<string> }; result: void };
  authorize_offline_access: { args: { sessionId: string; access: OfflineAccess }; result: OfflineAccess };
  begin_spool_local_asset: { args: { sessionId: string; input: SpoolMetadata }; result: SpoolAssetSession };
  bind_durable_session: { args: { server: string; tenantId: string; actorId: string }; result: string };
  capability_statuses: { args: { sessionId?: string | null }; result: Array<CapabilityProbe> };
  claim_legacy_durable_store: { args: { sessionId: string }; result: void };
  cleanup_archived_originals: { args: { sessionId: string; retainDays: number; ids: Array<string> }; result: { removed: number; failures: string[] } };
  clear_durable_session: { args: { scope?: DesktopAccountScope | null; sessionId?: string | null }; result: void };
  clear_local_logs: { args: Record<string, never>; result: void };
  complete_spool_local_asset: { args: { sessionId: string; localAssetId: string }; result: SyncQueueItem };
  delete_desktop_credentials: { args: { account: DesktopAccountScope | { id: string }; sessionId?: string | null; verifiedCredentials?: StoredDesktopCredentials | null }; result: void };
  delete_scanner_profile: { args: { sessionId: string; profileId: string }; result: void };
  durable_storage_usage: { args: { sessionId: string }; result: DurableStorageUsage };
  list_archived_cleanup_candidates: { args: { sessionId: string; retainDays: number }; result: Array<ArchivedCleanupCandidate> };
  list_desktop_accounts: { args: Record<string, never>; result: Array<RememberedDesktopAccount> };
  list_durable_drafts: { args: { sessionId: string }; result: Array<DurableDraftEnvelope> };
  list_durable_scan_queue: { args: { sessionId: string }; result: Array<SyncQueueItem> };
  list_scanner_devices: { args: Record<string, never>; result: Array<ScannerDevice> };
  list_scanner_profiles: { args: { sessionId: string }; result: Array<ScannerProfile> };
  load_desktop_credentials: { args: { id: string }; result: StoredDesktopCredentials | null };
  load_durable_draft: { args: { sessionId: string; taskId: string }; result: OfflineDraftRecord | null };
  persist_durable_scan_queue_item: { args: { sessionId: string; item: SyncQueueItem }; result: void };
  purge_expired_durable_drafts: { args: { sessionId: string; now: string }; result: number };
  read_durable_local_asset: { args: { sessionId: string; localAssetId: string }; result: DurableSpoolFile };
  read_durable_local_asset_chunk: { args: { sessionId: string; localAssetId: string; offset: number; length: number }; result: ArrayBuffer };
  remove_unstarted_scan_queue_item: { args: { sessionId: string; id: string }; result: void };
  revoke_offline_access: { args: { scope: DesktopAccountScope; sessionId?: string | null }; result: void };
  run_scanner_preflight: { args: { sessionId: string; request: ScannerPreflightRequest }; result: ScannerPreflightResult };
  runtime_diagnostics: { args: Record<string, never>; result: RuntimeDiagnostics };
  save_desktop_credentials: { args: { credentials: StoredDesktopCredentials; scope: DesktopAccountScope; sessionId: string; migrateLegacy: boolean }; result: void };
  save_durable_draft: { args: { sessionId: string; record: OfflineDraftRecord }; result: void };
  save_scanner_profile: { args: { sessionId: string; input: SaveScannerProfileInput }; result: ScannerProfile };
  scanner_integration_status: { args: Record<string, never>; result: ScannerIntegrationStatus };
  unlock_offline_access: { args: { server: string; tenantId: string; actorId: string }; result: [string, OfflineAccess] };
  update_durable_draft_status: { args: { sessionId: string; taskId: string; syncStatus: string; syncMessage?: string | null }; result: void };
  write_spool_local_asset_chunk: { args: ArrayBuffer; result: number; headers: SpoolChunkHeaders };
}

export interface SpoolChunkHeaders {
  "x-edugrade-chunk-offset": string;
  "x-edugrade-local-asset-id": string;
  "x-edugrade-session-id": string;
}
