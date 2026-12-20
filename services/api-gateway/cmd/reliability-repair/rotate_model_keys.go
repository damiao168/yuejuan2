package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func rotateModelKeys(args []string, output, helpOutput io.Writer) error {
	flags := flag.NewFlagSet("rotate-model-keys", flag.ContinueOnError)
	// 参数拼错时 flag 会回显输入，用户可能误把 DSN 粘贴到其他参数。
	flags.SetOutput(io.Discard)
	databaseURL := flags.String("database-url", "", "PostgreSQL tenant runtime DSN (defaults to EDUGRADE_DATABASE_URL)")
	tenantID := flags.String("tenant-id", "", "required tenant UUID")
	batchSize := flags.Int("batch-size", 100, "maximum models per transaction (1-500)")
	timeout := flags.Duration("timeout", 10*time.Minute, "overall command timeout")
	apply := flags.Bool("apply", false, "persist encrypted changes for this tenant")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(helpOutput)
			flags.Usage()
			return nil
		}
		return errors.New("invalid rotate-model-keys flags; see --help")
	}
	// flag 会在帮助中打印默认值，所以只在解析成功后才读取可能含口令的 DSN。
	if *databaseURL == "" {
		*databaseURL = os.Getenv("EDUGRADE_DATABASE_URL")
	}
	tenant, tenantErr := uuid.Parse(*tenantID)
	if flags.NArg() != 0 || *databaseURL == "" || tenantErr != nil || tenant == uuid.Nil || *timeout <= 0 {
		return errors.New("rotate-model-keys requires database-url, tenant-id and a positive timeout")
	}
	activeID, keys, err := config.LoadModelCredentialKeyRing()
	if err != nil {
		return err
	}
	cipher, err := modelgovernance.NewCredentialKeyRing(activeID, keys)
	if err != nil {
		return err
	}
	// 单校轮换使用受限登录。没有租户上下文时 RLS 会隐藏密文，干跑可能误报零条。
	database, closeDB, err := db.OpenTenantCommandPostgres(*databaseURL)
	if err != nil {
		return errors.New("invalid model credential maintenance database configuration")
	}
	defer closeDB()
	ctx, cancel := context.WithTimeout(db.WithTenant(context.Background(), tenant.String()), *timeout)
	defer cancel()
	result, rotateErr := modelgovernance.NewPostgresStore(database, cipher).RotateModelCredentialKeys(ctx, tenant.String(), *batchSize, *apply)
	mode := "dry-run"
	if *apply {
		mode = "apply"
	}
	// 按批提交后，即使后续失败也输出已提交数量。输出仅包含范围、模式和计数。
	outputErr := json.NewEncoder(output).Encode(struct {
		modelgovernance.ModelCredentialRotation
		Mode     string `json:"mode"`
		TenantID string `json:"tenant_id"`
	}{result, mode, tenant.String()})
	return errors.Join(rotationDiagnostic(rotateErr), outputErr)
}

func rotationDiagnostic(err error) error {
	// 驱动和数据库可以在原始错误中附带连接参数或行数据。只保留连接阶段或 SQLSTATE。
	var connectionErr *pgconn.ConnectError
	if errors.As(err, &connectionErr) {
		return errors.New("failed to connect to the model credential maintenance database")
	}
	var databaseErr *pgconn.PgError
	if errors.As(err, &databaseErr) {
		return fmt.Errorf("model credential maintenance database error (SQLSTATE %s)", databaseErr.Code)
	}
	return err
}
