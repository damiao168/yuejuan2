package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"github.com/google/uuid"
)

func TestCommandReceiptTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	primary := panelRoleRLSPostgresDB(t, admin, dsn)
	maintenance := maintenanceRLSFixturePool(t, admin, dsn)
	store := idempotency.NewPostgresStore(primary)
	global := db.WithTenantMaintenance(t.Context())
	const key = "synthetic-shared-export"
	var first, second idempotency.BeginInput
	for _, input := range []*idempotency.BeginInput{&first, &second} {
		// 管理连接只建合成租户和用户。预留、业务提交、重放和清理都经过低权限运行角色。
		tenant, actor, school := uuid.NewString(), uuid.NewString(), uuid.NewString()
		bookmarkExec(t, admin, `INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,$2,'Synthetic command tenant','active')`, tenant, tenant)
		bookmarkExec(t, admin, `INSERT INTO school(id,tenant_id,code,name,status) VALUES($1,$2,$3,'Synthetic command school','active')`, school, tenant, school)
		bookmarkExec(t, admin, `INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
VALUES($1,$2,$3,'synthetic_operator','Synthetic operator','unused','active')`, actor, tenant, school)
		*input = idempotency.BeginInput{
			TenantID: tenant, ActorID: actor, Method: http.MethodPost, Route: "POST /api/v1/exams/{examId}/reports/export",
			Key: key, RequestHash: strings.Repeat("b", 64), RequestBody: []byte(`{"frozen":true}`),
			ExpiresAt: time.Now().Add(time.Hour), AllowTakeover: true,
		}
		scope := auth.WithUser(t.Context(), auth.User{TenantID: tenant, ID: actor})
		// 两代指纹测试要精确核对该操作者在每条路由上的两份回执，先于下面的同键导出场景执行。
		if input == &first {
			assertResourceCommandPostgresReplayVersions(t, scope, primary, store, tenant, actor)
		}
		writeAndReplayCommandReceipt(t, scope, primary, store, *input)
	}

	// 用同一连接切换租户。仅按共享键统计，不能用应用查询中的 tenant_id 条件代替对策略的验证。
	visible := func(pool *sql.DB, ctx context.Context, commands, responses int) {
		t.Helper()
		var business, transport int
		err := pool.QueryRowContext(ctx, `SELECT
(SELECT count(*) FROM business_command_receipt WHERE command_id=$1),
(SELECT count(*) FROM idempotency_record WHERE idempotency_key=$1)`, key).Scan(&business, &transport)
		if err != nil || business != commands || transport != responses {
			t.Fatalf("command receipt visibility: got=%d/%d want=%d/%d err=%v", business, transport, commands, responses, err)
		}
	}
	a := db.WithTenant(t.Context(), first.TenantID)
	b := db.WithTenant(t.Context(), second.TenantID)
	visible(primary, a, 1, 1)
	visible(primary, b, 1, 1)
	visible(primary, db.WithTenant(t.Context(), auth.PlatformTenantID), 0, 0)
	visible(primary, t.Context(), 0, 0)
	visible(primary, a, 1, 1)
	visible(maintenance, global, 2, 2)
	visible(maintenance, t.Context(), 0, 0)
	visible(maintenance, db.WithTenant(global, first.TenantID), 1, 1)
	if _, err := store.DeleteExpiredCompleted(global); err == nil {
		t.Fatal("ordinary pool accepted a maintenance context")
	}
	for _, scope := range []context.Context{b, t.Context()} {
		assertReceiptStatus(t, scope, primary, first, "not_accepted")
	}
	peer := first
	peer.ActorID = uuid.NewString()
	assertReceiptStatus(t, a, primary, peer, "not_accepted")

	assertStaleIdempotencyOwnership(t, a, primary, store, first)
	interrupted := first
	interrupted.Key = "synthetic-interrupted"
	interrupted.ExpiresAt = time.Now().Add(-time.Hour)
	if _, execute, err := store.Begin(a, interrupted); err != nil || !execute {
		t.Fatalf("reserve interrupted request: execute=%v err=%v", execute, err)
	}
	assertReceiptStatus(t, a, primary, interrupted, "processing")
	if _, err := primary.ExecContext(a, `UPDATE idempotency_record SET updated_at=now()-interval '10 minutes' WHERE idempotency_key=$1`, interrupted.Key); err != nil {
		t.Fatal(err)
	}
	assertReceiptStatus(t, b, primary, interrupted, "not_accepted")
	for _, scope := range []context.Context{a, b} {
		result, err := primary.ExecContext(scope, `UPDATE idempotency_record SET expires_at=now()-interval '1 hour' WHERE idempotency_key=$1`, key)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("expire own HTTP receipt: rows=%d err=%v", n, err)
		}
	}

	// 业务池只有一个连接，持锁时必须从另一池清扫。先只删除 B，释放 A 后让正式循环处理它。
	locked, err := primary.BeginTx(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback()
	var lockedTenant string
	if err := locked.QueryRowContext(a, `SELECT tenant_id::text FROM idempotency_record WHERE idempotency_key=$1 FOR UPDATE`, key).Scan(&lockedTenant); err != nil || lockedTenant != first.TenantID {
		t.Fatalf("lock first response: tenant=%s err=%v", lockedTenant, err)
	}
	cleanup := idempotency.NewPostgresStore(maintenance)
	if n, err := cleanup.DeleteExpiredCompleted(global); err != nil || n != 1 {
		t.Fatalf("cleanup with locked neighbor: deleted=%d err=%v", n, err)
	}
	visible(maintenance, t.Context(), 0, 0)
	visible(maintenance, a, 1, 1)
	visible(maintenance, b, 1, 0)
	if err := locked.Commit(); err != nil {
		t.Fatal(err)
	}
	runCommandReceiptCleanup(t, primary, maintenance, key)
	visible(maintenance, global, 2, 0)
	visible(maintenance, t.Context(), 0, 0)
	assertReceiptStatus(t, a, primary, first, "succeeded")
	assertReceiptStatus(t, b, primary, second, "succeeded")
	assertReceiptStatus(t, a, primary, interrupted, "takeover_ready")
	changed := interrupted
	changed.StaleBefore = time.Now().Add(-commandreceipt.TransportProcessingTimeout)
	changed.RequestHash = "different"
	if _, _, err := store.Begin(a, changed); !errors.Is(err, idempotency.ErrKeyConflict) {
		t.Fatalf("expired processing fingerprint was replaced: %v", err)
	}
	interrupted.StaleBefore = changed.StaleBefore
	interrupted.ExpiresAt = time.Now().Add(time.Hour)
	writeAndReplayCommandReceipt(t, a, primary, store, interrupted)
}

