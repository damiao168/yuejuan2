package server

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestDisabledOutboxLogDispatchDoesNotStartBackgroundWork(t *testing.T) {
	infrastructure := &Infrastructure{Config: config.Config{DisableOutboxLogDispatch: true}}
	// 未提供循环组，误启动时调用会失败。
	infrastructure.startOutboxDispatcher(nil)
}

func TestMutationOutboxModesWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for Outbox mode PostgreSQL acceptance")
	}
	const migration = "000238_optional_mutation_outbox.sql"
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrationsThrough(t, database, "000237_exam_template_binding_tenant_rls.sql")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tenantID, actorID := uuid.NewString(), uuid.NewString()
	if _, err := database.ExecContext(ctx, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1,$1,'Outbox test','outbox-mode-test','active')`, tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
VALUES($1,$2,'outbox-mode-actor','Outbox test actor','test-only-initial-hash','active')`, actorID, tenantID); err != nil {
		t.Fatal(err)
	}
	const history = `SELECT to_jsonb(e)::text FROM event_outbox e WHERE tenant_id=$1 AND aggregate_id=$2 AND event_type='app_user.insert'`
	var historicalRow, databaseName string
	var historicalAuditRows int
	if err := database.QueryRowContext(ctx, history, tenantID, actorID).Scan(&historicalRow); err != nil {
		t.Fatal(err)
	}
	// 租户初始化也会写默认模型策略，链头以迁移前的实际审计行数为准。
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE tenant_id=$1`, tenantID).Scan(&historicalAuditRows); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&databaseName); err != nil {
		t.Fatal(err)
	}
	e2eApplyPostgresMigrationsThrough(t, database, migration)
	testConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	testConfig.Database = databaseName
	openConn := func() *pgx.Conn {
		conn, err := pgx.ConnectConfig(ctx, testConfig)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		return conn
	}
	listener := openConn()
	if _, err := listener.Exec(ctx, `LISTEN edugrade_outbox`); err != nil {
		t.Fatal(err)
	}
	prefix := "ALTER DATABASE " + pgx.Identifier{databaseName}.Sanitize()

	for _, mode := range []struct {
		name, alter string
		wantEvents  int
	}{
		{name: "default", wantEvents: 2},
		{name: "disabled", alter: " SET edugrade.emit_mutation_outbox = 'off'"},
		{name: "restored", alter: " RESET edugrade.emit_mutation_outbox", wantEvents: 2},
	} {
		if mode.alter != "" {
			if _, err := database.ExecContext(ctx, prefix+mode.alter); err != nil {
				t.Fatal(err)
			}
		}
		// 数据库级开关只在接入新连接时生效。测试使用真实租户运行角色写入两类事实。
		writer := openConn()
		examID, commandID := uuid.NewString(), mode.name+"-archive-command"
		writeMutationOutboxFacts(t, ctx, writer, tenantID, actorID, examID, commandID)

		var audits, receipts, copies, directEvents int
		if err := database.QueryRowContext(ctx, `SELECT
  (SELECT count(*) FROM audit_log
   WHERE tenant_id=$1 AND (
     (action='strong.app_user.update' AND target_id=$2 AND request_id=$4 AND target_type='app_user'
      AND NOT (before_value ? 'password_hash') AND NOT (after_value ? 'password_hash'))
     OR (action='exam.management.archive' AND target_id=$3 AND target_type='exam' AND actor_id=$2
      AND reason='Outbox test reason' AND after_value @> jsonb_build_object(
        'command_id',$4::text,'revision',2,'subject_ids',jsonb_build_array($3::uuid))))),
  (SELECT count(*) FROM exam_management_command WHERE tenant_id=$1 AND actor_id=$2 AND target_id=$3 AND command_id=$4),
  (SELECT count(*) FROM event_outbox WHERE tenant_id=$1 AND
    ((aggregate_type='app_user' AND aggregate_id=$2 AND event_type='app_user.update' AND payload->>'request_correlation'=$4)
     OR (aggregate_type='exam_management' AND aggregate_id=$3 AND event_type='exam.management.archive' AND payload->>'command_id'=$4))),
  (SELECT count(*) FROM event_outbox WHERE tenant_id=$1 AND aggregate_id=$3 AND event_type='question_bank.outbox_mode_fixture')`,
			tenantID, actorID, examID, commandID).Scan(&audits, &receipts, &copies, &directEvents); err != nil {
			t.Fatal(err)
		}
		if audits != 2 || receipts != 1 || copies != mode.wantEvents || directEvents != 1 {
			t.Fatalf("%s: audit=%d receipt=%d copies=%d (want %d) direct=%d", mode.name, audits, receipts, copies, mode.wantEvents, directEvents)
		}

		// 同一连接在业务提交之后发送标记，监听器收到标记时，之前的通知已按提交顺序到达。
		if _, err := writer.Exec(ctx, `SELECT pg_notify('edugrade_outbox',$1)`, commandID); err != nil {
			t.Fatal(err)
		}
		wantNotices := []string{commandID}
		if mode.wantEvents != 0 {
			wantNotices = []string{tenantID, commandID}
		}
		for _, payload := range wantNotices {
			waitContext, stopWait := context.WithTimeout(ctx, 2*time.Second)
			notice, err := listener.WaitForNotification(waitContext)
			stopWait()
			if err != nil || notice == nil || notice.Payload != payload {
				t.Fatalf("%s: expected notification %q, got %v %v", mode.name, payload, notice, err)
			}
		}
	}

	var persistedRow string
	if err := database.QueryRowContext(ctx, history, tenantID, actorID).Scan(&persistedRow); err != nil || persistedRow != historicalRow {
		t.Fatalf("Outbox migration or switch changed existing event: %v", err)
	}
	var chainRows, invalidRows int
	wantChainRows := historicalAuditRows + 6
	if err := database.QueryRowContext(ctx, `WITH chain AS (
  SELECT *,lag(record_hash,1,repeat('0',64)) OVER(ORDER BY append_sequence) AS prior
  FROM audit_log WHERE tenant_id=$1
)
SELECT count(*), count(*) FILTER (WHERE append_sequence IS NULL OR previous_hash IS DISTINCT FROM prior
  OR record_hash IS DISTINCT FROM encode(digest(convert_to(concat_ws('|',previous_hash,tenant_id::text,
    COALESCE(actor_id::text,''),action,target_type,COALESCE(target_id::text,''),COALESCE(before_value::text,''),
    COALESCE(after_value::text,''),COALESCE(reason,''),COALESCE(request_id,''),created_at::text,
    chain_version::text),'UTF8'),'sha256'),'hex'))
