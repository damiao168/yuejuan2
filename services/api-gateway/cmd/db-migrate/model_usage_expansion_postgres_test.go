package main

import (
	"database/sql"
	"errors"
	"io"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMigratePostgresSchoolAssistantUsagePreservesLegacyLedgerAndRLS(t *testing.T) {
	ctx, admin, cfg := migrationTestDatabase(t)
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	const expansion = "000249_school_assistant_model_usage.sql"
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename < expansion {
			files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
		}
	}
	if err = run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply migrations through 000248: %v", err)
	}
	tenant, foreign, school := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err = admin.Exec(ctx, `INSERT INTO tenant(id,tenant_id,code,name,status)
VALUES($1,$1,$1::uuid::text,'合成用量租户','active'),($2,$2,$2::uuid::text,'隔离租户','active')`, tenant, foreign); err != nil {
		t.Fatal(err)
	}
	if _, err = admin.Exec(ctx, `INSERT INTO school(id,tenant_id,code,name,status)
VALUES($1,$2,$1::uuid::text,'合成用量学校','active')`, school, tenant); err != nil {
		t.Fatal(err)
	}
	runtime, err := sql.Open("pgx", cfg.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	// 固定一条测试连接，让存储层经过真实的运行角色和学校 RLS，不借助迁移账户绕过规则。
	runtime.SetMaxOpenConns(1)
	if err = db.VerifySchemaVersion(ctx, runtime); err == nil {
		t.Fatal("gateway accepted the old schema that rejects assistant usage")
	}
	if _, err = runtime.ExecContext(ctx, `SET ROLE edugrade_tenant_runtime`); err != nil {
		t.Fatal(err)
	}
	if _, err = runtime.ExecContext(ctx, `SELECT set_config('edugrade.tenant_id',$1,false)`, tenant); err != nil {
		t.Fatal(err)
	}
	store := modelgovernance.NewPostgresStore(runtime)
	legacy := modelgovernance.ModelUsageEvent{TenantID: tenant, RequestID: uuid.NewString(), Feature: "school_ai_chat", ProviderKey: "openai", ModelName: "synthetic", Status: "succeeded", InputTokens: 5, OutputTokens: 7}
	if err = store.RecordModelUsage(ctx, legacy); err != nil {
		t.Fatalf("seed the legacy chat event: %v", err)
	}
	assistant := legacy
	assistant.RequestID, assistant.Feature, assistant.InputTokens = uuid.NewString(), "school_ai_assistant", 8
	var pgErr *pgconn.PgError
	err = store.RecordModelUsage(ctx, assistant)
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "model_usage_event_feature_check" {
		t.Fatalf("000248 did not reproduce the assistant usage rejection: %v", err)
	}
	data, err := migrations.Files.ReadFile(expansion)
	if err != nil {
		t.Fatal(err)
	}
	files[expansion] = &fstest.MapFile{Data: data}
	if err = run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply 000249 to the populated ledger: %v", err)
	}
	// 同一个模型调用重复提交时只新增一条事件和一次日用量，旧聊天汇总保留原值。
	for range 2 {
		if err = store.RecordModelUsage(ctx, assistant); err != nil {
			t.Fatalf("record assistant usage after migration: %v", err)
		}
	}
	foreignEvent := assistant
	foreignEvent.TenantID = foreign
	err = store.RecordModelUsage(ctx, foreignEvent)
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("expected RLS to reject a cross-tenant event: %v", err)
	}
	var events int
	if err = admin.QueryRow(ctx, `SELECT count(*) FROM model_usage_event WHERE tenant_id=$1 OR tenant_id=$2`, tenant, foreign).Scan(&events); err != nil || events != 2 {
		t.Fatalf("expected only the two tenant-scoped usage events: count=%d, err=%v", events, err)
	}
	for feature, wantTokens := range map[string]int{"school_ai_chat": 12, "school_ai_assistant": 15} {
		var requests, tokens int
		err = admin.QueryRow(ctx, `SELECT request_count,total_tokens FROM model_usage_daily WHERE tenant_id=$1 AND school_id=$2 AND feature=$3`, tenant, school, feature).Scan(&requests, &tokens)
		if err != nil || requests != 1 || tokens != wantTokens {
			t.Fatalf("usage for %s: requests=%d, tokens=%d, err=%v", feature, requests, tokens, err)
		}
	}
	if _, err = runtime.ExecContext(ctx, `RESET ROLE`); err != nil {
		t.Fatal(err)
	}
	if err = db.VerifySchemaVersion(ctx, runtime); err == nil {
		t.Fatal("gateway accepted 000249 without the rubric runtime migration")
	}
}
