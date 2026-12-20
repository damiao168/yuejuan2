//! 账号 SQLite 库在写锁内完成版本推进，先保留可独立打开的已提交快照。

use rusqlite::{Connection, DatabaseName, ErrorCode, OpenFlags, Transaction, TransactionBehavior};
use std::{
    fs, io,
    path::{Path, PathBuf},
    thread,
    time::{Duration, Instant},
};
use uuid::Uuid;

const BUSY_TIMEOUT: Duration = Duration::from_secs(15);

pub(crate) fn migrate(conn: &Connection, migrations: &[&str]) -> Result<(), String> {
    let latest = migrations.len();
    conn.busy_timeout(BUSY_TIMEOUT).map_err(sql_error)?;
    let version = supported_version(conn, latest)?;
    // 每个连接都需启用外键；离线库用 RESTRICT 保留仍被队列或分块引用的原件。
    conn.pragma_update(None, "foreign_keys", true)
        .map_err(sql_error)?;
    let database = conn.path().filter(|path| !path.is_empty()).map(Path::new);
    if database.is_some() {
        // 从单文件快照恢复的库可能已是当前版本，也要重新启用 WAL。
        let mode = conn
            .pragma_query_value(None, "journal_mode", |row| row.get::<_, String>(0))
            .map_err(sql_error)?;
        if mode != "wal" {
            enable_wal(conn)?;
        }
    }
    if version == latest {
        return Ok(());
    }

    // 进程内的会话锁挡不住另一个客户端。取得写锁后重读版本，防止重复备份和迁移。
    let tx = Transaction::new_unchecked(conn, TransactionBehavior::Immediate).map_err(sql_error)?;
    let version = supported_version(&tx, latest)?;
    if version == latest {
        return tx.commit().map_err(sql_error);
    }

    if let Some(database) = database {
        let has_schema: bool = tx
            .query_row(
                "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*')",
                [],
                |row| row.get(0),
            )
            .map_err(sql_error)?;
        // 新建空库无历史数据。无版本号但已部分建表的库也需要保留恢复点。
        if version != 0 || has_schema {
            write_snapshot(database, version).map_err(|error| {
                format!(
                    "local SQLite backup before migration from version {version} failed: {error}"
                )
            })?;
        }
    }

    // 跨版本的 DDL、回填和版本号一并提交。出错时事务回滚，已发布的快照仍可用于恢复。
    for (index, sql) in migrations.iter().enumerate().skip(version) {
        let next = index + 1;
        tx.execute_batch(sql)
            .and_then(|()| tx.pragma_update(None, "user_version", next as i64))
            .map_err(|error| format!("local SQLite migration to version {next} failed: {error}"))?;
    }
    tx.commit().map_err(sql_error)
}

fn enable_wal(conn: &Connection) -> Result<(), String> {
    let deadline = Instant::now() + BUSY_TIMEOUT;
    loop {
        let result = conn
            .pragma_update_and_check(None, "journal_mode", "WAL", |row| row.get::<_, String>(0));
        match result {
            Ok(mode) if mode == "wal" => return Ok(()),
            Ok(mode) => return Err(format!("local SQLite could not enable WAL (mode {mode})")),
            // 两个旧连接同时切换日志模式时，SQLite 可能直接返回 BUSY，不调用 busy handler。
            Err(error)
                if matches!(
                    error.sqlite_error_code(),
                    Some(ErrorCode::DatabaseBusy | ErrorCode::DatabaseLocked)
                ) && Instant::now() < deadline =>
            {
                thread::sleep(Duration::from_millis(20));
            }
            Err(error) => return Err(format!("local SQLite could not enable WAL: {error}")),
        }
    }
}

fn supported_version(conn: &Connection, latest: usize) -> Result<usize, String> {
    let version = schema_version(conn).map_err(sql_error)?;
    usize::try_from(version)
        .ok()
        .filter(|version| *version <= latest)
        .ok_or_else(|| {
            format!("local SQLite schema version {version} is unsupported (maximum {latest})")
        })
}

fn schema_version(conn: &Connection) -> rusqlite::Result<i64> {
    conn.pragma_query_value(None, "user_version", |row| row.get(0))
}

pub(crate) fn backup_directory(database: &Path) -> Option<PathBuf> {
    let account = database.parent()?;
    // 与账号库同属一个目录层级的账号隔离空间，旧版认领检查只扫描账号库目录。
    Some(
        account
            .parent()?
            .join(".schema-backups")
            .join(account.file_name()?),
    )
}

