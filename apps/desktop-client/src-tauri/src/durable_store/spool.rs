use rusqlite::{params, Connection, OptionalExtension};
use sha2::{Digest, Sha256};
use std::{
    fs,
    path::{Path, PathBuf},
};
use tauri::AppHandle;
use uuid::Uuid;

use super::{
    connection::{now_rfc3339, sql_error, with_database, SessionStore},
    crypto::{decrypt_bytes, decrypt_json, encrypt_bytes, encrypt_json, sha256_hex},
    paths::{
        ensure_controlled_path, reject_symbolic_path, spool_path, with_store,
        write_new_private_file,
    },
    queue::{existing_queue_item_for_import, read_queue_item},
    types::{DurableQueueItem, DurableSpoolFile, SpoolAssetInput, SpoolAssetSession},
};

const MAX_SPOOL_ASSET_BYTES: usize = 110 * 1024 * 1024;
// 写片上限从本地会话返回。读取以已确认的字节范围为准，兼容旧版的 1 MiB 密文块。
const MAX_WRITE_CHUNK_BYTES: usize = 4 * 1024 * 1024;
// 网关原生分片为 5 MiB。恢复上传时一次 IPC 读取可覆盖一个完整的服务端分片。
const MAX_READ_CHUNK_BYTES: usize = 5 * 1024 * 1024;
pub(crate) const CHUNKED_FILE_NONCE: &str = "chunked-aes-gcm-v1";

pub fn begin_spool_local_asset(
    app: AppHandle,
    input: SpoolAssetInput,
) -> Result<SpoolAssetSession, String> {
    validate_spool_input(&input)?;
    with_database(&app, |root, key, conn| {
        begin_spool_local_asset_at(root, key, conn, input)
    })
}

fn begin_spool_local_asset_at(
    root: &Path,
    key: &[u8; 32],
    conn: &Connection,
    input: SpoolAssetInput,
) -> Result<SpoolAssetSession, String> {
    // 同一文件只有在业务归属和页码也相同时才复用，不能只按摘要合并不同答卷。
    let idempotency_key = format!(
        "scan-upload-v1:{}:{}:{}:{}:{}",
        input.sha256,
        input.exam_id.as_deref().unwrap_or(""),
        input.capture_batch_id.as_deref().unwrap_or(""),
        input.submission_id.as_deref().unwrap_or(""),
        input.page_no.unwrap_or_default()
    );
    if let Some(existing_id) = conn
        .query_row(
            "SELECT entity_id FROM sync_event WHERE operation = 'scan_upload' AND idempotency_key = ?1",
            params![idempotency_key],
            |row| row.get::<_, String>(0),
        )
        .optional()
        .map_err(sql_error)?
    {
        return Ok(SpoolAssetSession {
            local_asset_id: existing_id.clone(),
            chunk_size: MAX_WRITE_CHUNK_BYTES,
            confirmed_offset: input.size,
            item: Some(existing_queue_item_for_import(conn, key, &existing_id)?),
        });
    }

    if let Some((existing_id, received_size)) = conn
        .query_row(
            "SELECT local_asset_id, received_size FROM local_asset_ingest WHERE idempotency_key = ?1",
            params![idempotency_key],
            |row| Ok((row.get::<_, String>(0)?, row.get::<_, i64>(1)?)),
        )
        .optional()
        .map_err(sql_error)?
    {
        return Ok(SpoolAssetSession {
            local_asset_id: existing_id,
            chunk_size: MAX_WRITE_CHUNK_BYTES,
            confirmed_offset: received_size,
            item: None,
        });
    }

    let id = Uuid::new_v4().to_string();
    let file_path = spool_path(root).join(&id);
    fs::create_dir(&file_path).map_err(|error| error.to_string())?;
    reject_symbolic_path(&file_path)?;
    let file_path_text = file_path.to_string_lossy().into_owned();
    let now = now_rfc3339();
    let item = DurableQueueItem {
        id: id.clone(),
        title: input.filename.clone(),
        kind: "scan_upload".to_string(),
        status: "pending".to_string(),
        progress: 0,
        detail: "已安全写入本地扫描队列，等待上传".to_string(),
        updated_at: now.clone(),
        exam_id: input.exam_id,
        exam_name: input.exam_name,
        capture_batch_id: input.capture_batch_id,
        capture_batch_name: input.capture_batch_name,
        capture_batch_created_at: input.capture_batch_created_at,
        submission_id: input.submission_id,
        page_no: input.page_no,
        file_name: Some(input.filename),
        file_size: Some(input.size),
        content_type: Some(input.mime.clone()),
        file_asset_id: None,
        server_status: None,
        requires_reselect: Some(false),
        quality_checks: input.quality_checks,
        local_asset_id: Some(id.clone()),
        idempotency_key: Some(idempotency_key.clone()),
        retry_count: Some(0),
        confirmed_offset: Some(0),
        remote_upload_id: None,
    };
    let (payload_ciphertext, payload_nonce) = encrypt_json(key, &item)?;
    let transaction = conn.unchecked_transaction().map_err(sql_error)?;
    transaction
        .execute(
            "INSERT INTO local_asset (id, sha256, size_bytes, mime, local_path, file_nonce, state, created_at, updated_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'ingesting', ?7, ?7)",
            params![
                id,
                input.sha256,
                input.size,
                input.mime,
                file_path_text,
                CHUNKED_FILE_NONCE,
                now,
            ],
        )
        .map_err(sql_error)?;
    transaction
        .execute(
            "INSERT INTO local_asset_ingest (local_asset_id, idempotency_key, expected_size, received_size, payload_ciphertext, payload_nonce, created_at, updated_at)
             VALUES (?1, ?2, ?3, 0, ?4, ?5, ?6, ?6)",
            params![id, idempotency_key, input.size, payload_ciphertext, payload_nonce, now],
        )
        .map_err(sql_error)?;
    transaction.commit().map_err(sql_error)?;
    Ok(SpoolAssetSession {
        local_asset_id: id,
        chunk_size: MAX_WRITE_CHUNK_BYTES,
        confirmed_offset: 0,
        item: None,
    })
}

