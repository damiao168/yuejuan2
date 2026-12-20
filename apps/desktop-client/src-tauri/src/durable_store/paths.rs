use chrono::{DateTime, Utc};
use sha2::{Digest, Sha256};
use std::{
    fs,
    io::Write,
    path::{Path, PathBuf},
};
use std::{
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, LazyLock, Mutex, RwLock,
    },
    time::Instant,
};
use tauri::{AppHandle, Manager};

use super::{claim, connection::SessionStore};

struct ActiveScope {
    path_component: String,
    session_id: String,
    offline_lease: Option<OfflineLease>,
    cache: Mutex<ScopeCache>,
}

struct OfflineLease {
    expires_at: DateTime<Utc>,
    deadline: Instant,
    expired: AtomicBool,
}

impl OfflineLease {
    fn new(expires_at: DateTime<Utc>) -> Self {
        let now = Instant::now();
        let remaining = (expires_at - Utc::now()).to_std().unwrap_or_default();
        Self {
            expires_at,
            deadline: now.checked_add(remaining).unwrap_or(now),
            expired: AtomicBool::new(false),
        }
    }

    fn is_expired_at(&self, wall_clock: DateTime<Utc>, elapsed_clock: Instant) -> bool {
        // 单调时钟避免本机时间回拨延长租约；已观察到过期后，调回时钟也不能恢复授权。
        if wall_clock >= self.expires_at || elapsed_clock >= self.deadline {
            self.expired.store(true, Ordering::SeqCst);
        }
        self.expired.load(Ordering::SeqCst)
    }
}

#[derive(Default)]
struct ScopeCache {
    // 先关闭数据库并清零密钥，再释放目录租约，其他进程才能开始认领。
    store: Option<Arc<SessionStore>>,
    directory: Option<PreparedDirectory>,
}

struct PreparedDirectory {
    root: PathBuf,
    _lease: fs::File,
}

static ACTIVE_SCOPE: LazyLock<RwLock<Option<ActiveScope>>> = LazyLock::new(|| RwLock::new(None));
// 普通命令可以并发，切换账号、清除会话和旧数据认领要先等在途命令退出。
static OPERATION_LOCK: LazyLock<RwLock<()>> = LazyLock::new(|| RwLock::new(()));

#[cfg(test)]
pub(crate) static SESSION_TEST_LOCK: Mutex<()> = Mutex::new(());

pub(crate) fn bind_scope(server: &str, tenant_id: &str, actor_id: &str) -> Result<String, String> {
    bind_scope_with_expiry(server, tenant_id, actor_id, None)
}

pub(crate) fn bind_scope_with_expiry(
    server: &str,
    tenant_id: &str,
    actor_id: &str,
    valid_until: Option<DateTime<Utc>>,
) -> Result<String, String> {
    let scope = scope_path_component(server, tenant_id, actor_id)?;
    with_operation(|| install_scope(scope, valid_until))
}

#[cfg(windows)]
pub(crate) fn bind_offline_scope<T>(
    scope: String,
    validate_grant: impl FnOnce() -> Result<(DateTime<Utc>, T), String>,
) -> Result<(String, T), String> {
    // 同一进程内从读取授权到安装租约持有同一锁，避免已撤销的授权被并发解锁。
    with_operation(|| {
        let (expires, access) = validate_grant()?;
        Ok((install_scope(scope, Some(expires))?, access))
    })
}

pub(crate) fn with_operation<T>(
    operation: impl FnOnce() -> Result<T, String>,
) -> Result<T, String> {
    let _guard = OPERATION_LOCK
        .write()
        .map_err(|_| "session operation lock failed")?;
    operation()
}

fn install_scope(scope: String, valid_until: Option<DateTime<Utc>>) -> Result<String, String> {
    let session_id = uuid::Uuid::new_v4().to_string();
    *ACTIVE_SCOPE
        .write()
        .map_err(|_| "session scope lock failed")? = Some(ActiveScope {
        path_component: scope,
        session_id: session_id.clone(),
        offline_lease: valid_until.map(OfflineLease::new),
        cache: Mutex::new(ScopeCache::default()),
    });
    Ok(session_id)
}