func writeAndReplayCommandReceipt(t *testing.T, ctx context.Context, pool *sql.DB, store *idempotency.PostgresStore, input idempotency.BeginInput) {
	t.Helper()
	owner, execute, err := store.Begin(ctx, input)
	if err != nil || !execute {
		t.Fatalf("expected HTTP reservation: execute=%v err=%v", execute, err)
	}
	ctx = commandreceipt.WithID(ctx, input.Key)
	identity := commandreceipt.Identity{TenantID: input.TenantID, ActorID: input.ActorID, Operation: "report.export", TargetID: input.TenantID}
	write := func(commit bool) {
		t.Helper()
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		var replay string
		found, err := commandreceipt.Load(ctx, tx, identity, nil, &replay)
		if err != nil || found {
			t.Fatalf("unexpected business receipt before commit: found=%v err=%v", found, err)
		}
		if err := commandreceipt.Save(ctx, tx, identity, nil, input.ActorID); err != nil {
			t.Fatal(err)
		}
		if commit {
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 模拟业务事务在保存后回滚，下一次仍应能提交。业务完成而传输未完成时优先恢复业务结果。
	write(false)
	write(true)
	assertReceiptStatus(t, ctx, pool, input, "succeeded")
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var replay string
	if found, err := commandreceipt.Load(ctx, tx, identity, nil, &replay); err != nil || !found || replay != input.ActorID {
		t.Fatalf("wrong committed business receipt: found=%v err=%v", found, err)
	}
	if _, err := commandreceipt.Load(ctx, tx, identity, "changed", &replay); !errors.Is(err, commandreceipt.ErrConflict) {
		t.Fatalf("changed business command must conflict: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	body := []byte(input.ActorID)
	if err := store.Complete(ctx, input.WithReservation(owner), http.StatusOK, map[string]string{}, body); err != nil {
		t.Fatal(err)
	}
	response, execute, err := store.Begin(ctx, input)
	if err != nil || execute || response.ResponseStatus != http.StatusOK || !bytes.Equal(response.ResponseBody, body) {
		t.Fatalf("wrong HTTP replay: execute=%v err=%v", execute, err)
	}
}

func assertReceiptStatus(t *testing.T, ctx context.Context, pool *sql.DB, input idempotency.BeginInput, want string) {
	t.Helper()
	receipt, err := commandreceipt.Recover(ctx, pool, input.TenantID, input.ActorID, input.Key, "report.")
	if err != nil || receipt.Status != want {
		t.Fatalf("recover: status=%s want=%s err=%v", receipt.Status, want, err)
	}
	if want == "succeeded" && (receipt.TargetID != input.TenantID || string(receipt.Result) != `"`+input.ActorID+`"`) {
		t.Fatal("wrong tenant or actor in business recovery")
	}
	if (want == "takeover_ready" && !bytes.Equal(receipt.Payload, input.RequestBody)) || (want != "takeover_ready" && len(receipt.Payload) > 0) {
		t.Fatal("unexpected frozen request visibility")
	}
}

func runCommandReceiptCleanup(t *testing.T, primary, maintenance *sql.DB, key string) {
	t.Helper()
	gateway := &Infrastructure{DB: primary, MaintenanceDB: maintenance, Logger: logger.New(io.Discard, "error")}
	executor := gateway.forMaintenance()
	if gateway.DB != primary || executor.DB != maintenance {
		t.Fatal("embedded execution changed the gateway pool or missed its own maintenance pool")
	}
	workers := &backgroundWorkers{}
	executor.startIdempotencyCleanup(workers)
	ctx := db.WithTenantMaintenance(t.Context())
	workers.launch(ctx, nil)
	defer func() {
		if err := workers.stop(5 * time.Second); err != nil {
			t.Error(err)
		}
	}()
	// 使用原循环的五秒定时器。轮询只读连接，超时后取消循环再释放夹具。
	timeout := time.NewTimer(20 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-workers.group.Failure():
			t.Fatal(err)
		case <-timeout.C:
			t.Fatal("background cleanup did not remove expired responses")
		case <-tick.C:
			var count int
			if err := maintenance.QueryRowContext(ctx, `SELECT count(*) FROM idempotency_record WHERE idempotency_key=$1`, key).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count == 0 {
				return
			}
		}
	}
}