pub fn write_spool_local_asset_chunk(
    app: AppHandle,
    local_asset_id: &str,
    offset: i64,
    bytes: &[u8],
) -> Result<i64, String> {
    if !(0..MAX_SPOOL_ASSET_BYTES as i64).contains(&offset)
        || bytes.is_empty()
        || bytes.len() > MAX_WRITE_CHUNK_BYTES
    {
        return Err("local spool chunk boundary is invalid".into());
    }
    with_store(&app, |store| {
        write_spool_local_asset_chunk_at(store, local_asset_id, offset, bytes)
    })
}

fn write_spool_local_asset_chunk_at(
    store: &SessionStore,
    local_asset_id: &str,
    offset: i64,
    bytes: &[u8],
) -> Result<i64, String> {
    let _files = store
        .spool_files
        .read()
        .map_err(|_| "spool files lock failed")?;
    let (expected_size, received_size, local_path): (i64, i64, String) = store
        .database()?
        .query_row(
            "SELECT i.expected_size,i.received_size,a.local_path
             FROM local_asset_ingest i JOIN local_asset a ON a.id=i.local_asset_id
             WHERE i.local_asset_id=?1 AND a.state='ingesting'",
            params![local_asset_id],
            |row| Ok((row.get(0)?, row.get(1)?, row.get(2)?)),
        )
        .map_err(sql_error)?;
    let end = offset
        .checked_add(bytes.len() as i64)
        .ok_or("local spool chunk offset overflow")?;
    if offset != received_size || end > expected_size {
        return Err(format!(
            "local spool chunk offset mismatch: expected {received_size}, received {offset}"
        ));
    }
    let directory = PathBuf::from(local_path);
    ensure_controlled_path(&store.root, &directory)?;
    // 两个进程可能读到相同旧偏移。每次尝试独占文件名，数据库只确认胜出路径；
    // 失败只能删除本次文件，不能覆盖或清理另一进程已经确认的原件分块。
    let path = directory.join(format!("{offset:012}-{}.chunk", Uuid::new_v4()));
    let plaintext_sha256 = sha256_hex(bytes);
    // 加密和磁盘刷新期间归还数据库锁，队列查询可以继续；确认时仍以持久偏移判定胜者。
    let (encrypted, nonce) = encrypt_bytes(&store.key, bytes)?;
    write_new_private_file(&path, &encrypted)?;
    let result = (|| -> Result<(), String> {
        let conn = store.database()?;
        let transaction = conn.unchecked_transaction().map_err(sql_error)?;
        transaction
            .execute(
                "INSERT INTO local_asset_chunk (local_asset_id,chunk_offset,size_bytes,sha256,local_path,nonce)
                 VALUES (?1,?2,?3,?4,?5,?6)",
                params![local_asset_id, offset, bytes.len() as i64, plaintext_sha256, path.to_string_lossy(), nonce],
            )
            .map_err(sql_error)?;
        let changed = transaction
            .execute(
                "UPDATE local_asset_ingest SET received_size=?2,updated_at=?3
                 WHERE local_asset_id=?1 AND received_size=?4",
                params![local_asset_id, end, now_rfc3339(), received_size],
            )
            .map_err(sql_error)?;
        if changed != 1 {
            return Err("local spool ingest changed concurrently".into());
        }
        transaction.commit().map_err(sql_error)
    })();
    if result.is_err() {
        let _ = fs::remove_file(path);
    }
    result.map(|()| end)
}

