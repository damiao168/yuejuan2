package auth

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/jackc/pgx/v5/stdlib"
)

// 函数固定访问 public。使用完整迁移的临时库，防止清理测试误删共享夹具的过期记录。
func wechatChallengeDatabase(t *testing.T, maintenance bool) (*sql.DB, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for isolated WeChat challenge tests")
	}
	cfg := migratedAuthPostgresConfig(t, dsn)
	owner := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = owner.Close() })
	pool := loginRLSPool(t, t.Context(), owner, dsn, cfg.Database, "public", maintenance)
	return owner, pool
}

func TestPostgresWechatChallengeCleanupKeepsRecentRowsAndSkipsLockedRows(t *testing.T) {
	ctx := t.Context()
	database, maintenance := wechatChallengeDatabase(t, true)
	// 四种状态都应在保留期后被清理；近期过期与尚未过期的记录保留，不依赖请求到达才清理。
	execAuthScopeFixture(t, ctx, database, `
INSERT INTO public.auth_wechat_login_challenge(id,state_hash,poll_token_hash,tenant_code,status,expires_at)
SELECT md5('challenge-'||n)::uuid,md5('state-'||n)||md5('state2-'||n),md5('poll-'||n)||md5('poll2-'||n),'synthetic',
       (ARRAY['pending','authorized','failed','consumed'])[1+(n%4)],
       CASE WHEN n<=504 THEN now()-interval '2 days' WHEN n=505 THEN now()-interval '23 hours' ELSE now()+interval '5 minutes' END
FROM generate_series(1,506) AS n`)
	locked, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback()
	var lockedID string
	if err := locked.QueryRowContext(ctx, `SELECT id::text FROM public.auth_wechat_login_challenge WHERE expires_at<now()-interval '1 day' ORDER BY expires_at,id LIMIT 1 FOR UPDATE`).Scan(&lockedID); err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(maintenance)
	for _, scope := range []string{"", PlatformTenantID} {
		if deleted, err := store.DeleteExpiredWechatLoginChallenges(db.WithTenant(ctx, scope)); err != nil || deleted != 0 {
			t.Fatalf("ordinary scope cleaned challenges: deleted=%d err=%v", deleted, err)
		}
	}
	cleanup := db.WithTenantMaintenance(ctx)
	for round, want := range []int64{500, 3, 0} {
		got, err := store.DeleteExpiredWechatLoginChallenges(cleanup)
		if err != nil || got != want {
			t.Fatalf("cleanup round %d: deleted=%d error=%v, want %d", round, got, err, want)
		}
	}
	var retained int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM public.auth_wechat_login_challenge`).Scan(&retained); err != nil || retained != 3 {
		t.Fatalf("retained=%d error=%v, want locked row and two recent rows", retained, err)
	}
	if err := locked.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got, err := store.DeleteExpiredWechatLoginChallenges(cleanup); err != nil || got != 1 {
		t.Fatalf("unlocked expired row was not cleaned: deleted=%d error=%v", got, err)
	}
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM public.auth_wechat_login_challenge WHERE expires_at>=now()-interval '1 day'`).Scan(&retained); err != nil || retained != 2 {
		t.Fatalf("recent challenges were not retained: count=%d error=%v", retained, err)
	}
}
