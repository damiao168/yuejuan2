package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

const createWechatLoginChallengeSQL = `
SELECT public.auth_wechat_create($1::uuid, $2, $3, $4, $5, $6, $7)`

func (s *PostgresStore) CreateWechatLoginChallenge(ctx context.Context, input CreateWechatLoginChallengeInput) error {
	return wechatChallengeChanged(s.db.QueryRowContext(ctx, createWechatLoginChallengeSQL, input.ID, input.StateHash,
		input.PollTokenHash, input.TenantCode, input.RememberDevice, input.PublicDevice, input.ExpiresAt))
}

const deleteExpiredWechatLoginChallengesSQL = `SELECT public.auth_wechat_cleanup()`

// DeleteExpiredWechatLoginChallenges 由维护池每轮最多清理 500 条过期超过一天的挑战。
// 数据库跳过已锁定的行，只返回本批删除数量，不能把清理放回二维码请求路径。
func (s *PostgresStore) DeleteExpiredWechatLoginChallenges(ctx context.Context) (int64, error) {
	var count int64
	err := s.db.QueryRowContext(ctx, deleteExpiredWechatLoginChallengesSQL).Scan(&count)
	return count, err
}

func wechatChallengeChanged(row *sql.Row) error {
	var changed bool
	if err := row.Scan(&changed); err != nil {
		return err
	}
	if !changed {
		return ErrInvalidCredentials
	}
	return nil
}

func wechatChallengeResult(challenge WechatLoginChallenge, err error) (WechatLoginChallenge, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return WechatLoginChallenge{}, ErrInvalidCredentials
	}
	if err != nil {
		return WechatLoginChallenge{}, err
	}
	return challenge, nil
}

// FindWechatLoginChallengeByState 只给换码流程返回未过期、未授权的挑战编号和组织代码。
func (s *PostgresStore) FindWechatLoginChallengeByState(ctx context.Context, stateHash string, now time.Time) (WechatLoginChallenge, error) {
	challenge := WechatLoginChallenge{Status: "pending"}
	err := s.db.QueryRowContext(ctx, `
SELECT id::text, tenant_code FROM public.auth_wechat_pending($1, $2)`, stateHash, now).
		Scan(&challenge.ID, &challenge.TenantCode)
	return wechatChallengeResult(challenge, err)
}

func (s *PostgresStore) FindWechatLoginChallenge(ctx context.Context, id, pollTokenHash string, now time.Time) (WechatLoginChallenge, error) {
	var challenge WechatLoginChallenge
	err := s.db.QueryRowContext(ctx, `
SELECT id::text, status, coalesce(error_code,''), coalesce(tenant_id::text,''), coalesce(user_id::text,''), expires_at
FROM public.auth_wechat_poll($1::uuid, $2)`, id, pollTokenHash).
		Scan(&challenge.ID, &challenge.Status, &challenge.ErrorCode, &challenge.TenantID, &challenge.UserID, &challenge.ExpiresAt)
	if err == nil && challenge.Status == "pending" && !challenge.ExpiresAt.After(now) {
		challenge.Status = "expired"
	}
	return wechatChallengeResult(challenge, err)
}

func (s *PostgresStore) FindUserByWechatIdentity(ctx context.Context, tenantCode, appID, unionID, openID string) (UserWithPassword, error) {
	// 先独立解析挑战保存的代码，不能让某个微信标识恰好只绑定了一校就消除跨租户歧义。
	tenantID, err := s.resolveLoginTenant(ctx, tenantCode)
	if errors.Is(err, sql.ErrNoRows) {
		return UserWithPassword{}, ErrWechatIdentityUnbound
	}
	if err != nil {
		return UserWithPassword{}, err
	}
	if bound, ok := db.TenantFromContext(ctx); ok && bound != tenantID {
		return UserWithPassword{}, ErrWechatIdentityUnbound
	}
	ctx = db.WithTenant(ctx, tenantID)

	// 租户内仍需核对账号所属学校和应用。两个标识指向不同账号时，不能任取一个登录。
	var userID string
	err = s.db.QueryRowContext(ctx, `
SELECT id::text FROM public.auth_wechat_account($1, $2, $3, $4, $5::uuid)
`, tenantCode, appID, unionID, openID, tenantID).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return UserWithPassword{}, ErrWechatIdentityUnbound
	}
	if err != nil {
		return UserWithPassword{}, err
	}
	return s.FindUserByID(ctx, tenantID, userID)
}

func (s *PostgresStore) FindUserByID(ctx context.Context, tenantID, userID string) (UserWithPassword, error) {
	// 空 ID 不能退回登录别名查询，非规范写法也不能通过 UUID 转换命中账号。
	if !db.IsCanonicalUUID(tenantID) || !db.IsCanonicalUUID(userID) {
		return UserWithPassword{}, ErrInvalidCredentials
	}
	return s.findUserByIdentity(ctx, tenantID, "", userID)
}

// AuthorizeWechatLoginChallenge 仅允许在刚匹配到的租户内确认回调。数据库同时复核挑战和微信绑定。
func (s *PostgresStore) AuthorizeWechatLoginChallenge(ctx context.Context, input AuthorizeWechatLoginChallengeInput, now time.Time) error {
	if tenantID, ok := db.TenantFromContext(ctx); !ok || tenantID != input.TenantID {
		return ErrInvalidCredentials
	}
	return wechatChallengeChanged(s.db.QueryRowContext(ctx, `
SELECT public.auth_wechat_authorize($1::uuid, $2, $3::uuid, $4::uuid, $5, $6, $7, $8)`,
		input.ID, input.StateHash, input.TenantID, input.UserID, input.AppID, input.UnionID, input.OpenID, now))
}

func (s *PostgresStore) FailWechatLoginChallenge(ctx context.Context, id, stateHash, code string, now time.Time) error {
	return wechatChallengeChanged(s.db.QueryRowContext(ctx, `
SELECT public.auth_wechat_fail($1::uuid, $2, $3, $4)`, id, stateHash, code, now))
}

// ConsumeWechatLoginChallenge 要求先从有效轮询凭据解析租户，再在该租户内原子消费。
// 设备模式只能取自本次更新返回的记录，避免并发轮询复用先前查询的授权。
func (s *PostgresStore) ConsumeWechatLoginChallenge(ctx context.Context, id, pollTokenHash string, now time.Time) (WechatLoginChallenge, error) {
	tenantID, ok := db.TenantFromContext(ctx)
	if !ok {
		return WechatLoginChallenge{}, ErrInvalidCredentials
	}
	challenge := WechatLoginChallenge{Status: "consumed"}
	var authorizedAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
SELECT id::text, tenant_id::text, user_id::text, remember_device, public_device, expires_at, authorized_at, consumed_at,
       coalesce(authorized_epoch,0), coalesce(authorized_binding::text,'')
FROM public.auth_wechat_consume($1::uuid, $2, $3::uuid, $4)`, id, pollTokenHash, tenantID, now).
		Scan(&challenge.ID, &challenge.TenantID, &challenge.UserID, &challenge.RememberDevice, &challenge.PublicDevice,
			&challenge.ExpiresAt, &authorizedAt, &challenge.ConsumedAt, &challenge.authorizedEpoch, &challenge.authorizedBinding)
	if err == nil && (challenge.authorizedEpoch <= 0 || challenge.authorizedBinding == "") {
		return WechatLoginChallenge{}, ErrWechatIdentityUnbound
	}
	challenge.AuthorizedAt = authorizedAt.Time
	return wechatChallengeResult(challenge, err)
}