#[cfg(test)]
#[path = "spool_concurrency_tests.rs"]
mod tests;

pub fn complete_spool_local_asset(
    app: AppHandle,
    local_asset_id: String,
) -> Result<DurableQueueItem, String> {
    with_store(&app, |store| {
        complete_spool_local_asset_at(store, &local_asset_id)
    })
}

fn complete_spool_local_asset_at(
    store: &SessionStore,
    local_asset_id: &str,
) -> Result<DurableQueueItem, String> {
    let _files = store
        .spool_files
        .read()
        .map_err(|_| "spool files lock failed")?;
    let (expected_size, received_size, payload, payload_nonce, idempotency_key, expected_sha): (i64, i64, String, String, String, String) = store.database()?
        .query_row(
            "SELECT i.expected_size,i.received_size,i.payload_ciphertext,i.payload_nonce,i.idempotency_key,a.sha256
             FROM local_asset_ingest i JOIN local_asset a ON a.id=i.local_asset_id
             WHERE i.local_asset_id=?1 AND a.state='ingesting'",
            params![local_asset_id],
            |row| Ok((row.get(0)?, row.get(1)?, row.get(2)?, row.get(3)?, row.get(4)?, row.get(5)?)),
        )
        .map_err(sql_error)?;
    if received_size != expected_size {
        return Err(format!(
            "local spool is incomplete: {received_size} / {expected_size}"
        ));
    }
    // 入队前重新校验分块连续性、总长度和整体摘要，避免把缺块原件交给上传流程。
    let chunks = {
        let conn = store.database()?;
        all_chunks(&conn, local_asset_id)?
    };
    verify_chunks(
        &store.root,
        &store.key,
        chunks,
        expected_size,
        &expected_sha,
    )?;
    let mut item: DurableQueueItem = decrypt_json(&store.key, &payload, &payload_nonce)?;
    let now = now_rfc3339();
    item.updated_at = now.clone();
    let (queue_payload, queue_nonce) = encrypt_json(&store.key, &item)?;
    let conn = store.database()?;
    let transaction = conn.unchecked_transaction().map_err(sql_error)?;
    transaction
        .execute(
            "INSERT INTO sync_event (id, operation, entity_id, idempotency_key, state, retry_count, last_error, payload_ciphertext, payload_nonce, created_at, updated_at)
             VALUES (?1, 'scan_upload', ?1, ?2, 'pending', 0, NULL, ?3, ?4, ?5, ?5)",
            params![local_asset_id, idempotency_key, queue_payload, queue_nonce, now],
        )
        .map_err(sql_error)?;
    transaction
        .execute(
            "UPDATE local_asset SET state='queued',updated_at=?2 WHERE id=?1 AND state='ingesting'",
            params![local_asset_id, now],
        )
        .map_err(sql_error)?;
    transaction
        .execute(
            "DELETE FROM local_asset_ingest WHERE local_asset_id=?1",
            params![local_asset_id],
        )
        .map_err(sql_error)?;
    transaction.commit().map_err(sql_error)?;
    Ok(item)
}

pub fn read_durable_local_asset(
    app: AppHandle,
    local_asset_id: String,
) -> Result<DurableSpoolFile, String> {
    with_database(&app, |_, key, conn| {
        read_durable_local_asset_from(conn, key, &local_asset_id)
    })
}

