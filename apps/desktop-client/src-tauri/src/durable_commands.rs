//! 本地持久数据的 Tauri 命令边界。
//! 账号数据命令在同一会话锁内核对身份并执行读写；离线授权的有效期与解锁交给 offline_access。

use crate::durable_store;
use tauri::{
    http::HeaderMap,
    ipc::{InvokeBody, Request, Response},
    AppHandle,
};

const SPOOL_SESSION_HEADER: &str = "x-edugrade-session-id";
const SPOOL_ASSET_HEADER: &str = "x-edugrade-local-asset-id";
const SPOOL_OFFSET_HEADER: &str = "x-edugrade-chunk-offset";

#[tauri::command]
pub(crate) fn claim_legacy_durable_store(app: AppHandle, session_id: String) -> Result<(), String> {
    durable_store::paths::with_exclusive_session(&session_id, || {
        durable_store::claim_legacy_store(app)
    })
}

#[tauri::command]
pub(crate) fn bind_durable_session(
    server: String,
    tenant_id: String,
    actor_id: String,
) -> Result<String, String> {
    durable_store::bind_session(&server, &tenant_id, &actor_id)
}

#[tauri::command]
pub(crate) fn clear_durable_session(
    app: AppHandle,
    scope: Option<crate::desktop_accounts::DesktopAccountScope>,
    session_id: Option<String>,
) -> Result<(), String> {
    match scope {
        Some(scope) => durable_store::offline_access::clear_for_logout(app, scope, session_id),
        None => durable_store::clear_session(),
    }
}

#[tauri::command]
pub(crate) fn remove_unstarted_scan_queue_item(
    app: AppHandle,
    session_id: String,
    id: String,
) -> Result<(), String> {
    durable_store::with_session(&session_id, || {
        durable_store::remove_unstarted_scan_queue_item(app, id)
    })
}

#[tauri::command]
pub(crate) fn durable_storage_usage(
    app: AppHandle,
    session_id: String,
) -> Result<durable_store::storage::StorageUsage, String> {
    durable_store::with_session(&session_id, || durable_store::storage::storage_usage(app))
}

#[tauri::command]
pub(crate) fn list_archived_cleanup_candidates(
    app: AppHandle,
    session_id: String,
    retain_days: i64,
) -> Result<Vec<durable_store::storage::CleanupCandidate>, String> {
    durable_store::with_session(&session_id, || {
        durable_store::storage::cleanup_candidates(app, retain_days)
    })
}

#[tauri::command(async)]
pub(crate) fn cleanup_archived_originals(
    app: AppHandle,
    session_id: String,
    retain_days: i64,
    ids: Vec<String>,
) -> Result<durable_store::storage::CleanupResult, String> {
    durable_store::with_session(&session_id, || {
        durable_store::storage::cleanup_archived(app, retain_days, ids)
    })
}

#[tauri::command]
pub(crate) fn authorize_offline_access(
    app: AppHandle,
    session_id: String,
    access: durable_store::offline_access::OfflineAccess,
) -> Result<durable_store::offline_access::OfflineAccess, String> {
    durable_store::offline_access::authorize(app, &session_id, access)
}
#[tauri::command]
pub(crate) fn unlock_offline_access(
    app: AppHandle,
    server: String,
    tenant_id: String,
    actor_id: String,
) -> Result<(String, durable_store::offline_access::OfflineAccess), String> {
    durable_store::offline_access::unlock(
        app,
        crate::desktop_accounts::DesktopAccountScope {
            server,
            tenant_id,
            actor_id,
        },
    )
}
#[tauri::command]
pub(crate) fn revoke_offline_access(
    app: AppHandle,
    scope: crate::desktop_accounts::DesktopAccountScope,
    session_id: Option<String>,
) -> Result<(), String> {
    durable_store::offline_access::revoke(app, scope, session_id)
}

#[tauri::command]
pub(crate) fn begin_spool_local_asset(
    app: AppHandle,
    session_id: String,
    input: durable_store::SpoolAssetInput,
) -> Result<durable_store::SpoolAssetSession, String> {
    // 本地数据命令统一在同一会话锁内完成身份核对和读写；新增命令也需保持这个边界。
    durable_store::with_session(&session_id, || {
        durable_store::begin_spool_local_asset(app, input)
    })
}

