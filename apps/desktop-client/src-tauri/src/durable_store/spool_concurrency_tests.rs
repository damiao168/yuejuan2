use super::*;
use crate::durable_store::connection::open_connection_at;
use std::{
    process::Command,
    thread,
    time::{Duration, Instant},
};
use zeroize::Zeroizing;

const CHILD_ROOT: &str = "EDUGRADE_SYNTHETIC_SPOOL_RACE_ROOT";
const CHILD_ID: &str = "EDUGRADE_SYNTHETIC_SPOOL_RACE_CHILD";
const KEY: [u8; 32] = [29; 32];
const LEGACY_CHUNK_BYTES: usize = 1024 * 1024;

// 子进程只使用父测试新建的 SQLite、合成字节与固定测试密钥，不访问系统凭据或真实队列。
#[test]
fn chunk_race_child() {
    let Some(root) = std::env::var_os(CHILD_ROOT) else {
        return;
    };
    let root = PathBuf::from(root);
    let child = std::env::var(CHILD_ID).unwrap();
    let store = open_test_store(&root);
    let result = write_spool_local_asset_chunk_at(&store, "synthetic-race", 0, b"abc");
    fs::write(
        root.join(format!("result-{child}")),
        match result {
            Ok(_) => "ok".into(),
            Err(error) => format!("error: {error}"),
        },
    )
    .unwrap();
}

fn open_test_store(root: &Path) -> SessionStore {
    SessionStore::from_parts(root, Zeroizing::new(KEY), open_connection_at(root).unwrap())
}

#[test]
fn independent_processes_preserve_the_confirmed_chunk() {
    let root =
        std::env::temp_dir().join(format!("edugrade-synthetic-spool-race-{}", Uuid::new_v4()));
    let directory = spool_path(&root).join("synthetic-race");
    fs::create_dir_all(&directory).unwrap();
    let conn = open_connection_at(&root).unwrap();
    let now = now_rfc3339();
    conn.execute("INSERT INTO local_asset(id,sha256,size_bytes,mime,local_path,file_nonce,state,created_at,updated_at) VALUES('synthetic-race',?1,3,'application/pdf',?2,?3,'ingesting',?4,?4)", params![sha256_hex(b"abc"), directory.to_string_lossy(), CHUNKED_FILE_NONCE, now]).unwrap();
    conn.execute("INSERT INTO local_asset_ingest(local_asset_id,idempotency_key,expected_size,received_size,payload_ciphertext,payload_nonce,created_at,updated_at) VALUES('synthetic-race','synthetic-race',3,0,'synthetic','synthetic',?1,?1)", params![now]).unwrap();

    // 持 SQLite 写锁，使两个真实子进程都读到 offset=0 并完成文件落盘，再一起竞争确认。
    conn.execute_batch("BEGIN IMMEDIATE").unwrap();
    let executable = std::env::current_exe().unwrap();
    let mut children = ["a", "b"].map(|child| {
        Command::new(&executable)
            .args([
                "--exact",
                "durable_store::spool::tests::chunk_race_child",
                "--nocapture",
            ])
            .env(CHILD_ROOT, &root)
            .env(CHILD_ID, child)
            .spawn()
            .unwrap()
    });
    let deadline = Instant::now() + Duration::from_secs(5);
    let saw_two_files = loop {
        if fs::read_dir(&directory).unwrap().count() == 2 {
            break true;
        }
        if Instant::now() >= deadline {
            break false;
        }
        thread::sleep(Duration::from_millis(10));
    };
    // 即使边界断言失败也先释放锁并回收进程，避免测试留下仍在写入的临时目录。
    conn.execute_batch("COMMIT").unwrap();
    for child in &mut children {
        assert!(child.wait().unwrap().success());
    }
    assert!(
        saw_two_files,
        "both attempts must own a separate file before database confirmation"
    );
    let outcomes =
        ["a", "b"].map(|child| fs::read_to_string(root.join(format!("result-{child}"))).unwrap());
    assert_eq!(
        outcomes.iter().filter(|value| *value == "ok").count(),
        1,
        "{outcomes:?}"
    );
    let confirmed: i64 = conn
        .query_row(
            "SELECT received_size FROM local_asset_ingest WHERE local_asset_id='synthetic-race'",
            [],
            |row| row.get(0),
        )
        .unwrap();
    assert_eq!(confirmed, 3);
    assert_eq!(fs::read_dir(&directory).unwrap().count(), 1);
    verify_chunked_asset(&conn, &root, &KEY, "synthetic-race", 3, &sha256_hex(b"abc")).unwrap();
    let path: String = conn
        .query_row(
            "SELECT local_path FROM local_asset_chunk WHERE local_asset_id='synthetic-race'",
            [],
            |row| row.get(0),
        )
        .unwrap();
    let before = fs::read(&path).unwrap();
    let store = open_test_store(&root);
    assert!(write_spool_local_asset_chunk_at(&store, "synthetic-race", 0, b"abc").is_err());
    assert_eq!(fs::read(&path).unwrap(), before);
    drop(store);
    drop(conn);
    fs::remove_dir_all(root).unwrap();
}