pub(crate) fn scope_path_component(
    server: &str,
    tenant_id: &str,
    actor_id: &str,
) -> Result<String, String> {
    let url = url::Url::parse(server.trim()).map_err(|_| "invalid session server")?;
    if !matches!(url.scheme(), "https" | "http")
        || url.host_str().is_none()
        || !url.username().is_empty()
        || url.password().is_some()
        || url.query().is_some()
        || url.fragment().is_some()
    {
        return Err("invalid session server".into());
    }
    let tenant = uuid::Uuid::parse_str(tenant_id).map_err(|_| "invalid tenant ID")?;
    let actor = uuid::Uuid::parse_str(actor_id).map_err(|_| "invalid actor ID")?;
    let base_url = url.as_str().trim_end_matches('/');
    // 服务地址、租户和用户共同隔离本地目录；零字节分隔可避免不同字段拼接成相同输入。
    let digest = Sha256::digest(format!("{base_url}\0{tenant}\0{actor}").as_bytes());
    Ok(digest
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect::<String>())
}

pub(crate) fn clear_scope() -> Result<(), String> {
    with_operation(|| {
        *ACTIVE_SCOPE
            .write()
            .map_err(|_| "session scope lock failed")? = None;
        Ok(())
    })
}

/// 退出期间独占会话锁。过期或已清除的租约仍可清理凭据，已切换的账号保持原会话。
#[cfg(any(windows, test))]
pub(crate) fn clear_scope_with_cleanup(
    session_id: Option<&str>,
    expected_scope: &str,
    cleanup: impl FnOnce() -> Result<(), String>,
) -> Result<(), String> {
    with_operation(|| {
        let mut active = ACTIVE_SCOPE
            .write()
            .map_err(|_| "session scope lock failed")?;
        if active.as_ref().is_some_and(|scope| {
            Some(scope.session_id.as_str()) != session_id || scope.path_component != expected_scope
        }) {
            return Err("durable session changed; retry after login".into());
        }
        // 即使凭据清理失败，也要释放连接并清零旧会话密钥；下一次可以继续清理。
        *active = None;
        drop(active);
        cleanup()
    })
}

pub(crate) fn with_session<T>(
    session_id: &str,
    operation: impl FnOnce() -> Result<T, String>,
) -> Result<T, String> {
    let _guard = OPERATION_LOCK
        .read()
        .map_err(|_| "session operation lock failed")?;
    validate_session(session_id)?;
    operation()
}

pub(crate) fn with_exclusive_session<T>(
    session_id: &str,
    operation: impl FnOnce() -> Result<T, String>,
) -> Result<T, String> {
    with_operation(|| {
        validate_session(session_id)?;
        operation()
    })
}

fn validate_session(session_id: &str) -> Result<(), String> {
    let active = ACTIVE_SCOPE
        .read()
        .map_err(|_| "session scope lock failed")?;
    if active.as_ref().map(|scope| scope.session_id.as_str()) != Some(session_id) {
        return Err("durable session changed; retry after login".into());
    }
    // 离线授权只决定本机解密；每次原生读写都检查有效期，前端定时器不能延长已过期的租约。
    if active
        .as_ref()
        .and_then(|scope| scope.offline_lease.as_ref())
        .is_some_and(|lease| lease.is_expired_at(Utc::now(), Instant::now()))
    {
        return Err("本机离线授权已过期，请联网登录后续期。".into());
    }
    Ok(())
}

#[cfg(windows)]
pub(crate) fn with_online_session<T>(
    session_id: &str,
    operation: impl FnOnce() -> Result<T, String>,
) -> Result<T, String> {
    with_session(session_id, || {
        let active = ACTIVE_SCOPE
            .read()
            .map_err(|_| "session scope lock failed")?;
        if active
            .as_ref()
            .is_some_and(|scope| scope.offline_lease.is_some())
        {
            // 离线租约只允许读取和保存本机数据，不能凭自身续期或写入在线登录密码。
            return Err("本机离线授权不能保存在线登录信息或续期。".into());
        }
        drop(active);
        operation()
    })
}

