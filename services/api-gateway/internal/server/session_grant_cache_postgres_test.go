package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	database "edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"github.com/google/uuid"
)

func TestPostgresRedisSessionGrantCacheAcrossGatewayStores(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	redisAddress := strings.TrimSpace(os.Getenv("EDUGRADE_REDIS_TEST_ADDRESS"))
	if dsn == "" || redisAddress == "" {
		t.Skip("the session cache regression requires isolated PostgreSQL and Redis fixtures")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	tenantID, otherTenantID, actorID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	roleID, permissionID := uuid.NewString(), uuid.NewString()
	sessionToken := uuid.NewString()
	token := auth.HashToken(sessionToken)
	const redisKeyPrefix = "auth:grants:v1:"
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := admin.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO tenant (id,tenant_id,name,code,status)
VALUES ($1,$1,'Synthetic school','cache-regression-a','active'), ($2,$2,'Other school','cache-regression-b','active')`, tenantID, otherTenantID)
	exec(`INSERT INTO app_user (id,tenant_id,username,display_name,password_hash,status)
VALUES ($1,$2,'fixture-user','Synthetic teacher','unused','active')`, actorID, tenantID)
	exec(`INSERT INTO role (id,tenant_id,code,name,scope_type)
VALUES ($1,$2,'cache_fixture_teacher','Synthetic role','school')`, roleID, tenantID)
	exec(`INSERT INTO permission (id,tenant_id,code,name,resource,action)
VALUES ($1,$2,'cache_fixture:read','Synthetic permission','exam','read')`, permissionID, tenantID)
	exec(`INSERT INTO role_permission (tenant_id,role_id,permission_id) VALUES ($1,$2,$3)`, tenantID, roleID, permissionID)
	exec(`INSERT INTO user_role (tenant_id,user_id,role_id,data_scope)
VALUES ($1,$2,$3,'{"scope":"school"}')`, tenantID, actorID, roleID)
	exec(`INSERT INTO auth_session (tenant_id,user_id,token_hash,device_id,session_type,expires_at)
VALUES ($1,$2,$3,'synthetic-cache-device','public_device',now()+interval '1 hour')`, tenantID, actorID, token)

	// 两个装配实际存储的实例用不同的 PostgreSQL 与 Redis 连接，授权投影通过 Redis 共享。
	type gatewayStore struct {
		store    auth.Store
		uncached *auth.PostgresStore
		db       *sql.DB
		queries  atomic.Int64
		mu       sync.Mutex
		outcomes []string
		close    func() error
	}
	newGatewayStore := func() *gatewayStore {
		t.Helper()
		out := &gatewayStore{}
		open := func(pg config.PostgresConfig, _ ...database.QueryObserver) (*sql.DB, func() error, error) {
			return database.OpenPostgres(pg, database.QueryObserver{Observe: func(operation, outcome string, took time.Duration, slow bool) {
				out.queries.Add(1)
			}})
		}
		out.db = openRLSFixturePool(t, admin, dsn, open)
		cfg := testConfig()
		cfg.Auth.SessionGrantCacheEnabled = true
		cfg.Redis.Addr = redisAddress
		cfg.Redis.Password = os.Getenv("EDUGRADE_REDIS_TEST_PASSWORD")
		client, err := deps.NewRedisSessionGrantCacheClient(cfg.Redis)
		if err != nil {
			t.Fatal(err)
		}
		out.close = client.Close
		t.Cleanup(func() { _ = client.Close() })
		recoveryCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err := client.Ping(recoveryCtx).Err(); err != nil {
			t.Fatalf("isolated Redis fixture unavailable: %v", err)
		}
		cache := auth.NewRedisSessionGrantCache(client, cfg.ModelSecrets.ReviewEvidenceKey, func(outcome string) {
			out.mu.Lock()
			out.outcomes = append(out.outcomes, outcome)
			out.mu.Unlock()
		})
		t.Cleanup(func() {
			cleanupContext, cancelCleanup := context.WithTimeout(context.Background(), time.Second)
			defer cancelCleanup()
			_ = client.Del(cleanupContext, redisKeyPrefix+token).Err()
		})
		stores, err := NewPostgresApplicationStores(&Infrastructure{Config: cfg, DB: out.db, SessionGrantCache: cache})
		if err != nil {
			t.Fatal(err)
		}
		out.store = stores.Identity.Auth
		out.uncached = auth.NewPostgresStore(out.db)
		return out
	}
	first, second := newGatewayStore(), newGatewayStore()
	check := func(gw *gatewayStore, queryContext context.Context, want []string, outcome string) {
		t.Helper()
		gw.outcomes = nil
		user, err := gw.store.FindUserBySession(queryContext, token, time.Now().UTC())
		if err != nil || user.ID != actorID || user.TenantID != tenantID || !reflect.DeepEqual(user.Permissions, want) {
			t.Fatalf("unexpected session authorization: user=%+v error=%v, want permissions=%v", user, err, want)
		}
		if !reflect.DeepEqual(gw.outcomes, []string{outcome}) {
			t.Fatalf("cache outcomes %v, want %s", gw.outcomes, outcome)
		}
	}
	grants := []string{"cache_fixture:read"}
	check(first, ctx, grants, "miss")
	check(second, ctx, grants, "hit")
	if os.Getenv("EDUGRADE_SESSION_GRANT_CACHE_LOAD") == "1" {
		// 门禁照常验证业务结果。本机计时只用于观察，不将不同执行机的延迟当成确定性断言。
		first.db.SetMaxOpenConns(10)
		first.db.SetMaxIdleConns(5)
		for round, enabled := range []bool{false, true, true, false} {
			var store auth.Store = first.uncached
			if enabled {
				store = first.store
			}
			sample := measureSessionGrantCacheReads(t, store, sessionToken, actorID, first.db, &first.queries, func() {
				first.outcomes = nil
			})
			var hits int
			for _, outcome := range first.outcomes {
				if outcome == "hit" {
					hits++
				}
			}
			t.Logf("round=%d cache_enabled=%t reads=50 hit=%d postgres_observed_queries=%d http_p95=%s pool_waits=%d pool_wait_duration=%s",
				round+1, enabled, hits, sample.queries, sample.p95, sample.waits, sample.waitDuration)
		}
	}
	foreign := database.WithTenant(ctx, otherTenantID)
	at := time.Now().UTC()
	before, beforeErr := first.uncached.FindUserBySession(foreign, token, at)
	first.outcomes = nil
	after, afterErr := first.store.FindUserBySession(foreign, token, at)
	if !reflect.DeepEqual(before, after) || !errors.Is(afterErr, beforeErr) {
		t.Fatalf("foreign scope changed cached authentication: before=%+v err=%v, after=%+v err=%v", before, beforeErr, after, afterErr)
	}
	if beforeErr == nil && !reflect.DeepEqual(first.outcomes, []string{"stale"}) {
		t.Fatalf("foreign scope reused cached authorization: %v", first.outcomes)
	}
	exec(`UPDATE role_permission SET deleted_at=now() WHERE tenant_id=$1 AND role_id=$2`, tenantID, roleID)
	check(second, ctx, []string{}, "stale")
	check(first, ctx, []string{}, "hit")

	exec(`UPDATE auth_session SET locked_at=now() WHERE token_hash=$1`, token)
	if _, err := first.store.FindUserBySession(ctx, token, time.Now().UTC()); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("warm cache accepted a locked device: %v", err)
	}
	if user, err := second.store.FindUserBySessionForReauthentication(ctx, token, time.Now().UTC()); err != nil || user.ID != actorID {
		t.Fatalf("locked device could not reauthenticate: %v", err)
	}
	exec(`UPDATE auth_session SET locked_at=NULL WHERE token_hash=$1`, token)
	if err := second.close(); err != nil {
		t.Fatal(err)
	}
	check(second, ctx, []string{}, "read_error")
	exec(`UPDATE auth_session SET revoked_at=now() WHERE token_hash=$1`, token)
	if _, err := first.store.FindUserBySessionForReauthentication(ctx, token, time.Now().UTC()); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("warm cache accepted a revoked device: %v", err)
	}
}

type sessionCacheReadSample struct {
	authenticatedPoolSample
	queries int64
}

func measureSessionGrantCacheReads(t *testing.T, store auth.Store, token, actor string, db *sql.DB, queries *atomic.Int64, afterWarmup func()) sessionCacheReadSample {
	t.Helper()
	handler := auth.NewHandler(store, time.Hour)
	gateway := httptest.NewServer(auth.AccountAuthMiddleware(store)(http.HandlerFunc(handler.Me)))
	defer gateway.Close()
	const readers = 50
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	read := func() error {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, gateway.URL+"/api/v1/auth/me", nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+token)
		response, err := gateway.Client().Do(request)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		var body struct {
			User auth.User `json:"user"`
		}
		if response.StatusCode != http.StatusOK || json.NewDecoder(response.Body).Decode(&body) != nil || body.User.ID != actor {
			return errors.New("authenticated request did not return the expected account")
		}
		return nil
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	afterWarmup()
	start := make(chan struct{})
	times := make([]time.Duration, readers)
	var clients sync.WaitGroup
	for i := range readers {
		clients.Go(func() {
			<-start
			started := time.Now()
			if err := read(); err != nil {
				t.Error(err)
			}
			times[i] = time.Since(started)
		})
	}
	before := db.Stats()
	previousQueries := queries.Load()
	close(start)
	clients.Wait()
	after := db.Stats()
	slices.Sort(times)
	return sessionCacheReadSample{authenticatedPoolSample: authenticatedPoolSample{
		p95: times[(readers*95+99)/100-1], waits: after.WaitCount - before.WaitCount, waitDuration: after.WaitDuration - before.WaitDuration,
	}, queries: queries.Load() - previousQueries}
}