#[tauri::command(async)]
pub(crate) fn write_spool_local_asset_chunk(
    app: AppHandle,
    request: Request<'_>,
) -> Result<i64, String> {
    let chunk = parse_spool_chunk(request.body(), request.headers())?;
    durable_store::with_session(chunk.session_id, || {
        durable_store::write_spool_local_asset_chunk(
            app,
            chunk.local_asset_id,
            chunk.offset,
            chunk.bytes,
        )
    })
}

struct SpoolChunk<'a> {
    session_id: &'a str,
    local_asset_id: &'a str,
    offset: i64,
    bytes: &'a [u8],
}

fn parse_spool_chunk<'a>(
    body: &'a InvokeBody,
    headers: &'a HeaderMap,
) -> Result<SpoolChunk<'a>, String> {
    // 请求头只承载原生签发的会话 ID、原件 ID 和字节偏移，正文直接交给原有分块校验。
    let InvokeBody::Raw(bytes) = body else {
        return Err("local spool chunk requires binary IPC".into());
    };
    // 两个 ID 采用原生签发的 36 字节 UUID；偏移最多接受 i64 的十进制位数。
    let session_id = spool_header(headers, SPOOL_SESSION_HEADER, 36)?;
    let local_asset_id = spool_header(headers, SPOOL_ASSET_HEADER, 36)?;
    if [session_id, local_asset_id]
        .iter()
        .any(|id| id.len() != 36 || uuid::Uuid::parse_str(id).is_err())
    {
        return Err("local spool chunk identifiers are invalid".into());
    }
    let offset = spool_header(headers, SPOOL_OFFSET_HEADER, 19)?;
    if !offset.bytes().all(|byte| byte.is_ascii_digit()) {
        return Err("local spool chunk offset is invalid".into());
    }
    let offset = offset
        .parse()
        .map_err(|_| "local spool chunk offset is invalid")?;
    Ok(SpoolChunk {
        session_id,
        local_asset_id,
        offset,
        bytes,
    })
}

fn spool_header<'a>(headers: &'a HeaderMap, name: &str, max_len: usize) -> Result<&'a str, String> {
    let mut values = headers.get_all(name).iter();
    let value = values.next().and_then(|header| header.to_str().ok());
    value
        .filter(|value| !value.is_empty() && value.len() <= max_len && values.next().is_none())
        .ok_or_else(|| format!("local spool chunk header {name} is invalid"))
}

#[tauri::command(async)]
pub(crate) fn complete_spool_local_asset(
    app: AppHandle,
    session_id: String,
    local_asset_id: String,
) -> Result<durable_store::DurableQueueItem, String> {
    durable_store::with_session(&session_id, || {
        durable_store::complete_spool_local_asset(app, local_asset_id)
    })
}

#[tauri::command]
pub(crate) fn list_durable_scan_queue(
    app: AppHandle,
    session_id: String,
) -> Result<Vec<durable_store::DurableQueueItem>, String> {
    durable_store::with_session(&session_id, || durable_store::list_durable_scan_queue(app))
}

#[tauri::command]
pub(crate) fn persist_durable_scan_queue_item(
    app: AppHandle,
    session_id: String,
    item: durable_store::DurableQueueItem,
) -> Result<(), String> {
    durable_store::with_session(&session_id, || {
        durable_store::persist_durable_scan_queue_item(app, item)
    })
}

#[tauri::command]
pub(crate) fn archive_durable_scan_queue_items(
    app: AppHandle,
    session_id: String,
    ids: Vec<String>,
) -> Result<(), String> {
    durable_store::with_session(&session_id, || {
        durable_store::archive_durable_scan_queue_items(app, ids)
    })
}

#[tauri::command]
pub(crate) fn read_durable_local_asset(
    app: AppHandle,
    session_id: String,
    local_asset_id: String,
) -> Result<durable_store::DurableSpoolFile, String> {
    durable_store::with_session(&session_id, || {
        durable_store::read_durable_local_asset(app, local_asset_id)
    })
}