// 这里有意采取保守判断。只要 SQLite 存储或受控暂存资产
// 已经存在，密钥缺失就不能视为首次启动。
// 应要求恢复凭据管理器条目，
// 而不是创建无法解密现有证据的新密钥。
pub(crate) fn durable_data_exists(root: &Path) -> Result<bool, String> {
    let database = db_path(root);
    if database.exists() {
        return Ok(true);
    }
    let spool = spool_path(root);
    let mut entries = fs::read_dir(&spool).map_err(|error| error.to_string())?;
    Ok(entries
        .next()
        .transpose()
        .map_err(|error| error.to_string())?
        .is_some())
}

pub(crate) fn legacy_store_exists(data_dir: &Path) -> Result<bool, String> {
    let legacy = legacy_root(data_dir);
    if !legacy.exists() {
        return Ok(false);
    }
    if db_path(&legacy).exists() {
        return Ok(true);
    }
    let spool = spool_path(&legacy);
    if !spool.exists() {
        return Ok(false);
    }
    Ok(fs::read_dir(spool)
        .map_err(|error| error.to_string())?
        .next()
        .is_some())
}

pub(crate) fn legacy_root(data_dir: &Path) -> PathBuf {
    data_dir.join("durable-store-v1")
}

pub(crate) fn active_scope_path_component() -> Result<String, String> {
    with_active_scope(|scope| Ok(scope.path_component.clone()))
}

fn with_active_scope<T>(
    operation: impl FnOnce(&ActiveScope) -> Result<T, String>,
) -> Result<T, String> {
    let active = ACTIVE_SCOPE
        .read()
        .map_err(|_| "session scope lock failed")?;
    let scope = active
        .as_ref()
        .ok_or("log in before accessing durable local records")?;
    operation(scope)
}

pub(crate) fn store_root(app: &AppHandle) -> Result<PathBuf, String> {
    let data_dir = app
        .path()
        .app_data_dir()
        .map_err(|error| error.to_string())?;
    with_active_scope(|scope| {
        let mut cache = scope
            .cache
            .lock()
            .map_err(|_| "durable cache lock failed")?;
        Ok(cache
            .prepare(&data_dir, &scope.path_component)?
            .to_path_buf())
    })
}

/// 调用者须持有已校验的会话操作锁，切换或清除账号会等回调释放连接和密钥。
pub(super) fn with_store<T>(
    app: &AppHandle,
    operation: impl FnOnce(&SessionStore) -> Result<T, String>,
) -> Result<T, String> {
    let data_dir = app
        .path()
        .app_data_dir()
        .map_err(|error| error.to_string())?;
    with_store_at(&data_dir, operation)
}

fn with_store_at<T>(
    data_dir: &Path,
    operation: impl FnOnce(&SessionStore) -> Result<T, String>,
) -> Result<T, String> {
    let store = with_active_scope(|scope| {
        let mut cache = scope
            .cache
            .lock()
            .map_err(|_| "durable cache lock failed")?;
        if let Some(store) = &cache.store {
            return Ok(Arc::clone(store));
        }
        // 绑定先交付租约。取密钥和开库要等旧数据认领恢复，失败时允许下一次命令重试。
        let root = cache.prepare(data_dir, &scope.path_component)?;
        let store = Arc::new(SessionStore::open(root)?);
        cache.store = Some(Arc::clone(&store));
        Ok(store)
    })?;
    operation(&store)
}

impl ScopeCache {
    fn prepare(&mut self, data_dir: &Path, scope: &str) -> Result<&Path, String> {
        if self.directory.is_none() {
            self.directory = Some(prepare_directory(data_dir, scope)?);
        }
        Ok(&self
            .directory
            .as_ref()
            .expect("account directory initialized")
            .root)
    }
}

