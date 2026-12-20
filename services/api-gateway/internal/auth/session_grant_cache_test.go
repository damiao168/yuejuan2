package auth

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type sessionGrantCacheRedisStub struct {
	redis.Cmdable
	lookup func(context.Context, string, int64, int64) *redis.StringCmd
	store  func(context.Context, string, any, time.Duration) *redis.StatusCmd
}

func (r sessionGrantCacheRedisStub) GetRange(ctx context.Context, key string, start, end int64) *redis.StringCmd {
	return r.lookup(ctx, key, start, end)
}

func (r sessionGrantCacheRedisStub) Set(ctx context.Context, key string, value any, ttl time.Duration) *redis.StatusCmd {
	return r.store(ctx, key, value, ttl)
}

func TestSessionGrantCacheRejectsTamperingAndCrossSessionCopy(t *testing.T) {
	const token = "synthetic-session-one"
	cache := NewRedisSessionGrantCache(nil, strings.Repeat("k", 32), nil)
	rotated := NewRedisSessionGrantCache(nil, strings.Repeat("r", 32), nil)
	projected := sessionGrantProjection{
		TenantID:    "322f3f56-b671-4230-8517-d2d75abeac85",
		UserID:      "5869259e-0e2f-4118-b87e-8367e3015c1a",
		Generation:  "935dd223-c13e-4eec-a38a-430ddd394403",
		Snapshot:    "15:20:18,19",
		CapturedAt:  time.Date(2026, time.December, 3, 8, 30, 0, 0, time.UTC),
		Roles:       []string{"teacher"},
		Permissions: []string{"review:work"},
		DataScope:   json.RawMessage(`{"teacher":{"scope":"exam_task"}}`),
	}
	raw := cache.encode(token, projected)
	if got := cache.decode(token, raw); got == nil || !reflect.DeepEqual(*got, projected) {
		t.Fatalf("signed authorization round trip: %+v", got)
	}
	for _, tc := range []struct {
		name  string
		cache *SessionGrantCache
		token string
		raw   string
	}{
		{"copied session", cache, token + "-other", raw},
		{"rotated key", rotated, token, raw},
		{"tampered permission", cache, token, strings.Replace(raw, "review:work", "review:manage", 1)},
		{"truncated Redis read", cache, token, raw[:len(raw)-1]},
		{"oversize Redis read", cache, token, raw + strings.Repeat("x", sessionGrantCacheMaxBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if candidate := tc.cache.decode(tc.token, tc.raw); candidate != nil {
				t.Fatal("unexpected authorization projection")
			}
		})
	}
}

func TestSessionGrantCacheDistinguishesEmptyGrantsFromMalformedScope(t *testing.T) {
	const token = "synthetic-session-two"
	cache := NewRedisSessionGrantCache(nil, strings.Repeat("k", 32), nil)
	projected := sessionGrantProjection{
		TenantID:   "322f3f56-b671-4230-8517-d2d75abeac85",
		UserID:     "5869259e-0e2f-4118-b87e-8367e3015c1a",
		Generation: "935dd223-c13e-4eec-a38a-430ddd394403",
		Snapshot:   "15:15:",
		CapturedAt: time.Date(2026, time.December, 3, 8, 30, 0, 0, time.UTC),
		DataScope:  json.RawMessage(`{}`),
	}
	if got := cache.decode(token, cache.encode(token, projected)); got == nil || len(got.Roles) != 0 || len(got.Permissions) != 0 {
		t.Fatalf("empty grants are a valid cache projection: %+v", got)
	}
	projected.DataScope = json.RawMessage(`null`)
	if got := cache.decode(token, cache.encode(token, projected)); got != nil {
		t.Fatalf("invalid scope returned a cache projection: %+v", got)
	}
}

