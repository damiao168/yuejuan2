package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// VerifySchemaVersion 使用镜像内编译的兼容范围，防止部署变量放宽旧镜像的启动条件。
// 范围仅约束启动，执行破坏性迁移前必须停止仍使用旧结构的实例。
func VerifySchemaVersion(ctx context.Context, database *sql.DB) error {
	var actual string
	if err := database.QueryRowContext(ctx, `SELECT COALESCE(max(left(filename, 6)), '') FROM schema_migration`).Scan(&actual); err != nil {
		return fmt.Errorf("read database migration version before startup: %w", err)
	}
	return CheckSchemaVersion(actual)
}

// CheckSchemaVersion 使用编译进二进制的范围核对迁移版本，供停机前的离线镜像检查复用。
func CheckSchemaVersion(actual string) error {
	return validateSchemaVersion(actual, MinCompatibleSchemaVersion, MaxSupportedSchemaVersion)
}

func validateSchemaVersion(actual, minimum, maximum string) error {
	if len(actual) == 6 && strings.Trim(actual, "0123456789") == "" && actual >= minimum && actual <= maximum {
		return nil
	}
	return fmt.Errorf("database schema version %q is outside gateway compatibility range [%s, %s]; use a gateway and migration release compatible with the database", actual, minimum, maximum)
}