/// 仅在认领命令持有会话写锁时调用，释放连接及目录租约后才能移动空目录。
#[cfg(windows)]
pub(crate) fn drop_cache_for_claim() -> Result<(), String> {
    with_active_scope(|scope| {
        *scope
            .cache
            .lock()
            .map_err(|_| "durable cache lock failed")? = ScopeCache::default();
        Ok(())
    })
}

fn prepare_directory(data_dir: &Path, scope: &str) -> Result<PreparedDirectory, String> {
    let lease = open_account_lease(data_dir, scope)?;
    // 共享租约允许同账号的多个进程运行。需要移动目录时先升级为独占，避免其它进程继续使用旧库。
    loop {
        lease.try_lock_shared().map_err(account_lease_error)?;
        if !claim::pending_claim_for_scope(data_dir, scope)? {
            break;
        }
        lease.unlock().map_err(|error| error.to_string())?;
        lease.try_lock().map_err(account_lease_error)?;
        claim::recover_pending_claim(data_dir, scope)?;
        lease.unlock().map_err(|error| error.to_string())?;
    }
    let root = account_root(data_dir, scope);
    fs::create_dir_all(spool_path(&root)).map_err(|error| error.to_string())?;
    reject_symbolic_path(&root)?;
    reject_symbolic_path(&spool_path(&root))?;
    Ok(PreparedDirectory {
        root,
        _lease: lease,
    })
}

pub(crate) fn open_account_lease(data_dir: &Path, scope: &str) -> Result<fs::File, String> {
    let accounts = data_dir.join("durable-store-v2").join("accounts");
    fs::create_dir_all(&accounts).map_err(|error| error.to_string())?;
    reject_symbolic_path(&accounts)?;
    // 锁文件放在账号目录外，认领和账号目录更换前后使用同一把锁。
    let path = accounts.join(format!(".session-{scope}.lock"));
    reject_symbolic_path(&path)?;
    fs::OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .truncate(false)
        .open(path)
        .map_err(|error| error.to_string())
}

pub(crate) fn account_lease_error(error: fs::TryLockError) -> String {
    match error {
        fs::TryLockError::WouldBlock => {
            "该账号的本机存储正由另一个客户端使用或认领，请关闭另一客户端后重试。".into()
        }
        fs::TryLockError::Error(error) => error.to_string(),
    }
}

pub(crate) fn account_root(data_dir: &Path, scope: &str) -> PathBuf {
    data_dir
        .join("durable-store-v2")
        .join("accounts")
        .join(scope)
}

pub(crate) fn db_path(root: &Path) -> PathBuf {
    root.join("offline.sqlite3")
}
pub(crate) fn spool_path(root: &Path) -> PathBuf {
    root.join("spool")
}

pub(crate) fn ensure_controlled_path(root: &Path, path: &Path) -> Result<(), String> {
    let canonical_root = root.canonicalize().map_err(|error| error.to_string())?;
    let canonical_path = path.canonicalize().map_err(|error| error.to_string())?;
    if !canonical_path.starts_with(spool_path(&canonical_root)) {
        return Err("refusing to access a spool path outside the durable store".into());
    }
    reject_symbolic_path(&canonical_path)
}

pub(crate) fn write_new_private_file(path: &Path, bytes: &[u8]) -> Result<(), String> {
    // 只允许创建新文件，写完并刷新到磁盘后再返回，避免覆盖原件或提前确认落盘。
    reject_symbolic_path(path)?;
    let mut file = fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .open(path)
        .map_err(|error| error.to_string())?;
    let result = file.write_all(bytes).and_then(|()| file.sync_all());
    if result.is_err() {
        // 只有创建成功后才清理失败写入，避免删除已存在的另一次尝试。
        drop(file);
        let _ = fs::remove_file(path);
    }
    result.map_err(|error| error.to_string())
}

pub(crate) fn reject_symbolic_path(path: &Path) -> Result<(), String> {
    if fs::symlink_metadata(path)
        .map(|metadata| metadata.file_type().is_symlink())
        .unwrap_or(false)
    {
        return Err("refusing to access a symbolic durable storage path".into());
    }
    Ok(())
}

#[cfg(test)]
#[path = "session_cache_tests.rs"]
mod tests;