fn write_snapshot(database: &Path, version: usize) -> Result<(), String> {
    let directory = backup_directory(database).ok_or("invalid local SQLite backup directory")?;
    let backup_root = directory
        .parent()
        .ok_or("invalid local SQLite backup root")?;
    create_backup_directory(backup_root).map_err(io_error)?;
    create_backup_directory(&directory).map_err(io_error)?;
    let name = database
        .file_name()
        .and_then(|name| name.to_str())
        .ok_or("invalid local SQLite backup file name")?;
    // 重试时旧客户端可能已写入新数据。新快照须重新生成，并保留此前的恢复点。
    let snapshot_name = format!("{name}.bak-v{version}-{}", Uuid::new_v4());
    let temp_name = format!(".{snapshot_name}.tmp");
    let temporary = directory.join(&temp_name);
    let snapshot = directory.join(&snapshot_name);
    let mut options = fs::OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    std::os::unix::fs::OpenOptionsExt::mode(&mut options, 0o600);
    drop(options.open(&temporary).map_err(io_error)?);

    let result = copy_snapshot(database, &temporary, version)
        .and_then(|()| publish_snapshot(&temporary, &snapshot).map_err(io_error));
    if result.is_err() {
        for suffix in ["", "-journal", "-wal", "-shm"] {
            // SQLite 句柄已关闭，仅清理本次尝试生成的临时文件。
            let _ = fs::remove_file(directory.join(format!("{temp_name}{suffix}")));
        }
    }
    result
}

fn copy_snapshot(database: &Path, temporary: &Path, version: usize) -> Result<(), String> {
    // 持写锁的连接不能作为 Backup 源。独立只读连接会读取同一份已提交 WAL。
    let source = Connection::open_with_flags(database, OpenFlags::SQLITE_OPEN_READ_ONLY)
        .map_err(sql_error)?;
    source.busy_timeout(BUSY_TIMEOUT).map_err(sql_error)?;
    source
        .backup(DatabaseName::Main, temporary, None)
        .map_err(sql_error)?;

    let copy = Connection::open(temporary).map_err(sql_error)?;
    let mode: String = copy
        .pragma_update_and_check(None, "journal_mode", "DELETE", |row| row.get(0))
        .map_err(sql_error)?;
    let integrity: String = copy
        .pragma_query_value(None, "quick_check", |row| row.get(0))
        .map_err(sql_error)?;
    if mode != "delete"
        || integrity != "ok"
        || schema_version(&copy).map_err(sql_error)? != version as i64
    {
        return Err("local SQLite backup did not pass single-file verification".into());
    }
    // 先收拢快照自己的 WAL、关闭 SQLite 句柄并刷新文件，再发布恢复点。
    copy.close().map_err(|(_, error)| sql_error(error))?;
    fs::OpenOptions::new()
        .write(true)
        .open(temporary)
        .and_then(|file| file.sync_all())
        .map_err(io_error)
}

fn create_backup_directory(path: &Path) -> io::Result<()> {
    #[cfg(unix)]
    let created =
        std::os::unix::fs::DirBuilderExt::mode(&mut fs::DirBuilder::new(), 0o700).create(path);
    #[cfg(not(unix))]
    let created = fs::create_dir(path);
    match created {
        Err(error) if error.kind() != io::ErrorKind::AlreadyExists => return Err(error),
        _ => {}
    }
    let metadata = fs::symlink_metadata(path)?;
    #[cfg(windows)]
    let redirected = {
        const FILE_ATTRIBUTE_REPARSE_POINT: u32 = 0x400;
        std::os::windows::fs::MetadataExt::file_attributes(&metadata) & FILE_ATTRIBUTE_REPARSE_POINT
            != 0
    };
    #[cfg(not(windows))]
    let redirected = metadata.file_type().is_symlink();
    if redirected || !metadata.is_dir() {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            "local SQLite backup path is not a regular directory",
        ));
    }
    Ok(())
}

#[cfg(windows)]
fn publish_snapshot(temporary: &Path, snapshot: &Path) -> io::Result<()> {
    use std::os::windows::ffi::OsStrExt;

    #[link(name = "kernel32")]
    extern "system" {
        fn MoveFileExW(source: *const u16, destination: *const u16, flags: u32) -> i32;
    }
    const MOVEFILE_WRITE_THROUGH: u32 = 0x8;
    let directory = temporary
        .parent()
        .expect("snapshot directory")
        .canonicalize()?;
    let encode = |path: &Path| {
        directory
            .join(path.file_name().expect("snapshot file name"))
            .as_os_str()
            .encode_wide()
            .chain(std::iter::once(0))
            .collect::<Vec<_>>()
    };
    let source = encode(temporary);
    let destination = encode(snapshot);
    // 两个路径缓冲区在 Win32 调用期间保持有效；同目录重命名不允许覆盖已有文件。
    if unsafe {
        MoveFileExW(
            source.as_ptr(),
            destination.as_ptr(),
            MOVEFILE_WRITE_THROUGH,
        )
    } == 0
    {
        return Err(io::Error::last_os_error());
    }
    Ok(())
}

#[cfg(not(windows))]
fn publish_snapshot(temporary: &Path, snapshot: &Path) -> io::Result<()> {
    let directory = snapshot.parent().expect("snapshot directory");
    fs::rename(temporary, snapshot)?;
    // 路径可能刚创建，逐级刷新账号备份目录、备份根和其父目录的目录项。
    for parent in directory.ancestors().take(3) {
        fs::File::open(parent)?.sync_all()?;
    }
    Ok(())
}

fn sql_error(error: rusqlite::Error) -> String {
    error.to_string()
}

fn io_error(error: io::Error) -> String {
    error.to_string()
}
