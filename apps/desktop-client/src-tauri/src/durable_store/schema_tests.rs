use super::{initialize_schema, MIGRATIONS};
use crate::sqlite_migrations::{backup_directory, migrate};
use rusqlite::{Connection, OpenFlags};
use std::{fs, path::PathBuf, sync::Barrier, thread};
use uuid::Uuid;

struct TestStore {
    root: PathBuf,
    database: PathBuf,
}

impl TestStore {
    fn new() -> Self {
        let root =
            std::env::temp_dir().join(format!("edugrade-sqlite-migration-{}", Uuid::new_v4()));
        let account = root.join("accounts").join("synthetic-account");
        fs::create_dir_all(&account).unwrap();
        Self {
            root,
            database: account.join("offline.sqlite3"),
        }
    }

    fn open(&self) -> Connection {
        Connection::open(&self.database).unwrap()
    }

    fn snapshots(&self) -> Vec<PathBuf> {
        let directory = backup_directory(&self.database).unwrap();
        if !directory.exists() {
            return Vec::new();
        }
        fs::read_dir(directory)
            .unwrap()
            .map(|entry| entry.unwrap().path())
            .collect()
    }

    fn snapshot(&self, old_version: i64) -> Connection {
        let snapshots = self.snapshots();
        assert_eq!(snapshots.len(), 1);
        assert!(snapshots[0]
            .file_name()
            .unwrap()
            .to_string_lossy()
            .starts_with(&format!("offline.sqlite3.bak-v{old_version}-")));
        let copy =
            Connection::open_with_flags(&snapshots[0], OpenFlags::SQLITE_OPEN_READ_ONLY).unwrap();
        assert_eq!(journal_mode(&copy), "delete");
        assert_eq!(version(&copy), old_version);
        copy
    }
}

impl Drop for TestStore {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.root);
    }
}

const INSERT_ASSET: &str = "INSERT INTO local_asset(id,sha256,size_bytes,mime,local_path,file_nonce,state,created_at,updated_at)
VALUES('asset-a','digest',42,'application/pdf','spool/asset-a','test','ready','time','time');";
const INSERT_OLD_QUEUE: &str = "INSERT INTO upload_session(local_asset_id,remote_id,updated_at)
VALUES('asset-a','remote-a','time');
INSERT INTO upload_chunk(upload_session_asset_id,offset,size_bytes,sha256,state,created_at)
VALUES('asset-a',0,42,'digest','uploaded','time');
INSERT INTO sync_event(id,operation,entity_id,idempotency_key,state,payload_ciphertext,payload_nonce,created_at,updated_at)
VALUES('job-a','scan_upload','asset-a','job-a','pending','queue-ciphertext','nonce','time','time');
INSERT INTO draft(task_id,anonymous_code,saved_at,expires_at,sync_status,payload_ciphertext,payload_nonce,updated_at)
VALUES('task-a','anonymous-a','created','expires','saved','draft-ciphertext','nonce','time');";

fn version(db: &Connection) -> i64 {
    db.pragma_query_value(None, "user_version", |row| row.get(0))
        .unwrap()
}

fn journal_mode(db: &Connection) -> String {
    db.pragma_query_value(None, "journal_mode", |row| row.get(0))
        .unwrap()
}

fn text(db: &Connection, sql: &str) -> String {
    db.query_row(sql, [], |row| row.get(0)).unwrap()
}

fn table_count(db: &Connection) -> i64 {
    db.query_row(
        "SELECT count(*) FROM sqlite_schema WHERE type='table'",
        [],
        |row| row.get(0),
    )
    .unwrap()
}

fn assert_queue_and_draft(db: &Connection) {
    assert_eq!(
        text(db, "SELECT local_path FROM local_asset"),
        "spool/asset-a"
    );
    assert_eq!(text(db, "SELECT remote_id FROM upload_session"), "remote-a");
    assert_eq!(text(db, "SELECT state FROM upload_chunk"), "uploaded");
    assert_eq!(
        text(db, "SELECT payload_ciphertext FROM sync_event"),
        "queue-ciphertext"
    );
    assert_eq!(
        text(db, "SELECT payload_ciphertext FROM draft"),
        "draft-ciphertext"
    );
}

