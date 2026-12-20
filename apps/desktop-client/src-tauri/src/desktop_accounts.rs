//! 用服务地址、租户 UUID 和账号 UUID 隔离保存的密码与离线授权。
//! SQLite 只记录供登录页选择账号的身份信息；密码和离线授权留在 Windows 凭据库。

use crate::{durable_store::offline_access::OfflineAccess, StoredDesktopCredentials};
use serde::{Deserialize, Serialize};
use tauri::AppHandle;

#[cfg(not(windows))]
pub(crate) const UNAVAILABLE: &str = "本机账号存储仅支持 Windows 系统凭据库。";

#[derive(Clone, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct DesktopAccountScope {
    pub server: String,
    pub tenant_id: String,
    pub actor_id: String,
}

#[cfg(windows)]
impl DesktopAccountScope {
    pub(crate) fn key(&self) -> Result<String, String> {
        crate::validate_server_url(&self.server)?;
        crate::durable_store::paths::scope_path_component(
            &self.server,
            &self.tenant_id,
            &self.actor_id,
        )
    }
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub(crate) struct RememberedDesktopAccount {
    id: String,
    server_url: String,
    tenant_code: String,
    username: String,
    scope: Option<DesktopAccountScope>,
    saved_login: bool,
    offline_access: Option<OfflineAccess>,
}

#[derive(Deserialize)]
#[serde(untagged)]
pub(crate) enum AccountReference {
    Indexed { id: String },
    Scoped(DesktopAccountScope),
}

#[tauri::command]
pub(crate) fn list_desktop_accounts(
    app: AppHandle,
) -> Result<Vec<RememberedDesktopAccount>, String> {
    #[cfg(windows)]
    {
        return windows::open(&app)?.list();
    }
    #[cfg(not(windows))]
    {
        let _ = app;
        Err(UNAVAILABLE.into())
    }
}

#[tauri::command]
pub(crate) fn load_desktop_credentials(
    app: AppHandle,
    id: String,
) -> Result<Option<StoredDesktopCredentials>, String> {
    #[cfg(windows)]
    {
        return windows::open(&app)?.load_login(&id);
    }
    #[cfg(not(windows))]
    {
        let _ = (app, id);
        Err(UNAVAILABLE.into())
    }
}

#[tauri::command]
pub(crate) fn save_desktop_credentials(
    app: AppHandle,
    credentials: StoredDesktopCredentials,
    scope: DesktopAccountScope,
    session_id: String,
    migrate_legacy: bool,
) -> Result<(), String> {
    #[cfg(windows)]
    {
        credentials.validate()?;
        let key = scope.key()?;
        return crate::durable_store::paths::with_online_session(&session_id, || {
            if key != crate::durable_store::paths::active_scope_path_component()? {
                return Err("登录身份已变化，未保存系统凭据。".into());
            }
            windows::open(&app)?.save_login(&scope, &credentials, migrate_legacy)
        });
    }
    #[cfg(not(windows))]
    {
        let _ = (app, credentials, scope, session_id, migrate_legacy);
        Err(UNAVAILABLE.into())
    }
}

#[tauri::command]
pub(crate) fn delete_desktop_credentials(
    app: AppHandle,
    account: AccountReference,
    session_id: Option<String>,
    verified_credentials: Option<StoredDesktopCredentials>,
) -> Result<(), String> {
    #[cfg(windows)]
    {
        use crate::durable_store::paths::{active_scope_path_component, with_online_session};
        return match (session_id, verified_credentials) {
            (Some(session_id), verified_credentials) => with_online_session(&session_id, || {
                let AccountReference::Scoped(ref scope) = account else {
                    return Err("未提供当前登录账号的作用域。".into());
                };
                if scope.key()? != active_scope_path_component()? {
                    return Err("登录身份已变化，未清除系统凭据。".into());
                }
                windows::open(&app)?.delete_login(&account, verified_credentials.as_ref())
            }),
            (None, None) => windows::open(&app)?.delete_login(&account, None),
            (None, Some(_)) => Err("清除旧版凭据需要当前在线会话。".into()),
        };
    }
    #[cfg(not(windows))]
    {
        let _ = (app, account, session_id, verified_credentials);
        Err(UNAVAILABLE.into())
    }
}

#[cfg(windows)]
pub(crate) use windows::open;

#[cfg(windows)]
mod windows {
    use super::*;
    use chrono::Utc;
    use rusqlite::{params, Connection, OptionalExtension, TransactionBehavior};
    use serde::de::DeserializeOwned;
    use std::{fs, path::Path, time::Duration};
    use tauri::Manager;
    use zeroize::Zeroizing;

