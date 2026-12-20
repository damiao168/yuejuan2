use super::{
    crypto::master_key,
    paths::{db_path, with_store},
};
use rusqlite::Connection;
use std::{
    path::{Path, PathBuf},
    sync::{Mutex, MutexGuard, RwLock},
};
use tauri::AppHandle;
use zeroize::Zeroizing;

pub(crate) struct SessionStore {
    pub(super) root: PathBuf,
    pub(super) key: Zeroizing<[u8; 32]>,
    database: Mutex<Connection>,
    // 分块读写持共享锁，清理原件持独占锁；需要两个锁时先锁原件再锁数据库。
    pub(super) spool_files: RwLock<()>,
}

impl SessionStore {
    pub(super) fn open(root: &Path) -> Result<Self, String> {
        // 首次使用须先拿到密钥再创建数据库，不能把刚创建的空库误判为旧密文。
        let key = master_key(root)?;
        let database = open_connection_at(root)?;
        Ok(Self::from_parts(root, key, database))
    }

    pub(super) fn from_parts(root: &Path, key: Zeroizing<[u8; 32]>, database: Connection) -> Self {
        Self {
            root: root.to_path_buf(),
            key,
            database: Mutex::new(database),
            spool_files: RwLock::new(()),
        }
    }

    pub(super) fn database(&self) -> Result<MutexGuard<'_, Connection>, String> {
        self.database
            .lock()
            .map_err(|_| "durable database lock failed".into())
    }
}

pub(super) fn with_database<T>(
    app: &AppHandle,
    operation: impl FnOnce(&Path, &[u8; 32], &mut Connection) -> Result<T, String>,
) -> Result<T, String> {
    with_store(app, |store| {
        let mut database = store.database()?;
        operation(&store.root, &store.key, &mut database)
    })
}

pub(crate) fn open_connection_at(root: &Path) -> Result<Connection, String> {
    let conn = Connection::open(db_path(root)).map_err(sql_error)?;
    super::schema::initialize_schema(&conn)?;
    Ok(conn)
}

pub(crate) fn now_rfc3339() -> String {
    chrono::Utc::now().to_rfc3339()
}

pub(crate) fn sql_error(error: rusqlite::Error) -> String {
    error.to_string()
}