FROM chain`, tenantID).Scan(&chainRows, &invalidRows); err != nil || chainRows != wantChainRows || invalidRows != 0 {
		t.Fatalf("audit chain has %d rows (want %d), %d invalid, error %v", chainRows, wantChainRows, invalidRows, err)
	}
}

func writeMutationOutboxFacts(t *testing.T, ctx context.Context, conn *pgx.Conn, tenantID, actorID, examID, commandID string) {
	t.Helper()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE edugrade_tenant_runtime`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('edugrade.tenant_id',$1,true),set_config('edugrade.request_id',$2,true)`, tenantID, commandID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app_user SET password_hash=$3 WHERE tenant_id=$1 AND id=$2`, tenantID, actorID, "test-only-hash-"+commandID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO exam_management_command(tenant_id,actor_id,command_id,kind,target_id,action,request_hash,result_json)
VALUES($1,$2,$3,'standalone',$4,'archive','synthetic-request',jsonb_build_object(
  'revision',2,'archive_reason','Outbox test reason','exams',jsonb_build_array(jsonb_build_object('id',$4::uuid))))`,
		tenantID, actorID, commandID, examID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO event_outbox(tenant_id,aggregate_type,aggregate_id,event_type,payload)
VALUES($1,'question_bank',$2,'question_bank.outbox_mode_fixture','{}')`, tenantID, examID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}