#[tauri::command(async)]
pub(crate) fn read_durable_local_asset_chunk(
    app: AppHandle,
    session_id: String,
    local_asset_id: String,
    offset: i64,
    length: usize,
) -> Result<Response, String> {
    durable_store::with_session(&session_id, || {
        durable_store::read_durable_local_asset_chunk(app, local_asset_id, offset, length)
            .map(Response::new)
    })
}

#[tauri::command]
pub(crate) fn save_durable_draft(
    app: AppHandle,
    session_id: String,
    record: serde_json::Value,
) -> Result<(), String> {
    durable_store::with_session(&session_id, || {
        durable_store::save_durable_draft(app, record)
    })
}

#[tauri::command]
pub(crate) fn list_durable_drafts(
    app: AppHandle,
    session_id: String,
) -> Result<Vec<durable_store::OfflineDraftEnvelope>, String> {
    durable_store::with_session(&session_id, || durable_store::list_durable_drafts(app))
}

#[tauri::command]
pub(crate) fn load_durable_draft(
    app: AppHandle,
    session_id: String,
    task_id: String,
) -> Result<Option<serde_json::Value>, String> {
    durable_store::with_session(&session_id, || {
        durable_store::load_durable_draft(app, task_id)
    })
}

#[tauri::command]
pub(crate) fn update_durable_draft_status(
    app: AppHandle,
    session_id: String,
    task_id: String,
    sync_status: String,
    sync_message: Option<String>,
) -> Result<(), String> {
    durable_store::with_session(&session_id, || {
        durable_store::update_durable_draft_status(app, task_id, sync_status, sync_message)
    })
}

#[tauri::command]
pub(crate) fn purge_expired_durable_drafts(
    app: AppHandle,
    session_id: String,
    now: String,
) -> Result<usize, String> {
    durable_store::with_session(&session_id, || {
        durable_store::purge_expired_durable_drafts(app, now)
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use tauri::http::HeaderValue;

    const SESSION_ID: &str = "912a3e30-f26b-4f50-8090-0641766f7043";
    const ASSET_ID: &str = "1abf8a09-a130-4ea6-8f3b-2dd2c467660a";

    fn spool_headers(offset: &'static str) -> HeaderMap {
        let mut headers = HeaderMap::new();
        headers.insert(SPOOL_SESSION_HEADER, HeaderValue::from_static(SESSION_ID));
        headers.insert(SPOOL_ASSET_HEADER, HeaderValue::from_static(ASSET_ID));
        headers.insert(SPOOL_OFFSET_HEADER, HeaderValue::from_static(offset));
        headers
    }

    #[test]
    fn spool_chunk_borrows_raw_bytes_and_parses_request_headers() {
        let body = InvokeBody::Raw(vec![0, 128, 255]);
        let headers = spool_headers("1048576");
        let chunk = parse_spool_chunk(&body, &headers).unwrap();
        assert_eq!(chunk.session_id, SESSION_ID);
        assert_eq!(chunk.local_asset_id, ASSET_ID);
        assert_eq!(chunk.offset, 1_048_576);
        assert_eq!(chunk.bytes, &[0, 128, 255]);
    }

    #[test]
    fn spool_chunk_rejects_json_and_unbounded_or_ambiguous_headers() {
        let body = InvokeBody::Raw(vec![0]);
        let mut headers = spool_headers("0");
        assert!(parse_spool_chunk(&InvokeBody::Json(serde_json::json!([0])), &headers).is_err());
        headers.remove(SPOOL_SESSION_HEADER);
        assert!(parse_spool_chunk(&body, &headers).is_err());
        let mut headers = spool_headers("0");
        headers.append(SPOOL_SESSION_HEADER, HeaderValue::from_static(SESSION_ID));
        assert!(parse_spool_chunk(&body, &headers).is_err());
        let mut headers = spool_headers("0");
        headers.insert(SPOOL_ASSET_HEADER, HeaderValue::from_static("invalid"));
        assert!(parse_spool_chunk(&body, &headers).is_err());
        for offset in ["-1", "1e3", "9223372036854775808", "00000000000000000000"] {
            assert!(parse_spool_chunk(&body, &spool_headers(offset)).is_err());
        }
    }
}