#[test]
fn fresh_database_skips_backup_and_enables_foreign_keys_on_reopen() {
    let store = TestStore::new();
    let db = store.open();
    initialize_schema(&db).unwrap();
    assert_eq!(version(&db), 2);
    assert_eq!(table_count(&db), 8);
    assert_eq!(journal_mode(&db), "wal");
    assert!(store.snapshots().is_empty());
    drop(db);

    let db = store.open();
    db.pragma_update(None, "foreign_keys", false).unwrap();
    initialize_schema(&db).unwrap();
    assert!(db
        .execute(
            "INSERT INTO upload_session(local_asset_id,updated_at) VALUES('missing','time')",
            []
        )
        .is_err());
    assert!(store.snapshots().is_empty());
}

#[test]
fn current_version_in_delete_mode_enables_wal_without_another_backup() {
    let store = TestStore::new();
    let db = store.open();
    initialize_schema(&db).unwrap();
    db.execute_batch(INSERT_ASSET).unwrap();
    // 模拟从单文件快照恢复当前版本，本次打开只需切回 WAL。
    db.pragma_update(None, "journal_mode", "DELETE").unwrap();
    drop(db);

    let db = store.open();
    assert_eq!(journal_mode(&db), "delete");
    initialize_schema(&db).unwrap();
    assert_eq!(journal_mode(&db), "wal");
    assert_eq!(version(&db), 2);
    assert_eq!(text(&db, "SELECT id FROM local_asset"), "asset-a");
    assert!(store.snapshots().is_empty());
}

#[test]
fn upgrades_six_table_v0_and_copies_committed_wal_rows_to_standalone_backup() {
    let store = TestStore::new();
    let old = store.open();
    old.execute_batch("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;")
        .unwrap();
    old.execute_batch(MIGRATIONS[0]).unwrap();
    old.execute_batch("PRAGMA wal_checkpoint(TRUNCATE);")
        .unwrap();
    old.execute_batch(INSERT_ASSET).unwrap();
    old.execute_batch(INSERT_OLD_QUEUE).unwrap();
    // 源连接保持打开，避免 SQLite 在关闭最后一个连接时把样本自动写回主库。
    assert!(
        fs::metadata(store.database.with_file_name("offline.sqlite3-wal"))
            .unwrap()
            .len()
            > 32
    );
    let db = store.open();
    initialize_schema(&db).unwrap();
    assert_queue_and_draft(&db);
    assert_eq!(version(&db), 2);
    assert_eq!(table_count(&db), 8);
    let copy = store.snapshot(0);
    assert_eq!(table_count(&copy), 6);
    assert_queue_and_draft(&copy);
    initialize_schema(&db).unwrap();
    assert_eq!(store.snapshots().len(), 1);
}