func TestPostgresSessionCacheChecksLiveIdentityAndFallsBackToCurrentGrants(t *testing.T) {
	const (
		token      = "synthetic-session-cache"
		tenant     = "322f3f56-b671-4230-8517-d2d75abeac85"
		actor      = "5869259e-0e2f-4118-b87e-8367e3015c1a"
		generation = "935dd223-c13e-4eec-a38a-430ddd394403"
	)
	now := time.Date(2026, time.December, 3, 8, 30, 0, 0, time.UTC)
	redisFailure := errors.New("synthetic Redis connection unavailable")
	for _, tc := range []struct {
		name           string
		redisReadErr   error
		redisWriteErr  error
		hit, revoked   bool
		wantPermission string
		wantOutcomes   []string
	}{
		{name: "database confirms hit", hit: true, wantPermission: "exam:read", wantOutcomes: []string{"hit"}},
		{name: "database rejects stale grants", wantPermission: "exam:moderate", wantOutcomes: []string{"stale"}},
		{name: "Redis down, database supplies current grants", redisReadErr: redisFailure, wantPermission: "exam:moderate", wantOutcomes: []string{"read_error"}},
		{name: "Redis write refused, current authorization still succeeds", redisWriteErr: redisFailure, wantPermission: "exam:moderate", wantOutcomes: []string{"stale", "write_error"}},
		{name: "valid signed grants cannot authenticate revoked session", revoked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var envelope string
			var outcomes []string
			var writes int
			stub := sessionGrantCacheRedisStub{
				lookup: func(ctx context.Context, key string, start, end int64) *redis.StringCmd {
					if _, ok := ctx.Deadline(); !ok || key != sessionGrantCacheKey(token) || start != 0 || end != sessionGrantCacheMaxBytes {
						t.Fatalf("unbounded or mismatched Redis read: %s %d:%d", key, start, end)
					}
					return redis.NewStringResult(envelope, tc.redisReadErr)
				},
				store: func(ctx context.Context, key string, value any, ttl time.Duration) *redis.StatusCmd {
					writes++
					if _, ok := ctx.Deadline(); !ok || key != sessionGrantCacheKey(token) || ttl != sessionGrantCacheTTL {
						t.Fatalf("unbounded or mismatched cache write: %s %v", key, ttl)
					}
					if tc.redisWriteErr == nil {
						envelope = value.(string)
					}
					return redis.NewStatusResult("OK", tc.redisWriteErr)
				},
			}
			cache := NewRedisSessionGrantCache(stub, strings.Repeat("k", 32), func(value string) { outcomes = append(outcomes, value) })
			old := sessionGrantProjection{
				TenantID: tenant, UserID: actor, Generation: generation, Snapshot: "15:15:", CapturedAt: now.Add(-time.Second),
				Roles: []string{"teacher"}, Permissions: []string{"exam:read"}, DataScope: json.RawMessage(`{"teacher":{"assigned":false}}`),
			}
			envelope = cache.encode(token, old)
			args := []any{token, now, false, tenant, actor, generation, old.Snapshot, old.CapturedAt}
			if tc.redisReadErr != nil {
				args = []any{token, now, false, nil, nil, nil, nil, nil}
			}
			var projection []driver.Value
			if !tc.revoked {
				// 命中时授权聚合列为空，风险和会话信息仍来自数据库返回值。
				projection = []driver.Value{actor, tenant, "S001", "teacher", "测试教师", "active", false, "public_device", int64(2),
					now, "medium", "step_up", "risk-current", nil, nil, nil, now, generation, nil, nil, tc.hit}
				if !tc.hit {
					projection[13], projection[14], projection[15] = "{teacher}", "{exam:moderate}", []byte(`{"teacher":{"assigned":true}}`)
					projection[18], projection[19] = "18:18:", now
				}
			}
			step := authBatch49Step{kind: "query", fragment: "public.auth_grant_cache_metadata", args: args, columns: 21}
			if projection != nil {
				step.rows = [][]driver.Value{projection}
			}
			store, script := openAuthBatch49Store(t, []authBatch49Step{step})
			user, err := store.WithSessionGrantCache(cache).FindUserBySession(t.Context(), token, now)
			assertAuthBatch49Script(t, script, "")
			if !reflect.DeepEqual(outcomes, tc.wantOutcomes) {
				t.Fatalf("cache outcomes %v, want %v", outcomes, tc.wantOutcomes)
			}
			if tc.revoked {
				if !errors.Is(err, ErrUnauthenticated) || user.ID != "" || writes != 0 {
					t.Fatalf("revoked session returned user=%+v error=%v writes=%d", user, err, writes)
				}
				return
			}
			wantScope := map[string]any{"teacher": map[string]any{"assigned": !tc.hit}}
			if err != nil || user.ID != actor || user.CurrentAuthLevel != 2 || user.CurrentRiskAction != "step_up" ||
				!reflect.DeepEqual(user.Permissions, []string{tc.wantPermission}) || !reflect.DeepEqual(user.DataScope, wantScope) {
				t.Fatalf("current session user=%+v error=%v", user, err)
			}
			switch {
			case tc.hit || tc.redisReadErr != nil:
				if writes != 0 {
					t.Fatal("cache hit or read error triggered a write")
				}
			case tc.redisWriteErr != nil:
				if writes != 1 {
					t.Fatalf("write refusal was retried: writes=%d", writes)
				}
			default:
				reloaded := cache.decode(token, envelope)
				if writes != 1 || reloaded == nil || !reflect.DeepEqual(reloaded.Permissions, []string{tc.wantPermission}) {
					t.Fatalf("database projection was not written back: writes=%d", writes)
				}
			}
		})
	}
}
