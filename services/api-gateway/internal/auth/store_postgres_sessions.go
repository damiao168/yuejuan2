package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func (s *PostgresStore) CreateSession(ctx context.Context, input CreateSessionInput) (DeviceSession, error) {
	if bound, ok := db.TenantFromContext(ctx); ok && bound != input.TenantID {
		return DeviceSession{}, ErrInvalidCredentials
	}
	ctx = db.WithTenant(ctx, input.TenantID)
	// 会话写入时再次比较登录验证阶段的安全版本，改密/禁用后的旧请求不能复活会话。
	var session DeviceSession
	riskEvaluatedAt := input.RiskEvaluatedAt
	if riskEvaluatedAt.IsZero() {
		riskEvaluatedAt = time.Now().UTC()
	}
	const insertSession = `
INSERT INTO auth_session (
  tenant_id, user_id, token_hash, session_type, device_id, device_name,
  user_agent_hash, ip_prefix, expires_at, last_seen_at, reauthenticated_at, security_epoch, auth_method, auth_level,
	  risk_level, risk_action, risk_score, risk_evaluated_at, risk_policy_version, risk_evidence_quality
)
SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, now(), now(), security_epoch,
       CASE WHEN $17 IN ('password', 'wechat') THEN $17 ELSE 'password' END, 1,
       $11, $12, $13, $14, $15, $16
`
	query := insertSession + `
FROM app_user
WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='active' AND deleted_at IS NULL
  AND ($10::bigint <= 0 OR security_epoch=$10::bigint)
`
	args := []any{input.TenantID, input.UserID, input.TokenHash, input.SessionType, input.DeviceID,
		input.DeviceName, input.UserAgentHash, input.IPPrefix, input.ExpiresAt, input.SecurityEpoch,
		normalizeRiskLevel(input.RiskLevel), normalizeRiskAction(input.RiskAction), max(0, min(input.RiskScore, 100)),
		riskEvaluatedAt, normalizeRiskPolicyVersion(input.RiskPolicyVersion), normalizeRiskEvidenceQuality(input.RiskEvidenceQuality), input.AuthMethod,
	}
	if input.AuthMethod == "wechat" {
		if input.SecurityEpoch <= 0 || input.wechatBinding == "" {
			return DeviceSession{}, ErrInvalidCredentials
		}
		// 领取后仍可能解绑或改密。锁住匹配的绑定并在更新账号时复核版本。
		// 登录时间与会话写入同一条语句，签发失败时不能留下成功登录的记录。
		query = `WITH verified AS (
  UPDATE app_user SET last_login_at=now()
  WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='active' AND deleted_at IS NULL
    AND security_epoch=$10::bigint AND password_hash=$19
    AND EXISTS (
    SELECT FROM wechat_identity wi
    WHERE wi.tenant_id=$1::uuid AND wi.user_id=$2::uuid AND wi.deleted_at IS NULL
      AND COALESCE(wi.binding_revision,wi.id)=$18::uuid
    FOR SHARE OF wi
  )
  RETURNING security_epoch
)` + insertSession + "FROM verified\n"
		args = append(args, input.wechatBinding, input.wechatPasswordHash)
	}
	query += `RETURNING id::text, session_type, device_name, created_at, last_seen_at, expires_at`
	err := s.db.QueryRowContext(ctx, query, args...).Scan(&session.ID, &session.SessionType, &session.DeviceName, &session.CreatedAt, &session.LastSeenAt, &session.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceSession{}, ErrInvalidCredentials
	}
	session.Current = true
	return session, err
}

func (s *PostgresStore) FindUserBySession(ctx context.Context, tokenHash string, now time.Time) (User, error) {
	return s.findUserBySession(ctx, tokenHash, now, false)
}

func (s *PostgresStore) FindUserBySessionForReauthentication(ctx context.Context, tokenHash string, now time.Time) (User, error) {
	return s.findUserBySession(ctx, tokenHash, now, true)
}

// 登录前还没有租户。000315 的只读入口凭完整哈希核验会话、账号安全版本与租户，
// 同一条语句再核对授权。Redis 中的角色投影不能决定当前身份或放行失效会话。
const sessionIdentitySource = `public.auth_session_identity($1, $2, $3)`