#[test]
fn upgrades_eight_table_v0_without_replacing_chunk_rows() {
    let store = TestStore::new();
    let db = store.open();
    for migration in MIGRATIONS {
        db.execute_batch(migration).unwrap();
    }
    db.execute_batch(INSERT_ASSET).unwrap();
    db.execute_batch("INSERT INTO local_asset_chunk(local_asset_id,chunk_offset,size_bytes,sha256,local_path,nonce)
                 VALUES('asset-a',0,42,'digest','spool/asset-a/0','chunk-nonce');
                 INSERT INTO local_asset_ingest(local_asset_id,idempotency_key,expected_size,received_size,payload_ciphertext,payload_nonce,created_at,updated_at)
                 VALUES('asset-a','job-a',42,42,'ingest-ciphertext','nonce','time','time');").unwrap();
    initialize_schema(&db).unwrap();
    assert_eq!(version(&db), 2);
    let copy = store.snapshot(0);
    for conn in [&db, &copy] {
        assert_eq!(
            text(conn, "SELECT nonce FROM local_asset_chunk"),
            "chunk-nonce"
        );
        assert_eq!(
            text(conn, "SELECT payload_ciphertext FROM local_asset_ingest"),
            "ingest-ciphertext"
        );
    }
}

#[test]
fn repairs_a_partially_initialized_v0_and_keeps_original_shape_in_backup() {
    let store = TestStore::new();
    let db = store.open();
    let (first, _) = MIGRATIONS[0].split_once(';').unwrap();
    db.execute_batch(first).unwrap();
    db.execute_batch(INSERT_ASSET).unwrap();
    initialize_schema(&db).unwrap();
    assert_eq!(table_count(&db), 8);
    let copy = store.snapshot(0);
    assert_eq!(table_count(&copy), 1);
    for conn in [&db, &copy] {
        assert_eq!(text(conn, "SELECT id FROM local_asset"), "asset-a");
    }
}

#[test]
fn blocks_future_schema_before_journal_change() {
    let store = TestStore::new();
    let db = store.open();
    db.execute_batch("CREATE TABLE future_data(secret TEXT); INSERT INTO future_data VALUES('keep'); PRAGMA user_version=99;").unwrap();
    assert!(initialize_schema(&db)
        .unwrap_err()
        .contains("version 99 is unsupported"));
    assert_eq!(version(&db), 99);
    assert_eq!(journal_mode(&db), "delete");
    assert_eq!(table_count(&db), 1);
    assert_eq!(text(&db, "SELECT secret FROM future_data"), "keep");
    assert!(store.snapshots().is_empty());
}

#[test]
fn backup_failure_leaves_history_untouched_and_can_retry() {
    let store = TestStore::new();
    let db = store.open();
    db.execute_batch(MIGRATIONS[0]).unwrap();
    db.execute_batch(INSERT_ASSET).unwrap();
    let archive_root = backup_directory(&store.database)
        .unwrap()
        .parent()
        .unwrap()
        .to_owned();
    fs::write(&archive_root, b"blocking file").unwrap();
    assert!(initialize_schema(&db)
        .unwrap_err()
        .contains("backup before migration from version 0 failed"));
    assert_eq!(version(&db), 0);
    assert_eq!(table_count(&db), 6);
    assert_eq!(text(&db, "SELECT id FROM local_asset"), "asset-a");
    assert_eq!(fs::read(&archive_root).unwrap(), b"blocking file");
    fs::remove_file(archive_root).unwrap();
    initialize_schema(&db).unwrap();
    assert_eq!(version(&db), 2);
    assert_eq!(table_count(&store.snapshot(0)), 6);
}

#[test]
fn later_migration_failure_rolls_back_all_prior_steps_and_keeps_backup() {
    let store = TestStore::new();
    let db = store.open();
    let (first, _) = MIGRATIONS[0].split_once(';').unwrap();
    db.execute_batch(first).unwrap();
    db.execute_batch(INSERT_ASSET).unwrap();
    let broken = [
        MIGRATIONS[0],
        MIGRATIONS[1],
        "ALTER TABLE local_asset ADD COLUMN new_value TEXT; SELECT * FROM nonexistent_table;",
    ];
    assert!(migrate(&db, &broken)
        .unwrap_err()
        .contains("migration to version 3 failed"));
    assert_eq!(version(&db), 0);
    assert_eq!(table_count(&db), 1);
    assert!(db.prepare("SELECT new_value FROM local_asset").is_err());
    let copy = store.snapshot(0);
    assert_eq!(table_count(&copy), 1);
    assert_eq!(text(&copy, "SELECT id FROM local_asset"), "asset-a");
    drop(copy);
    initialize_schema(&db).unwrap();
    assert_eq!(version(&db), 2);
    assert_eq!(store.snapshots().len(), 2);
}

#[test]
fn concurrent_openers_upgrade_version_one_once() {
    let store = TestStore::new();
    let old = store.open();
    old.execute_batch(MIGRATIONS[0]).unwrap();
    old.execute_batch(INSERT_ASSET).unwrap();
    old.pragma_update(None, "user_version", 1).unwrap();
    drop(old);

    let barrier = Barrier::new(8);
    thread::scope(|scope| {
        for _ in 0..8 {
            scope.spawn(|| {
                let db = store.open();
                barrier.wait();
                initialize_schema(&db).unwrap();
                assert_eq!(version(&db), 2);
                assert_eq!(table_count(&db), 8);
            });
        }
    });
    let copy = store.snapshot(1);
    assert_eq!(table_count(&copy), 6);
    assert_eq!(text(&copy, "SELECT id FROM local_asset"), "asset-a");
}