#[cfg(test)]
pub(crate) fn read_durable_local_asset_at(
    root: &std::path::Path,
    key: &[u8; 32],
    local_asset_id: &str,
) -> Result<DurableSpoolFile, String> {
    let conn = super::connection::open_connection_at(root)?;
    read_durable_local_asset_from(&conn, key, local_asset_id)
}

fn read_durable_local_asset_from(
    conn: &Connection,
    key: &[u8; 32],
    local_asset_id: &str,
) -> Result<DurableSpoolFile, String> {
    let (sha256, mime, size_bytes) = conn
        .query_row(
            "SELECT sha256, mime, size_bytes FROM local_asset WHERE id = ?1 AND state NOT IN ('ingesting','purging','purged')",
            params![local_asset_id],
            |row| {
                Ok((
                    row.get::<_, String>(0)?,
                    row.get::<_, String>(1)?,
                    row.get::<_, i64>(2)?,
                ))
            },
        )
        .map_err(sql_error)?;
    let item = read_queue_item(conn, key, local_asset_id)?;
    Ok(DurableSpoolFile {
        filename: item.file_name.unwrap_or(item.title),
        mime,
        size: size_bytes,
        sha256,
        chunk_size: MAX_READ_CHUNK_BYTES,
    })
}

pub fn read_durable_local_asset_chunk(
    app: AppHandle,
    local_asset_id: String,
    offset: i64,
    length: usize,
) -> Result<Vec<u8>, String> {
    if offset < 0 || length == 0 || length > MAX_READ_CHUNK_BYTES {
        return Err("durable read chunk boundary is invalid".into());
    }
    with_store(&app, |store| {
        read_durable_local_asset_chunk_at(store, &local_asset_id, offset, length)
    })
}

fn read_durable_local_asset_chunk_at(
    store: &SessionStore,
    local_asset_id: &str,
    offset: i64,
    length: usize,
) -> Result<Vec<u8>, String> {
    let _files = store
        .spool_files
        .read()
        .map_err(|_| "spool files lock failed")?;
    let (size_bytes, local_path, file_nonce): (i64, String, String) = store.database()?
        .query_row(
            "SELECT size_bytes,local_path,file_nonce FROM local_asset WHERE id=?1 AND state NOT IN ('ingesting','purging','purged')",
            params![local_asset_id],
            |row| Ok((row.get(0)?, row.get(1)?, row.get(2)?)),
        )
        .map_err(sql_error)?;
    if offset >= size_bytes {
        return Ok(Vec::new());
    }
    let requested_end = offset
        .checked_add(length as i64)
        .ok_or("durable read chunk offset overflow")?;
    let end = requested_end.min(size_bytes);
    let path = PathBuf::from(local_path);
    ensure_controlled_path(&store.root, &path)?;
    if file_nonce != CHUNKED_FILE_NONCE {
        // 桌面端逐步升级期间仍可读取旧版整文件记录；
        // 新写入的暂存文件一律使用大小受限的分块。
        let encrypted = fs::read(&path).map_err(|error| error.to_string())?;
        let bytes = decrypt_bytes(&store.key, &file_nonce, &encrypted)?;
        return bytes
            .get(offset as usize..end as usize)
            .map(<[u8]>::to_vec)
            .ok_or_else(|| "legacy spool file size does not match its durable record".into());
    }

    // 拷贝 SQLite 中的分块路径后释放连接，解密期间只需持有原件读锁。
    let chunks = {
        let conn = store.database()?;
        let mut statement = conn
            .prepare(
                "SELECT chunk_offset,size_bytes,sha256,local_path,nonce
                 FROM local_asset_chunk
                 WHERE local_asset_id=?1 AND chunk_offset < ?3 AND chunk_offset + size_bytes > ?2
                 ORDER BY chunk_offset",
            )
            .map_err(sql_error)?;
        let chunks = statement
            .query_map(params![local_asset_id, offset, end], Chunk::from_row)
            .map_err(sql_error)?
            .collect::<Result<Vec<_>, _>>()
            .map_err(sql_error)?;
        chunks
    };
    let mut result = Vec::with_capacity((end - offset) as usize);
    let mut next_offset = offset;
    for chunk in chunks {
        let chunk_end = chunk
            .offset
            .checked_add(chunk.size)
            .ok_or("local spool chunk boundary is invalid")?;
        let copy_start = offset.max(chunk.offset);
        let copy_end = end.min(chunk_end);
        // 逐段核对偏移，防止重叠与缺口的长度互相抵消后通过总长度检查。
        if chunk.offset < 0 || copy_start != next_offset || copy_end <= copy_start {
            return Err("local spool chunk sequence is incomplete".into());
        }
        let plaintext = chunk.read(&store.root, &store.key)?;
        result.extend_from_slice(
            &plaintext[(copy_start - chunk.offset) as usize..(copy_end - chunk.offset) as usize],
        );
        next_offset = copy_end;
    }
    if next_offset != end {
        return Err("local spool chunk sequence is incomplete".into());
    }
    Ok(result)
}