// 尚未绑定租户时，000317 仅凭会话读取本人的有效角色、权限和数据范围。
const sessionGrantHydration = `public.auth_session_grants(u.grant_hash, $2, $3)`

const sessionLookup = `
SELECT u.id::text, u.tenant_id::text, u.code, u.username, u.display_name, u.status,
       u.must_change_password, u.session_type, u.auth_level, u.reauthenticated_at,
       u.risk_level, u.risk_action, u.risk_policy_version,
       grants.roles, grants.permissions, grants.data_scope, u.last_seen_at
FROM (SELECT live.*, $1::text AS grant_hash FROM ` + sessionIdentitySource + ` live) u
CROSS JOIN LATERAL ` + sessionGrantHydration + ` grants
`

// 先核对会话与已提交的授权变更。命中时跳过授权聚合，也不给角色函数传递哈希。
// 将哈希关联到当前判定，避免角色查询成为可独立提前执行的子查询。
const sessionLookupWithGrantCache = `
WITH live AS MATERIALIZED (
  SELECT * FROM ` + sessionIdentitySource + `
), decision AS MATERIALIZED (
  SELECT live.*, metadata.*, CASE WHEN NOT metadata.cache_hit THEN $1::text END AS grant_hash
  FROM live CROSS JOIN LATERAL public.auth_grant_cache_metadata(
    $1, $4::uuid, $5::uuid, $6::uuid, $7::text, $8::timestamptz
  ) AS metadata
), hydrated AS MATERIALIZED (
  SELECT grants.*
  FROM decision u CROSS JOIN LATERAL ` + sessionGrantHydration + ` AS grants
  WHERE NOT u.cache_hit
)
SELECT d.id::text, d.tenant_id::text, d.code, d.username, d.display_name, d.status,
       d.must_change_password, d.session_type, d.auth_level, d.reauthenticated_at,
       d.risk_level, d.risk_action, d.risk_policy_version, h.roles, h.permissions,
       h.data_scope, d.last_seen_at, d.generation::text, d.snapshot, d.captured_at, d.cache_hit
FROM decision d LEFT JOIN hydrated h ON true
`

func (s *PostgresStore) findUserBySession(ctx context.Context, tokenHash string, now time.Time, allowLocked bool) (User, error) {
	var candidate *sessionGrantProjection
	var cacheOutcome string
	var generation, snapshot sql.NullString
	var captured sql.NullTime
	var hit bool

	var user User
	var roles []string
	var permissions []string
	var dataScopeRaw []byte
	var lastSeenAt time.Time
	fields := []any{&user.ID, &user.TenantID, &user.TenantCode, &user.Username, &user.DisplayName, &user.Status,
		&user.MustChangePassword, &user.CurrentSessionType, &user.CurrentAuthLevel, &user.ReauthenticatedAt,
		&user.CurrentRiskLevel, &user.CurrentRiskAction, &user.RiskPolicyVersion, pqArray(&roles), pqArray(&permissions), &dataScopeRaw, &lastSeenAt}
	query, args := sessionLookup, []any{tokenHash, now, allowLocked}
	if cache := s.sessionGrantCache; cache != nil {
		candidate, cacheOutcome = cache.lookup(ctx, tokenHash)
		query = sessionLookupWithGrantCache
		if candidate == nil {
			args = append(args, nil, nil, nil, nil, nil)
		} else {
			args = append(args, candidate.TenantID, candidate.UserID, candidate.Generation, candidate.Snapshot, candidate.CapturedAt)
		}
		fields = append(fields, &generation, &snapshot, &captured, &hit)
	}
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(fields...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrUnauthenticated
		}
		return User{}, err
	}
	// 未启用租户连接器的本地连接不会把上下文传给数据库。已有租户仍不能被令牌覆盖。
	if bound, ok := db.TenantFromContext(ctx); ok && bound != user.TenantID {
		return User{}, ErrUnauthenticated
	}
	if hit {
		if candidate == nil || candidate.TenantID != user.TenantID || candidate.UserID != user.ID {
			return User{}, ErrUnauthenticated
		}
		roles, permissions, dataScopeRaw = candidate.Roles, candidate.Permissions, candidate.DataScope
		cacheOutcome = "hit"
	}
	user.Roles = roles
	user.Permissions = permissions
	dataScope, err := decodeStoredDataScope(ctx, user.TenantID, user.ID, dataScopeRaw)
	if err != nil {
		return User{}, err
	}
	user.DataScope = dataScope
	if cache := s.sessionGrantCache; cache != nil {
		cache.record(cacheOutcome)
		// 读失败时已经回源，避免同一请求再等待故障 Redis。写回迟到也不会延长数据库快照的有效期。
		if !hit && cacheOutcome != "read_error" && generation.Valid && snapshot.Valid && captured.Valid {
			cache.store(ctx, tokenHash, sessionGrantProjection{
				TenantID: user.TenantID, UserID: user.ID, Generation: generation.String,
				Snapshot: snapshot.String, CapturedAt: captured.Time,
				Roles: roles, Permissions: permissions, DataScope: dataScopeRaw,
			})
		}
	}
	// 近期已活跃的会话不再发第二条语句。并发请求仍由更新条件防止重复写入。
	cutoff := now.Add(-5 * time.Minute)
	if !lastSeenAt.Before(cutoff) {
		return user, nil
	}
	// 认证中间件尚未绑定租户。只能用刚核验的身份刷新活跃时间，不能信任缓存中的主体。
	// 刷新失败仅记录日志，不改变本次鉴权结果。
	if _, err := s.db.ExecContext(db.WithTenant(ctx, user.TenantID), `
UPDATE auth_session
SET last_seen_at = $2, updated_at = $2
WHERE token_hash = $1
  AND last_seen_at < $3
  AND tenant_id = $4 AND user_id = $5
  AND revoked_at IS NULL AND expires_at > greatest($2, statement_timestamp())
`, tokenHash, now, cutoff, user.TenantID, user.ID); err != nil {
		authStoreFailureLogger.Warn(ctx, "auth_session_touch_failed", map[string]any{"error": err.Error()})
	}
	return user, nil
}