    const SERVICE: &str = "com.edugrade.enterprise.desktop";
    const LEGACY_LOGIN: &str = "desktop-auto-login";
    const LEGACY_GRANT: &str = "desktop-local-offline-access-v1";
    const LOGIN_PREFIX: &str = "desktop-auto-login-v2-";
    const GRANT_PREFIX: &str = "desktop-local-offline-access-v2-";
    const LEGACY_ID: &str = "legacy";

    pub(crate) struct AccountStore<'a> {
        db: Connection,
        service: &'a str,
    }

    pub(crate) fn open(app: &AppHandle) -> Result<AccountStore<'static>, String> {
        let root = app.path().app_data_dir().map_err(db_error)?;
        fs::create_dir_all(&root).map_err(db_error)?;
        AccountStore::open(&root.join("remembered-accounts-v1.sqlite3"), SERVICE)
    }

    impl<'a> AccountStore<'a> {
        fn open(path: &Path, service: &'a str) -> Result<Self, String> {
            crate::durable_store::paths::reject_symbolic_path(path)?;
            let db = Connection::open(path).map_err(db_error)?;
            db.busy_timeout(Duration::from_secs(5)).map_err(db_error)?;
            db.execute_batch(
                "CREATE TABLE IF NOT EXISTS remembered_account (
                    id TEXT PRIMARY KEY,
                    server TEXT NOT NULL,
                    tenant_id TEXT NOT NULL,
                    actor_id TEXT NOT NULL,
                    tenant_code TEXT NOT NULL,
                    username TEXT NOT NULL
                );
                CREATE TABLE IF NOT EXISTS revoked_offline_access (
                    id TEXT PRIMARY KEY
                )",
            )
            .map_err(db_error)?;
            Ok(Self { db, service })
        }

        fn entry(service: &str, name: &str) -> Result<keyring::Entry, String> {
            keyring::Entry::new(service, name).map_err(db_error)
        }

        // 先提交身份索引，再写系统凭据。中途退出只会留下未启用的索引行，不会留下无法列出或清除的新凭据。
        fn register(
            &self,
            scope: &DesktopAccountScope,
            tenant_code: &str,
            username: &str,
            refresh_hint: bool,
        ) -> Result<String, String> {
            let id = scope.key()?;
            self.db
                .execute(
                    "INSERT INTO remembered_account VALUES (?1, ?2, ?3, ?4, ?5, ?6)
                     ON CONFLICT(id) DO UPDATE SET tenant_code=excluded.tenant_code,
                         username=excluded.username WHERE ?7",
                    params![
                        id,
                        scope.server,
                        scope.tenant_id,
                        scope.actor_id,
                        tenant_code,
                        username,
                        refresh_hint
                    ],
                )
                .map_err(db_error)?;
            Ok(id)
        }

        fn with_write_lock<T>(
            &mut self,
            action: impl FnOnce(&Connection, &str) -> Result<T, String>,
        ) -> Result<T, String> {
            // SQLite 写锁让两个应用进程串行修改凭据。进程异常退出后，由系统释放锁。
            let txn = self
                .db
                .transaction_with_behavior(TransactionBehavior::Immediate)
                .map_err(db_error)?;
            let result = action(&txn, self.service)?;
            txn.commit().map_err(db_error)?;
            Ok(result)
        }

        fn require_registered(db: &Connection, id: &str) -> Result<(), String> {
            if get_account(db, id)?.is_none() {
                return Err("本机账号已被清除，请重试。".into());
            }
            Ok(())
        }

        pub(crate) fn list(&mut self) -> Result<Vec<RememberedDesktopAccount>, String> {
            self.migrate_legacy_grant(None)?;
            self.with_write_lock(|db, service| {
                let mut query = db
                    .prepare(
                        "SELECT id, server, tenant_id, actor_id, tenant_code, username
                              FROM remembered_account ORDER BY server, tenant_code, username, id",
                    )
                    .map_err(db_error)?;
                let rows = query.query_map([], account_row).map_err(db_error)?;
                let mut accounts = Vec::new();
                for row in rows {
                    let mut account = row.map_err(db_error)?;
                    validate_index(&account)?;
                    account.saved_login = exists(&Self::entry(
                        service,
                        &format!("{LOGIN_PREFIX}{}", account.id),
                    )?)?;
                    if let Some(scope) = &account.scope {
                        account.offline_access = read_grant_for(db, service, scope)?;
                    }
                    if account.saved_login || account.offline_access.is_some() {
                        accounts.push(account);
                    }
                }
                if let Some(legacy) = read_legacy_login(service)? {
                    accounts.push(RememberedDesktopAccount {
                        id: LEGACY_ID.into(),
                        server_url: legacy.server_url.clone(),
                        tenant_code: legacy.tenant_code.clone(),
                        username: legacy.username.clone(),
                        scope: None,
                        saved_login: true,
                        offline_access: None,
                    });
                }
                Ok(accounts)
            })
        }

        pub(crate) fn load_login(
            &mut self,
            id: &str,
        ) -> Result<Option<StoredDesktopCredentials>, String> {
            self.with_write_lock(|db, service| {
                if id == LEGACY_ID {
                    return read_legacy_login(service);
                }
                let Some(account) = get_account(db, id)? else {
                    return Ok(None);
                };
                validate_index(&account)?;
                let entry = Self::entry(service, &format!("{LOGIN_PREFIX}{id}"))?;
                let Some(credentials) = read_current::<StoredDesktopCredentials>(&entry)? else {
                    return Ok(None);
                };
                credentials.validate()?;
                if !same_server(&account.server_url, &credentials.server_url)? {
                    return Err("保存的凭据与所选学校服务器不一致。".into());
                }
                Ok(Some(credentials))
            })
        }

        pub(crate) fn save_login(
            &mut self,
            scope: &DesktopAccountScope,
            credentials: &StoredDesktopCredentials,
            migrate_legacy: bool,
        ) -> Result<(), String> {
            if !same_server(&scope.server, &credentials.server_url)? {
                return Err("保存的凭据与已登录学校服务器不一致。".into());
            }
            let id = self.register(
                scope,
                credentials.tenant_code.trim(),
                credentials.username.trim(),
                !migrate_legacy,
            )?;
            self.with_write_lock(|db, service| {
                Self::require_registered(db, &id)?;
                if migrate_legacy {
                    // 旧版密码没有账号 UUID；只有刚用同一份旧凭据认证成功，才可删除旧条目。
                    let entry = Self::entry(service, &format!("{LOGIN_PREFIX}{id}"))?;
                    let entry_exists = exists(&entry)?;
                    let Some(legacy) = read_legacy_login(service)? else {
                        return if entry_exists {
                            Ok(())
                        } else {
                            Err("待迁移的旧版登录凭据已被清除。".into())
                        };
                    };
                    if !same_login(&legacy, credentials)? {
                        return Err("待迁移的旧版登录凭据已变化，请重新选择该账号。".into());
                    }
                    if !entry_exists {
                        write_current(&entry, credentials)?;
                    }
                    return remove(&Self::entry(service, LEGACY_LOGIN)?);
                }
                write_current(
                    &Self::entry(service, &format!("{LOGIN_PREFIX}{id}"))?,
                    credentials,
                )
            })
        }

        pub(crate) fn delete_login(
            &mut self,
            account: &AccountReference,
            verified_credentials: Option<&StoredDesktopCredentials>,
        ) -> Result<(), String> {
            self.with_write_lock(|db, service| {
                let id = match account {
                    AccountReference::Indexed { id } if id == LEGACY_ID => {
                        return remove(&Self::entry(service, LEGACY_LOGIN)?);
                    }
                    AccountReference::Indexed { id } if get_account(db, id)?.is_some() => {
                        id.clone()
                    }
                    AccountReference::Indexed { .. } => return Ok(()),
                    AccountReference::Scoped(scope) => {
                        if let Some(credentials) = verified_credentials {
                            credentials.validate()?;
                            if !same_server(&scope.server, &credentials.server_url)? {
                                return Err("登录信息与当前学校服务器不一致。".into());
                            }
                        }
                        scope.key()?
                    }
                };
                remove(&Self::entry(service, &format!("{LOGIN_PREFIX}{id}"))?)?;
                if let Some(credentials) = verified_credentials {
                    if let Some(legacy) = read_legacy_login(service)? {
                        // 登录请求进行时旧条目可能被替换，只清除刚用于认证的同一份凭据。
                        if same_login(&legacy, credentials)? {
                            remove(&Self::entry(service, LEGACY_LOGIN)?)?;
                        }
                    }
                }
                prune(db, service, &id)
            })
        }

        fn migrate_legacy_grant(
            &mut self,
            expected: Option<&DesktopAccountScope>,
        ) -> Result<(), String> {
            let legacy = self.with_write_lock(|_, service| {
                read_legacy_grant(&Self::entry(service, LEGACY_GRANT)?)
            })?;
            let Some(access) = legacy else {
                return Ok(());
            };
            if access.validate_at(Utc::now()).is_err() {
                return Ok(());
            }
            let scope = access.scope();
            if let Some(expected) = expected {
                if expected.key()? != scope.key()? {
                    return Ok(());
                }
            }
            let id = self.register(&scope, &access.tenant_code, &access.username, false)?;
            self.with_write_lock(|db, service| {
                let legacy_entry = Self::entry(service, LEGACY_GRANT)?;
                let Some(latest) = read_legacy_grant(&legacy_entry)? else {
                    return Ok(());
                };
                if latest.scope().key()? != id || latest.validate_at(Utc::now()).is_err() {
                    return Ok(());
                }
                Self::require_registered(db, &id)?;
                if grant_revoked(db, &id)? {
                    return remove(&legacy_entry);
                }
                let entry = Self::entry(service, &format!("{GRANT_PREFIX}{id}"))?;
                // 已存在的账号授权可能比旧授权更新；只迁移一次，也不因迁移而延长有效期。
                if !exists(&entry)? {
                    write_current(&entry, &latest)?;
                }
                remove(&legacy_entry)
            })
        }

        pub(crate) fn write_grant(&mut self, access: &OfflineAccess) -> Result<(), String> {
            let id = self.register(
                &access.scope(),
                &access.tenant_code,
                &access.username,
                false,
            )?;
            self.with_write_lock(|db, service| {
                Self::require_registered(db, &id)?;
                write_current(
                    &Self::entry(service, &format!("{GRANT_PREFIX}{id}"))?,
                    access,
                )?;
                db.execute("DELETE FROM revoked_offline_access WHERE id=?1", [&id])
                    .map_err(db_error)?;
                Ok(())
            })
        }

        pub(crate) fn read_grant(
            &mut self,
            scope: &DesktopAccountScope,
        ) -> Result<Option<OfflineAccess>, String> {
            self.migrate_legacy_grant(Some(scope))?;
            self.with_write_lock(|db, service| read_grant_for(db, service, scope))
        }

        pub(crate) fn delete_grant(&mut self, scope: &DesktopAccountScope) -> Result<(), String> {
            let id = scope.key()?;
            // 先提交撤销标记，凭据库删除失败或进程中断后，重启也不能读取残留授权。
            self.mark_grant_revoked(&id)?;
            self.with_write_lock(|db, service| {
                if !grant_revoked(db, &id)? {
                    // 另一个进程已完成新的在线授权，不能清除比这次撤销更新的凭据。
                    return Ok(());
                }
                let legacy = Self::entry(service, LEGACY_GRANT)?;
                if let Some(access) = read_legacy_grant(&legacy)? {
                    if access.scope().key().as_deref() == Ok(id.as_str()) {
                        remove(&legacy)?;
                    }
                }
                // 优先撤销匹配的旧授权，避免新授权删除后，尚未迁移的旧授权又恢复本账号的访问。
                remove(&Self::entry(service, &format!("{GRANT_PREFIX}{id}"))?)?;
                prune(db, service, &id)
            })
        }

        fn mark_grant_revoked(&mut self, id: &str) -> Result<(), String> {
            self.with_write_lock(|db, _| {
                db.execute(
                    "INSERT OR IGNORE INTO revoked_offline_access VALUES (?1)",
                    [id],
                )
                .map_err(db_error)?;
                Ok(())
            })
        }
    }

    fn account_row(row: &rusqlite::Row<'_>) -> rusqlite::Result<RememberedDesktopAccount> {
        let server_url: String = row.get(1)?;
        Ok(RememberedDesktopAccount {
            id: row.get(0)?,
            server_url: server_url.clone(),
            tenant_code: row.get(4)?,
            username: row.get(5)?,
            scope: Some(DesktopAccountScope {
                server: server_url,
                tenant_id: row.get(2)?,
                actor_id: row.get(3)?,
            }),
            saved_login: false,
            offline_access: None,
        })
    }

    fn get_account(db: &Connection, id: &str) -> Result<Option<RememberedDesktopAccount>, String> {
        db.query_row(
            "SELECT id, server, tenant_id, actor_id, tenant_code, username FROM remembered_account WHERE id=?1",
            [id],
            account_row,
        )
        .optional()
        .map_err(db_error)
    }

    fn validate_index(account: &RememberedDesktopAccount) -> Result<(), String> {
        let scope = account.scope.as_ref().ok_or("本机账号索引无效。")?;
        if scope.key()? != account.id {
            return Err("本机账号索引与保存凭据的作用域不一致。".into());
        }
        Ok(())
    }

    fn prune(db: &Connection, service: &str, id: &str) -> Result<(), String> {
        if !exists(&AccountStore::entry(
            service,
            &format!("{LOGIN_PREFIX}{id}"),
        )?)? && !exists(&AccountStore::entry(
            service,
            &format!("{GRANT_PREFIX}{id}"),
        )?)? {
            db.execute("DELETE FROM remembered_account WHERE id=?1", [id])
                .map_err(db_error)?;
        }
        Ok(())
    }

    fn read_legacy_login(service: &str) -> Result<Option<StoredDesktopCredentials>, String> {
        let credentials =
            read_legacy::<StoredDesktopCredentials>(&AccountStore::entry(service, LEGACY_LOGIN)?)?;
        if let Some(credentials) = &credentials {
            credentials.validate()?;
        }
        Ok(credentials)
    }

    fn read_legacy_grant(entry: &keyring::Entry) -> Result<Option<OfflineAccess>, String> {
        // 损坏的旧授权无法定位所属账号，不应阻止删除有明确范围的新授权。
        Ok(absence(entry.get_password())?
            .and_then(|payload| serde_json::from_str(&Zeroizing::new(payload)).ok()))
    }

    fn read_grant_for(
        db: &Connection,
        service: &str,
        scope: &DesktopAccountScope,
    ) -> Result<Option<OfflineAccess>, String> {
        let id = scope.key()?;
        if grant_revoked(db, &id)? || get_account(db, &id)?.is_none() {
            return Ok(None);
        }
        let entry = AccountStore::entry(service, &format!("{GRANT_PREFIX}{id}"))?;
        let Some(access) = read_current::<OfflineAccess>(&entry)? else {
            return Ok(None);
        };
        access.validate_identity(&scope.server, &scope.tenant_id, &scope.actor_id)?;
        if access.validate_at(Utc::now()).is_err() {
            return Ok(None);
        }
        Ok(Some(access))
    }

    fn grant_revoked(db: &Connection, id: &str) -> Result<bool, String> {
        db.query_row(
            "SELECT EXISTS(SELECT 1 FROM revoked_offline_access WHERE id=?1)",
            [id],
            |row| row.get(0),
        )
        .map_err(db_error)
    }

    fn same_login(
        left: &StoredDesktopCredentials,
        right: &StoredDesktopCredentials,
    ) -> Result<bool, String> {
        Ok(same_server(&left.server_url, &right.server_url)?
            && left.tenant_code.trim() == right.tenant_code.trim()
            && left.username.trim() == right.username.trim()
            && left.password == right.password)
    }

    fn same_server(left: &str, right: &str) -> Result<bool, String> {
        let left = url::Url::parse(left.trim()).map_err(db_error)?;
        let right = url::Url::parse(right.trim()).map_err(db_error)?;
        Ok(left.as_str().trim_end_matches('/') == right.as_str().trim_end_matches('/'))
    }

    fn exists(entry: &keyring::Entry) -> Result<bool, String> {
        absence(entry.get_attributes()).map(|value| value.is_some())
    }

    fn remove(entry: &keyring::Entry) -> Result<(), String> {
        absence(entry.delete_credential()).map(|_| ())
    }

    fn absence<T>(result: keyring::Result<T>) -> Result<Option<T>, String> {
        match result {
            Ok(value) => Ok(Some(value)),
            Err(keyring::Error::NoEntry) => Ok(None),
            Err(error) => Err(db_error(error)),
        }
    }

    fn read_legacy<T: DeserializeOwned>(entry: &keyring::Entry) -> Result<Option<T>, String> {
        absence(entry.get_password())?
            .map(|payload| parse(Zeroizing::new(payload).as_bytes()))
            .transpose()
    }

    fn read_current<T: DeserializeOwned>(entry: &keyring::Entry) -> Result<Option<T>, String> {
        absence(entry.get_secret())?
            .map(|payload| parse(&Zeroizing::new(payload)))
            .transpose()
    }

    fn parse<T: DeserializeOwned>(payload: &[u8]) -> Result<T, String> {
        serde_json::from_slice(payload).map_err(|_| "本机系统凭据损坏，请清除后重新登录。".into())
    }

    fn write_current<T: Serialize>(entry: &keyring::Entry, value: &T) -> Result<(), String> {
        let payload = Zeroizing::new(serde_json::to_vec(value).map_err(db_error)?);
        entry.set_secret(&payload).map_err(db_error)
    }

    fn db_error(error: impl std::fmt::Display) -> String {
        error.to_string()
    }

    #[cfg(test)]
    mod tests {
        use super::*;

        struct Fixture {
            root: std::path::PathBuf,
            service: String,
            scopes: Vec<String>,
            _native_test: std::sync::MutexGuard<'static, ()>,
        }

        impl Fixture {
            fn new() -> Self {
                // 真实 Windows 凭据库在并行测试中会乱序返回。让每组写入、核对和清理共用测试锁。
                let native_test = crate::durable_store::paths::SESSION_TEST_LOCK
                    .lock()
                    .unwrap();
                let id = uuid::Uuid::new_v4();
                let root = std::env::temp_dir().join(format!("edugrade-remembered-{id}"));
                fs::create_dir(&root).expect("isolated account index");
                Self {
                    root,
                    service: format!("com.edugrade.enterprise.desktop.tests.{id}"),
                    scopes: Vec::new(),
                    _native_test: native_test,
                }
            }

            fn scope(&mut self, server: &str, tenant: &str, actor: &str) -> DesktopAccountScope {
                let scope = DesktopAccountScope {
                    server: server.into(),
                    tenant_id: tenant.into(),
                    actor_id: actor.into(),
                };
                self.scopes.push(scope.key().expect("fixture scope"));
                scope
            }

            fn index(&self) -> std::path::PathBuf {
                self.root.join("remembered.sqlite3")
            }

            fn open(&self) -> AccountStore<'_> {
                AccountStore::open(&self.index(), &self.service).expect("open account index")
            }

            fn legacy(&self, name: &str, value: &impl Serialize) {
                AccountStore::entry(&self.service, name)
                    .expect("isolated legacy fixture")
                    .set_password(&serde_json::to_string(value).expect("legacy payload"))
                    .expect("write legacy credential");
            }
        }

        impl Drop for Fixture {
            fn drop(&mut self) {
                for name in [LEGACY_LOGIN, LEGACY_GRANT]
                    .map(String::from)
                    .into_iter()
                    .chain(self.scopes.iter().flat_map(|id| {
                        [format!("{LOGIN_PREFIX}{id}"), format!("{GRANT_PREFIX}{id}")]
                    }))
                {
                    if let Ok(entry) = AccountStore::entry(&self.service, &name) {
                        let _ = entry.delete_credential();
                    }
                }
                let _ = fs::remove_file(self.index());
                let _ = fs::remove_dir(&self.root);
            }
        }

        const TENANT_A: &str = "11111111-1111-4111-8111-111111111111";
        const TENANT_B: &str = "22222222-2222-4222-8222-222222222222";
        const ACTOR_A: &str = "33333333-3333-4333-8333-333333333333";
        const ACTOR_B: &str = "44444444-4444-4444-8444-444444444444";
        const SERVER_A: &str = "https://school.example/api";
        const SERVER_B: &str = "https://other.example/api";

        fn login(scope: &DesktopAccountScope, password: &str) -> StoredDesktopCredentials {
            StoredDesktopCredentials {
                server_url: scope.server.clone(),
                tenant_code: "demo".into(),
                username: "teacher".into(),
                password: password.into(),
            }
        }

        fn grant(scope: &DesktopAccountScope) -> OfflineAccess {
            let now = Utc::now();
            OfflineAccess {
                server: scope.server.clone(),
                tenant_id: scope.tenant_id.clone(),
                actor_id: scope.actor_id.clone(),
                tenant_code: "demo".into(),
                username: "teacher".into(),
                display_name: "教师".into(),
                authorized_at: now.to_rfc3339(),
                expires_at: (now + chrono::Duration::hours(1)).to_rfc3339(),
            }
        }

        #[test]
        fn windows_credentials_keep_server_tenant_and_actor_namespaces_after_restart() {
            // 同一个系统用户下，学校代码与登录名相同的四个条目仍按三个身份字段隔离。
            let mut fixture = Fixture::new();
            let scope = fixture.scope(SERVER_A, TENANT_A, ACTOR_A);
            let actor = fixture.scope(SERVER_A, TENANT_A, ACTOR_B);
            let tenant = fixture.scope(SERVER_A, TENANT_B, ACTOR_A);
            let server = fixture.scope(SERVER_B, TENANT_A, ACTOR_A);
            let accounts = [
                (&scope, "synthetic-password-scope"),
                (&actor, "synthetic-password-actor"),
                (&tenant, "synthetic-password-tenant"),
                (&server, "synthetic-password-server"),
            ];
            {
                let mut store = fixture.open();
                for (scope, password) in accounts {
                    store
                        .save_login(scope, &login(scope, password), false)
                        .unwrap();
                    store.write_grant(&grant(scope)).unwrap();
                }
            }
            let mut reopened = fixture.open();
            let listed = reopened.list().unwrap();
            assert_eq!(listed.len(), 4);
            for account in &listed {
                assert!(account.saved_login, "account {} password flag", account.id);
                assert!(
                    account.offline_access.is_some(),
                    "account {} grant flag",
                    account.id
                );
            }
            let ui_metadata = serde_json::to_string(&listed).unwrap();
            let sqlite_metadata =
                String::from_utf8_lossy(&fs::read(fixture.index()).unwrap()).into_owned();
            for (account, password) in accounts {
                assert!(!ui_metadata.contains(password));
                assert!(!sqlite_metadata.contains(password));
                let stored = reopened
                    .load_login(&account.key().unwrap())
                    .unwrap()
                    .unwrap();
                assert_eq!(stored.password, password);
            }

            reopened
                .delete_login(&AccountReference::Scoped(scope.clone()), None)
                .unwrap();
            reopened.delete_grant(&scope).unwrap();
            assert!(reopened.read_grant(&scope).unwrap().is_none());
            assert!(reopened
                .load_login(&scope.key().unwrap())
                .unwrap()
                .is_none());
            assert_eq!(reopened.list().unwrap().len(), 3);
            assert!(reopened.read_grant(&actor).unwrap().is_some());
        }

        #[test]
        fn windows_legacy_credentials_migrate_only_with_matching_identity_and_keep_new_values() {
            let mut fixture = Fixture::new();
            let legacy_scope = fixture.scope(SERVER_A, TENANT_A, ACTOR_A);
            let other = fixture.scope(SERVER_A, TENANT_A, ACTOR_B);
            let legacy_login = login(&legacy_scope, "synthetic-legacy-password");
            let legacy_grant = grant(&legacy_scope);
            fixture.legacy(LEGACY_LOGIN, &legacy_login);
            fixture.legacy(LEGACY_GRANT, &legacy_grant);

            let mut store = fixture.open();
            store.write_grant(&grant(&other)).unwrap();
            assert!(store.read_grant(&other).unwrap().is_some());
            assert!(exists(&AccountStore::entry(&fixture.service, LEGACY_GRANT).unwrap()).unwrap());
            assert!(store.delete_grant(&other).is_ok());
            let listed = store.list().unwrap();
            let legacy_id = legacy_scope.key().unwrap();
            assert!(listed
                .iter()
                .any(|account| account.id == LEGACY_ID && account.scope.is_none()));
            assert!(
                !exists(&AccountStore::entry(&fixture.service, LEGACY_GRANT).unwrap()).unwrap()
            );
            assert_eq!(
                listed
                    .iter()
                    .find(|account| account.id == legacy_id)
                    .unwrap()
                    .offline_access
                    .as_ref()
                    .unwrap()
                    .expires_at,
                legacy_grant.expires_at
            );

            let mismatched_login = login(&legacy_scope, "different-synthetic-password");
            assert!(store
                .save_login(&legacy_scope, &mismatched_login, true)
                .is_err());
            assert!(store.load_login(LEGACY_ID).unwrap().is_some());
            store
                .save_login(&legacy_scope, &mismatched_login, false)
                .unwrap();
            store
                .save_login(&legacy_scope, &legacy_login, true)
                .unwrap();
            assert!(store.load_login(LEGACY_ID).unwrap().is_none());
            assert_eq!(
                store.load_login(&legacy_id).unwrap().unwrap().password,
                mismatched_login.password
            );
            store.delete_grant(&legacy_scope).unwrap();
            assert!(store.read_grant(&legacy_scope).unwrap().is_none());
        }

        #[test]
        fn windows_revoked_grant_stays_unusable_when_old_and_new_credentials_survive() {
            let mut fixture = Fixture::new();
            let account = fixture.scope(SERVER_A, TENANT_A, ACTOR_A);
            let other = fixture.scope(SERVER_A, TENANT_A, ACTOR_B);
            let account_id = account.key().unwrap();
            let access = grant(&account);
            let other_access = grant(&other);
            let scoped_entry =
                AccountStore::entry(&fixture.service, &format!("{GRANT_PREFIX}{account_id}"))
                    .unwrap();
            fixture.legacy(LEGACY_GRANT, &access);
            {
                let mut store = fixture.open();
                store.write_grant(&access).unwrap();
                store.write_grant(&other_access).unwrap();
                // 模拟撤销提交后、调用凭据库删除前退出。两个 Windows 条目仍实际存在。
                store.mark_grant_revoked(&account_id).unwrap();
            }
            assert!(exists(&scoped_entry).unwrap());
            assert!(exists(&AccountStore::entry(&fixture.service, LEGACY_GRANT).unwrap()).unwrap());
            let mut reopened = fixture.open();
            assert!(reopened.read_grant(&account).unwrap().is_none());
            assert!(exists(&scoped_entry).unwrap());
            let accounts = reopened.list().unwrap();
            assert_eq!(accounts.len(), 1);
            assert_eq!(
                accounts[0].offline_access.as_ref().unwrap().expires_at,
                other_access.expires_at
            );
            assert_eq!(accounts[0].id, other.key().unwrap());
            reopened.delete_grant(&account).unwrap();
            assert!(!exists(&scoped_entry).unwrap());
            reopened.write_grant(&access).unwrap();
            assert!(reopened.read_grant(&account).unwrap().is_some());
        }

        #[test]
        fn windows_login_opt_out_keeps_a_replaced_legacy_credential() {
            let mut fixture = Fixture::new();
            let account = fixture.scope(SERVER_A, TENANT_A, ACTOR_A);
            let verified = login(&account, "synthetic-verified-password");
            let replacement = login(&account, "synthetic-replacement-password");
            fixture.legacy(LEGACY_LOGIN, &replacement);

            let mut store = fixture.open();
            store.save_login(&account, &verified, false).unwrap();
            let reference = AccountReference::Scoped(account.clone());
            store.delete_login(&reference, Some(&verified)).unwrap();
            assert!(store.load_login(&account.key().unwrap()).unwrap().is_none());
            assert_eq!(
                store.load_login(LEGACY_ID).unwrap().unwrap().password,
                replacement.password
            );
            fixture.legacy(LEGACY_LOGIN, &verified);
            store.delete_login(&reference, Some(&verified)).unwrap();
            assert!(store.load_login(LEGACY_ID).unwrap().is_none());
        }
    }
}
