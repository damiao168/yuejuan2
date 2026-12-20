package auth

import (
	"context"
	"database/sql/driver"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCreateWechatLoginChallengeDoesNotDeleteExpiredRows(t *testing.T) {
	query := strings.TrimSpace(createWechatLoginChallengeSQL)
	create := wechatMigrationFunction(t, "auth_wechat_create")
	if !strings.HasPrefix(query, "SELECT public.auth_wechat_create(") || !strings.Contains(create, "INSERT INTO public.auth_wechat_login_challenge") ||
		strings.Contains(create, "DELETE") || strings.Contains(create, "auth_wechat_cleanup") {
		t.Fatalf("challenge creation must only insert its own row: %s", query)
	}
	expires := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	store, script := openAuthBatch49Store(t, []authBatch49Step{{
		kind: "query", fragment: createWechatLoginChallengeSQL, columns: 1, rows: [][]driver.Value{{true}},
		args: []any{"challenge", "state-hash", "poll-hash", "school", true, false, expires},
	}})
	if err := store.CreateWechatLoginChallenge(context.Background(), CreateWechatLoginChallengeInput{
		ID: "challenge", StateHash: "state-hash", PollTokenHash: "poll-hash", TenantCode: "school", RememberDevice: true, ExpiresAt: expires,
	}); err != nil {
		t.Fatal(err)
	}
	assertAuthBatch49Script(t, script, "")
}

// 清理与创建均走固定入口，分别检查函数体，避免把迁移中的其他语句当成入口内的逻辑。
func wechatMigrationFunction(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("../../migrations/000313_wechat_challenge_tenant_rls.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, tail, ok := strings.Cut(string(raw), "CREATE FUNCTION public."+name+"(")
	body, _, closed := strings.Cut(tail, "$$;")
	if !ok || !closed {
		t.Fatalf("missing migration function %s", name)
	}
	return strings.Join(strings.Fields(body), " ")
}

// 批次与保留期还要在真实 PostgreSQL 下验证行筛选和锁竞争。
func TestWechatChallengeCleanupSQLBoundsRetentionAndLocking(t *testing.T) {
	query := wechatMigrationFunction(t, "auth_wechat_cleanup")
	for _, required := range []string{
		"WHERE public.auth_wechat_in_scope('maintenance') AND expires_at < now() - interval '1 day' ORDER BY expires_at, id LIMIT 500 FOR UPDATE SKIP LOCKED",
		"DELETE FROM public.auth_wechat_login_challenge c USING expired WHERE c.id=expired.id",
	} {
		if !strings.Contains(query, required) {
			t.Fatalf("cleanup lost retention or batch boundary %q: %s", required, query)
		}
	}
	if strings.Contains(query, "status") {
		t.Fatalf("old authorized, failed and consumed challenges must also be cleaned: %s", query)
	}
}

func TestDeleteExpiredWechatLoginChallengesReportsStorageResult(t *testing.T) {
	failure := errors.New("challenge cleanup unavailable")
	for _, test := range []struct {
		name string
		err  error
		want int64
	}{{"deleted batch", nil, 1}, {"database failure", failure, 0}} {
		t.Run(test.name, func(t *testing.T) {
			store, script := openAuthBatch49Store(t, []authBatch49Step{{kind: "query", fragment: deleteExpiredWechatLoginChallengesSQL, args: []any{}, columns: 1, rows: [][]driver.Value{{test.want}}, err: test.err}})
			got, err := store.DeleteExpiredWechatLoginChallenges(context.Background())
			if !errors.Is(err, test.err) || got != test.want {
				t.Fatalf("deleted=%d error=%v, want deleted=%d error=%v", got, err, test.want, test.err)
			}
			assertAuthBatch49Script(t, script, "")
		})
	}
}