func (s *PostgresStore) LockSession(ctx context.Context, tenantID string, userID string, tokenHash string, now time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
UPDATE auth_session s
SET locked_at = COALESCE(locked_at, $4), updated_at = $4
FROM app_user u, tenant t
WHERE s.tenant_id = $1::uuid
  AND s.user_id = $2::uuid
  AND s.token_hash = $3
  AND s.session_type = 'public_device'
  AND s.revoked_at IS NULL
  AND s.expires_at > $4
  AND u.tenant_id = s.tenant_id
  AND u.id = s.user_id
  AND u.status = 'active'
  AND u.deleted_at IS NULL
  AND u.security_epoch = s.security_epoch
  AND t.id = u.tenant_id
  AND t.status = 'active'
  AND t.deleted_at IS NULL
`, tenantID, userID, tokenHash, now)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

func (s *PostgresStore) MarkSessionReauthenticated(ctx context.Context, tenantID string, userID string, tokenHash string, startedAt time.Time, now time.Time) (bool, error) {
	// startedAt 限制可解除的锁屏时间；在途验证不能撤销它开始后发生的新锁屏。
	result, err := s.db.ExecContext(ctx, `
UPDATE auth_session s
SET reauthenticated_at = $4, locked_at = NULL, last_seen_at = $4, updated_at = $4
FROM app_user u, tenant t
WHERE s.tenant_id = $1::uuid
  AND s.user_id = $2::uuid
  AND s.token_hash = $3
  AND s.revoked_at IS NULL
  AND s.expires_at > $4
  AND (s.locked_at IS NULL OR s.locked_at <= $5)
  AND u.tenant_id = s.tenant_id
  AND u.id = s.user_id
  AND u.status = 'active'
  AND u.deleted_at IS NULL
  AND u.security_epoch = s.security_epoch
  AND t.id = u.tenant_id
  AND t.status = 'active'
  AND t.deleted_at IS NULL
`, tenantID, userID, tokenHash, now, startedAt)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// DeleteSession 由退出中间件先核验令牌并绑定租户，锁定的设备也能退出。
// 作用域缺失或不符时由 RLS 拒绝更新，不提供匿名撤销入口。
func (s *PostgresStore) DeleteSession(ctx context.Context, tokenHash string, reason string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE auth_session
SET revoked_at = now(), revoke_reason = NULLIF($2, ''), updated_at = now()
WHERE token_hash = $1 AND revoked_at IS NULL
`, tokenHash, reason)
	return err
}