#[test]
fn rejected_confirmation_removes_only_its_own_attempt_file() {
    let root = std::env::temp_dir().join(format!(
        "edugrade-synthetic-spool-rollback-{}",
        Uuid::new_v4()
    ));
    let directory = spool_path(&root).join("synthetic-race");
    fs::create_dir_all(&directory).unwrap();
    let store = open_test_store(&root);
    let conn = store.database().unwrap();
    let now = now_rfc3339();
    conn.execute("INSERT INTO local_asset(id,sha256,size_bytes,mime,local_path,file_nonce,state,created_at,updated_at) VALUES('synthetic-race',?1,3,'application/pdf',?2,?3,'ingesting',?4,?4)", params![sha256_hex(b"abc"), directory.to_string_lossy(), CHUNKED_FILE_NONCE, now]).unwrap();
    conn.execute("INSERT INTO local_asset_ingest(local_asset_id,idempotency_key,expected_size,received_size,payload_ciphertext,payload_nonce,created_at,updated_at) VALUES('synthetic-race','synthetic-race',3,0,'synthetic','synthetic',?1,?1)", params![now]).unwrap();
    let legacy_orphan = directory.join("000000000000.chunk");
    fs::write(&legacy_orphan, b"synthetic crash residue").unwrap();
    conn.execute_batch("CREATE TRIGGER reject_chunk BEFORE INSERT ON local_asset_chunk BEGIN SELECT RAISE(ABORT,'synthetic database failure'); END").unwrap();
    drop(conn);
    assert!(write_spool_local_asset_chunk_at(&store, "synthetic-race", 0, b"abc").is_err());
    assert_eq!(
        fs::read(&legacy_orphan).unwrap(),
        b"synthetic crash residue"
    );
    assert_eq!(fs::read_dir(&directory).unwrap().count(), 1);
    store
        .database()
        .unwrap()
        .execute_batch("DROP TRIGGER reject_chunk")
        .unwrap();
    assert_eq!(
        write_spool_local_asset_chunk_at(&store, "synthetic-race", 0, b"abc").unwrap(),
        3
    );
    verify_chunked_asset(
        &store.database().unwrap(),
        &root,
        &KEY,
        "synthetic-race",
        3,
        &sha256_hex(b"abc"),
    )
    .unwrap();
    drop(store);
    fs::remove_dir_all(root).unwrap();
}

#[test]
fn native_read_range_matches_multipart_and_keeps_the_short_tail() {
    native_spool_round_trip(6);
}

#[test]
fn native_spool_resumes_legacy_chunks_and_retries_failed_enqueue() {
    let fixture = SpoolFixture::new();
    let mib = LEGACY_CHUNK_BYTES;
    let mut source = vec![0; 10 * mib + 37];
    for (index, prefix) in source.chunks_mut(mib).enumerate() {
        prefix[0] = index as u8;
    }
    let hash = sha256_hex(&source);
    let begin = |store: &SessionStore| {
        let input = serde_json::from_value(serde_json::json!({
            "filename": "synthetic.pdf",
            "mime": "application/pdf",
            "size": source.len(),
            "sha256": hash
        }))
        .unwrap();
        let conn = store.database().unwrap();
        begin_spool_local_asset_at(&store.root, &store.key, &conn, input).unwrap()
    };
    let store = open_test_store(&fixture.0);
    let original = begin(&store);
    assert_eq!(original.chunk_size, 4 * mib);
    // 模拟旧客户端确认首个 1 MiB 后退出。重开连接必须从已落盘的位置续写。
    assert_eq!(
        write_spool_local_asset_chunk_at(&store, &original.local_asset_id, 0, &source[..mib])
            .unwrap(),
        mib as i64,
    );
    drop(store);
    let store = open_test_store(&fixture.0);
    let resumed = begin(&store);
    let id = &resumed.local_asset_id;
    assert_eq!(*id, original.local_asset_id);
    assert_eq!(resumed.confirmed_offset, mib as i64);
    for range in [mib, 4 * mib, 5 * mib, 8 * mib, 10 * mib, source.len()].windows(2) {
        let (start, end) = (range[0], range[1]);
        assert_eq!(
            write_spool_local_asset_chunk_at(&store, id, start as i64, &source[start..end])
                .unwrap(),
            end as i64,
        );
    }
    // 在队列记录插入后拒绝状态更新。重试前应保留确认偏移且没有已入队记录。
    store
        .database()
        .unwrap()
        .execute_batch(
            "CREATE TRIGGER reject_enqueue BEFORE UPDATE OF state ON local_asset
         WHEN NEW.state='queued' BEGIN SELECT RAISE(ABORT,'synthetic enqueue failure'); END",
        )
        .unwrap();
    assert!(complete_spool_local_asset_at(&store, id).is_err());
    let after_failure = begin(&store);
    assert!(after_failure.item.is_none());
    assert_eq!(after_failure.confirmed_offset, source.len() as i64);
    store
        .database()
        .unwrap()
        .execute_batch("DROP TRIGGER reject_enqueue")
        .unwrap();
    assert_eq!(complete_spool_local_asset_at(&store, id).unwrap().id, *id);
    for part_size in [4 * mib, 5 * mib] {
        for start in (0..source.len()).step_by(part_size) {
            let end = (start + part_size).min(source.len());
            assert_eq!(
                read_durable_local_asset_chunk_at(&store, id, start as i64, end - start).unwrap(),
                source[start..end],
            );
        }
    }
}

