package auth

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

// 迁移 000143 分别约束两张表的 token_hash 唯一。登录前只按对应凭据的哈希定位租户，
// 不在这一步读取账号信息或授予用户身份。预览和消费都要在该租户内另行核验凭据。
func (s *PostgresStore) activationTenant(ctx context.Context, tokenHash string) (string, error) {
	row := s.db.QueryRowContext(ctx, `SELECT tenant_id::text FROM public.auth_activation_tenant($1)`, tokenHash)
	return credentialTenantFromRow(ctx, row, ErrActivationInvalid)
}

func (s *PostgresStore) recoveryTenant(ctx context.Context, tokenHash string) (string, error) {
	row := s.db.QueryRowContext(ctx, `SELECT tenant_id::text FROM public.auth_recovery_tenant($1)`, tokenHash)
	return credentialTenantFromRow(ctx, row, ErrRecoveryInvalid)
}

func credentialTenantFromRow(ctx context.Context, row *sql.Row, invalid error) (string, error) {
	var tenantID string
	if err := row.Scan(&tenantID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", invalid
		}
		return "", err
	}
	// 已绑定的请求不能凭另一租户的令牌切换范围，向调用方返回与未知令牌相同的错误。
	if bound, ok := db.TenantFromContext(ctx); ok && bound != tenantID {
		return "", invalid
	}
	return tenantID, nil
}

// 已锁定的账号和令牌必须各更新一行，否则回滚，避免只改密或只消费令牌。
// 会话和设备允许不存在，不适用这项检查。
func requireCredentialUpdate(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("credential update did not affect exactly one row")
	}
	return nil
}