func (s *PostgresStore) ListSessions(ctx context.Context, tenantID string, userID string, currentTokenHash string, now time.Time) ([]DeviceSession, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id::text, session_type, device_name, created_at, last_seen_at, expires_at,
       token_hash = $4
FROM auth_session
WHERE tenant_id = $1
  AND user_id = $2
  AND revoked_at IS NULL
  AND expires_at > $3
ORDER BY last_seen_at DESC, created_at DESC
`, tenantID, userID, now, currentTokenHash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeviceSession{}
	for rows.Next() {
		var session DeviceSession
		if err := rows.Scan(&session.ID, &session.SessionType, &session.DeviceName, &session.CreatedAt, &session.LastSeenAt, &session.ExpiresAt, &session.Current); err != nil {
			return nil, err
		}
		out = append(out, session)
	}
	return out, rows.Err()
}

func (s *PostgresStore) RevokeSession(ctx context.Context, tenantID string, userID string, sessionID string, reason string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `
UPDATE auth_session
SET revoked_at = now(), revoke_reason = NULLIF($4, ''), updated_at = now()
WHERE tenant_id = $1
  AND user_id = $2
  AND id = $3
  AND revoked_at IS NULL
`, tenantID, userID, sessionID, reason)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

func (s *PostgresStore) RevokeAllSessions(ctx context.Context, tenantID string, userID string, reason string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	revoked, err := revokeAllSessionsTx(ctx, tx, tenantID, userID, reason)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return revoked, nil
}

// 调用方决定是否需要账户管理校验；撤销会话与受信设备使用同一事务，失败全部回滚。
func revokeAllSessionsTx(ctx context.Context, tx *sql.Tx, tenantID, userID, reason string) (int, error) {
	result, err := tx.ExecContext(ctx, `
UPDATE auth_session
SET revoked_at = now(), revoke_reason = NULLIF($3, ''), updated_at = now()
WHERE tenant_id = $1
  AND user_id = $2
  AND revoked_at IS NULL
`, tenantID, userID, reason)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE auth_trusted_device
SET revoked_at=now(), updated_at=now()
WHERE tenant_id=$1::uuid AND user_id=$2::uuid AND revoked_at IS NULL
`, tenantID, userID); err != nil {
		return 0, err
	}
	return int(affected), nil
}

func (s *PostgresStore) UpdatePasswordAndRevokeSessions(ctx context.Context, tenantID, userID, expectedPasswordHash, newPasswordHash string) (bool, int, error) {
	// 新密码、安全版本及会话/设备撤销同事务，任一步失败都不留下部分改密状态。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
UPDATE app_user
SET password_hash=$4, must_change_password=false, password_changed_at=now(), security_epoch=security_epoch+1, updated_at=now()
WHERE tenant_id=$1 AND id=$2 AND password_hash=$3 AND status='active' AND deleted_at IS NULL
`, tenantID, userID, expectedPasswordHash, newPasswordHash)
	if err != nil {
		return false, 0, err
	}
	updated, err := result.RowsAffected()
	if err != nil || updated != 1 {
		return false, 0, err
	}
	result, err = tx.ExecContext(ctx, `
UPDATE auth_session
SET revoked_at=now(), revoke_reason='password_changed', updated_at=now()
WHERE tenant_id=$1 AND user_id=$2 AND revoked_at IS NULL
`, tenantID, userID)
	if err != nil {
		return false, 0, err
	}
	revoked, err := result.RowsAffected()
	if err != nil {
		return false, 0, err
	}
	if _, err = tx.ExecContext(ctx, `
UPDATE auth_trusted_device
SET revoked_at=now(), updated_at=now()
WHERE tenant_id=$1::uuid AND user_id=$2::uuid AND revoked_at IS NULL
`, tenantID, userID); err != nil {
		return false, 0, err
	}
	if err = tx.Commit(); err != nil {
		return false, 0, err
	}
	return true, int(revoked), nil
}