#[test]
fn native_read_range_rejects_overlap_that_masks_a_gap() {
    let fixture = SpoolFixture::new();
    let store = open_test_store(&fixture.0);
    let input = serde_json::from_value(serde_json::json!({
        "filename": "synthetic.pdf",
        "mime": "application/pdf",
        "size": 6,
        "sha256": sha256_hex(b"abcdef")
    }))
    .unwrap();
    let asset = {
        let conn = store.database().unwrap();
        begin_spool_local_asset_at(&store.root, &store.key, &conn, input).unwrap()
    };
    let id = &asset.local_asset_id;
    for (offset, bytes) in [(0, b"ab"), (2, b"cd"), (4, b"ef")] {
        write_spool_local_asset_chunk_at(&store, id, offset, bytes).unwrap();
    }
    complete_spool_local_asset_at(&store, id).unwrap();
    assert_eq!(
        read_durable_local_asset_chunk_at(&store, id, 1, 4).unwrap(),
        b"bcde",
    );
    // 模拟落盘元数据损坏。中间块前移一个字节，结果仍是六字节，但既有重叠也有缺口。
    store
        .database()
        .unwrap()
        .execute(
            "UPDATE local_asset_chunk SET chunk_offset=1 WHERE local_asset_id=?1 AND chunk_offset=2",
            params![id],
        )
        .unwrap();
    assert_eq!(
        read_durable_local_asset_chunk_at(&store, id, 0, 6).unwrap_err(),
        "local spool chunk sequence is incomplete",
    );
}

#[test]
#[ignore = "写入 100 MiB 合成数据，按需测试实际磁盘读写"]
fn native_spool_round_trip_100_mib() {
    let (write, read) = native_spool_round_trip(100);
    println!("100 MiB native spool: write and verify {write:?}, read {read:?}");
}

struct SpoolFixture(PathBuf);

impl SpoolFixture {
    fn new() -> Self {
        let root =
            std::env::temp_dir().join(format!("edugrade-spool-round-trip-{}", Uuid::new_v4()));
        fs::create_dir_all(spool_path(&root)).unwrap();
        Self(root)
    }
}

impl Drop for SpoolFixture {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn native_spool_round_trip(chunk_count: usize) -> (Duration, Duration) {
    let fixture = SpoolFixture::new();
    let store = open_test_store(&fixture.0);
    let size = (chunk_count * LEGACY_CHUNK_BYTES) as i64;
    let chunks = (0..chunk_count).map(|value| vec![value as u8; LEGACY_CHUNK_BYTES]);
    let mut digest = Sha256::new();
    for chunk in chunks.clone() {
        digest.update(chunk);
    }
    let hash = format!("{:x}", digest.finalize());
    let input = serde_json::from_value(serde_json::json!({
        "filename": "synthetic.pdf",
        "mime": "application/pdf",
        "size": size,
        "sha256": hash
    }))
    .unwrap();
    validate_spool_input(&input).unwrap();
    let start = Instant::now();
    let asset = {
        let conn = store.database().unwrap();
        begin_spool_local_asset_at(&store.root, &store.key, &conn, input).unwrap()
    };
    for (index, chunk) in chunks.enumerate() {
        let offset = (index * LEGACY_CHUNK_BYTES) as i64;
        assert_eq!(
            write_spool_local_asset_chunk_at(&store, &asset.local_asset_id, offset, &chunk)
                .unwrap(),
            offset + LEGACY_CHUNK_BYTES as i64,
        );
    }
    complete_spool_local_asset_at(&store, &asset.local_asset_id).unwrap();
    let spool_time = start.elapsed();

    let start = Instant::now();
    let mut digest = Sha256::new();
    let metadata = read_durable_local_asset_from(
        &store.database().unwrap(),
        &store.key,
        &asset.local_asset_id,
    )
    .unwrap();
    assert_eq!(metadata.chunk_size, 5 * 1024 * 1024);
    // 读请求按协商范围跨过多个 1 MiB 密文块，各块仍独立校验，再拼出原件摘要。
    for offset in (0..size as usize).step_by(metadata.chunk_size) {
        digest.update(
            read_durable_local_asset_chunk_at(
                &store,
                &asset.local_asset_id,
                offset as i64,
                metadata.chunk_size.min(size as usize - offset),
            )
            .unwrap(),
        );
    }
    assert_eq!(format!("{:x}", digest.finalize()), hash);
    (spool_time, start.elapsed())
}