fn validate_spool_input(input: &SpoolAssetInput) -> Result<(), String> {
    if input.filename.trim().is_empty() || input.filename.len() > 512 {
        return Err("spool filename is invalid".into());
    }
    if input.mime.trim().is_empty() || input.mime.len() > 256 {
        return Err("spool MIME type is invalid".into());
    }
    if input.size <= 0 || input.size > MAX_SPOOL_ASSET_BYTES as i64 {
        return Err("spool asset size is invalid".into());
    }
    if input.sha256.len() != 64 || !input.sha256.bytes().all(|value| value.is_ascii_hexdigit()) {
        return Err("spool asset SHA-256 is invalid".into());
    }
    if input.page_no.is_some_and(|page| page <= 0) {
        return Err("spool page number must be positive".into());
    }
    Ok(())
}

struct Chunk {
    offset: i64,
    size: i64,
    sha256: String,
    path: PathBuf,
    nonce: String,
}

impl Chunk {
    fn from_row(row: &rusqlite::Row<'_>) -> rusqlite::Result<Self> {
        Ok(Self {
            offset: row.get(0)?,
            size: row.get(1)?,
            sha256: row.get(2)?,
            path: PathBuf::from(row.get::<_, String>(3)?),
            nonce: row.get(4)?,
        })
    }

    fn read(&self, root: &Path, key: &[u8; 32]) -> Result<Vec<u8>, String> {
        ensure_controlled_path(root, &self.path)?;
        let encrypted = fs::read(&self.path).map_err(|error| error.to_string())?;
        let plaintext = decrypt_bytes(key, &self.nonce, &encrypted)?;
        if plaintext.len() != self.size as usize || sha256_hex(&plaintext) != self.sha256 {
            return Err(
                "local spool chunk integrity check failed; source file is retained for recovery"
                    .into(),
            );
        }
        Ok(plaintext)
    }
}

#[cfg(test)]
pub(crate) fn verify_chunked_asset(
    conn: &Connection,
    root: &Path,
    key: &[u8; 32],
    local_asset_id: &str,
    expected_size: i64,
    expected_sha: &str,
) -> Result<(), String> {
    verify_chunks(
        root,
        key,
        all_chunks(conn, local_asset_id)?,
        expected_size,
        expected_sha,
    )
}

fn all_chunks(conn: &Connection, local_asset_id: &str) -> Result<Vec<Chunk>, String> {
    let mut statement = conn
        .prepare(
            "SELECT chunk_offset,size_bytes,sha256,local_path,nonce
             FROM local_asset_chunk WHERE local_asset_id=?1 ORDER BY chunk_offset",
        )
        .map_err(sql_error)?;
    let chunks = statement
        .query_map(params![local_asset_id], Chunk::from_row)
        .map_err(sql_error)?
        .collect::<Result<Vec<_>, _>>()
        .map_err(sql_error);
    chunks
}

fn verify_chunks(
    root: &Path,
    key: &[u8; 32],
    chunks: Vec<Chunk>,
    expected_size: i64,
    expected_sha: &str,
) -> Result<(), String> {
    let mut next_offset = 0_i64;
    let mut digest = Sha256::new();
    for chunk in chunks {
        if chunk.offset != next_offset {
            return Err("local spool chunk sequence is incomplete".into());
        }
        digest.update(chunk.read(root, key)?);
        next_offset += chunk.size;
    }
    let actual_sha: String = digest
        .finalize()
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect();
    if next_offset != expected_size || actual_sha != expected_sha {
        return Err(
            "local spool integrity check failed; source file is retained for recovery".into(),
        );
    }
    Ok(())
}
