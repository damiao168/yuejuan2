//! 本机离线授权按账号保存在线确认的身份和有限有效期。
//! 授权与账号密钥均留在当前 Windows 用户的凭据库；解锁不会恢复网络访问令牌。
use super::paths::scope_path_component;
#[cfg(windows)]
use super::paths::{
    active_scope_path_component, bind_offline_scope, clear_scope_with_cleanup, with_online_session,
    with_operation, with_session,
};
use crate::desktop_accounts::DesktopAccountScope;
use chrono::{DateTime, Duration, Utc};
use serde::{Deserialize, Serialize};
use tauri::AppHandle;

#[derive(Clone, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct OfflineAccess {
    pub server: String,
    pub tenant_id: String,
    pub actor_id: String,
    pub tenant_code: String,
    pub username: String,
    pub display_name: String,
    pub authorized_at: String,
    pub expires_at: String,
}

impl OfflineAccess {
    #[cfg(windows)]
    pub(crate) fn scope(&self) -> DesktopAccountScope {
        DesktopAccountScope {
            server: self.server.clone(),
            tenant_id: self.tenant_id.clone(),
            actor_id: self.actor_id.clone(),
        }
    }

    pub(crate) fn validate_identity(
        &self,
        server: &str,
        tenant_id: &str,
        actor_id: &str,
    ) -> Result<(), String> {
        if scope_path_component(server, tenant_id, actor_id)?
            != scope_path_component(&self.server, &self.tenant_id, &self.actor_id)?
        {
            return Err("本机离线授权与所选账号或学校服务器不一致。".into());
        }
        Ok(())
    }
    pub(crate) fn validate_at(&self, now: DateTime<Utc>) -> Result<DateTime<Utc>, String> {
        scope_path_component(&self.server, &self.tenant_id, &self.actor_id)?;
        crate::validate_server_url(&self.server)?;
        for value in [&self.tenant_code, &self.username, &self.display_name] {
            if value.len() > 256 {
                return Err("本机离线身份字段过长。".into());
            }
        }
        if self.tenant_code.trim().is_empty() || self.username.trim().is_empty() {
            return Err("本机离线身份不完整。".into());
        }
        let authorized = DateTime::parse_from_rfc3339(&self.authorized_at)
            .map_err(|_| "本机授权时间无效。")?
            .with_timezone(&Utc);
        let expires = DateTime::parse_from_rfc3339(&self.expires_at)
            .map_err(|_| "本机授权有效期无效。")?
            .with_timezone(&Utc);
        if authorized > now + Duration::minutes(1)
            || expires <= now
            || expires <= authorized
            || expires > authorized + Duration::days(7)
        {
            return Err("本机离线授权已过期或时间无效，请联网登录后续期。".into());
        }
        Ok(expires)
    }
}

pub(crate) fn authorize(
    app: AppHandle,
    session_id: &str,
    mut access: OfflineAccess,
) -> Result<OfflineAccess, String> {
    let now = Utc::now();
    let requested = DateTime::parse_from_rfc3339(&access.expires_at)
        .map_err(|_| "登录有效期无效。")?
        .with_timezone(&Utc);
    access.authorized_at = now.to_rfc3339();
    // 本机授权不超过这次在线登录的服务端有效期，并另设七天上限；不能因离线解锁而续期。
    access.expires_at = requested.min(now + Duration::days(7)).to_rfc3339();
    access.validate_at(now)?;
    #[cfg(windows)]
    {
        with_online_session(session_id, || {
            if active_scope_path_component()? != access.scope().key()? {
                return Err("登录身份已变化，未建立本机离线授权。".into());
            }
            crate::desktop_accounts::open(&app)?.write_grant(&access)
        })?;
        return Ok(access);
    }
    #[cfg(not(windows))]
    {
        let _ = (app, session_id);
        Err(crate::desktop_accounts::UNAVAILABLE.into())
    }
}

pub(crate) fn unlock(
    app: AppHandle,
    scope: DesktopAccountScope,
) -> Result<(String, OfflineAccess), String> {
    #[cfg(windows)]
    {
        return bind_offline_scope(scope.key()?, || {
            let access = crate::desktop_accounts::open(&app)?
                .read_grant(&scope)?
                .ok_or("所选账号没有有效本机离线授权，请先联网登录并启用。")?;
            Ok((access.validate_at(Utc::now())?, access))
        });
    }
    #[cfg(not(windows))]
    {
        let _ = (app, scope);
        Err(crate::desktop_accounts::UNAVAILABLE.into())
    }
}

pub(crate) fn revoke(
    app: AppHandle,
    scope: DesktopAccountScope,
    session_id: Option<String>,
) -> Result<(), String> {
    #[cfg(windows)]
    {
        let delete = || crate::desktop_accounts::open(&app)?.delete_grant(&scope);
        return match session_id {
            Some(id) => with_session(&id, || {
                if active_scope_path_component()? != scope.key()? {
                    return Err("登录身份已变化，未撤销本机离线授权。".into());
                }
                delete()
            }),
            None => with_operation(delete),
        };
    }
    #[cfg(not(windows))]
    {
        let _ = (app, scope, session_id);
        Err(crate::desktop_accounts::UNAVAILABLE.into())
    }
}

pub(crate) fn clear_for_logout(
    app: AppHandle,
    scope: DesktopAccountScope,
    session_id: Option<String>,
) -> Result<(), String> {
    #[cfg(windows)]
    {
        clear_scope_with_cleanup(session_id.as_deref(), &scope.key()?, || {
            crate::desktop_accounts::open(&app)?.delete_grant(&scope)
        })
    }
    #[cfg(not(windows))]
    {
        let _ = (app, scope, session_id);
        super::clear_session()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    fn access(now: DateTime<Utc>) -> OfflineAccess {
        OfflineAccess {
            server: "https://school.example/api".into(),
            tenant_id: "11111111-1111-1111-1111-111111111111".into(),
            actor_id: "22222222-2222-2222-2222-222222222222".into(),
            tenant_code: "school".into(),
            username: "teacher".into(),
            display_name: "教师".into(),
            authorized_at: now.to_rfc3339(),
            expires_at: (now + Duration::hours(1)).to_rfc3339(),
        }
    }
    #[test]
    fn grant_rejects_expiry_clock_rollback_and_unbounded_renewal() {
        let now = Utc::now();
        let mut value = access(now);
        assert!(value.validate_at(now).is_ok());
        assert!(value.validate_at(now + Duration::hours(2)).is_err());
        assert!(value.validate_at(now - Duration::minutes(2)).is_err());
        value.expires_at = (now + Duration::days(8)).to_rfc3339();
        assert!(value.validate_at(now).is_err());
        value = access(now);
        value.actor_id = "other".into();
        assert!(value.validate_at(now).is_err());
        value = access(now);
        value.server = "http://school.example".into();
        assert!(value.validate_at(now).is_err());
    }
    #[test]
    fn grant_rejects_other_account_tenant_and_server() {
        let value = access(Utc::now());
        assert!(value
            .validate_identity(&value.server, &value.tenant_id, &value.actor_id)
            .is_ok());
        assert!(value
            .validate_identity(
                "https://other.example/api",
                &value.tenant_id,
                &value.actor_id
            )
            .is_err());
        assert!(value
            .validate_identity(
                &value.server,
                "33333333-3333-3333-3333-333333333333",
                &value.actor_id
            )
            .is_err());
        assert!(value
            .validate_identity(
                &value.server,
                &value.tenant_id,
                "33333333-3333-3333-3333-333333333333"
            )
            .is_err());
    }
}
