package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// 基准在迁移后的隔离库执行。校验权限和各路由使用的范围后才记录耗时。
func BenchmarkSessionGrantCacheAuthenticatedReads(b *testing.B) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	redisAddress := strings.TrimSpace(os.Getenv("EDUGRADE_REDIS_TEST_ADDRESS"))
	if dsn == "" || redisAddress == "" {
		b.Skip("requires an isolated migrated PostgreSQL database and an isolated Redis instance")
	}
	ctx := b.Context()
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		b.Fatal("invalid PostgreSQL fixture configuration")
	}
	b.Cleanup(func() { _ = admin.Close() })
	var databaseName string
	if err := admin.QueryRowContext(ctx, "SELECT current_database()").Scan(&databaseName); err != nil {
		b.Fatal("failed to identify the PostgreSQL fixture database")
	}
	if !regexp.MustCompile(`^edugrade_ci_shared_[a-f0-9]{32}_test$`).MatchString(databaseName) {
		b.Fatal("use the isolated database created by prepare-postgres-tests")
	}

	tenant, actor, ownSchool, otherSchool := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	ownExam, otherExam, token := uuid.NewString(), uuid.NewString(), uuid.NewString()
	seed := func(statement string, args ...any) {
		b.Helper()
		if _, err := admin.ExecContext(ctx, statement, args...); err != nil {
			b.Fatal(err)
		}
	}
	seed(`INSERT INTO tenant (id,tenant_id,name,code,status) VALUES ($1,$1,'Synthetic school tenant',$1::uuid::text,'active')`, tenant)
	seed(`INSERT INTO school(id,tenant_id,name,code,status)
		VALUES ($1,$3,'Synthetic home school',$1::uuid::text,'active'),
		       ($2,$3,'Synthetic neighbor school',$2::uuid::text,'active')`, ownSchool, otherSchool, tenant)
	seed(`INSERT INTO app_user(id,tenant_id,school_id,username,display_name,password_hash,status,must_change_password)
		VALUES ($1,$2,$3,'phase031-user','Synthetic school administrator','unused','active',false)`, actor, tenant, ownSchool)
	seed(`INSERT INTO role(tenant_id,code,name,scope_type)
		VALUES ($1,'school_admin','Synthetic school administrator','school'), ($1,'grader','Synthetic grader','exam_task')`, tenant)
	seed(`INSERT INTO user_role(tenant_id,user_id,role_id,data_scope)
		SELECT r.tenant_id,$2,r.id,jsonb_build_object('scope',r.scope_type) FROM role r
		WHERE r.tenant_id=$1 AND r.code IN ('school_admin','grader')`, tenant, actor)
	seed(`INSERT INTO permission(tenant_id,code,name,resource,action)
		SELECT $1,'phase031:' || lpad(n::text,2,'0'),'Synthetic permission','phase031',n::text
		FROM generate_series(1,64) AS n`, tenant)
	seed(`INSERT INTO role_permission(tenant_id,role_id,permission_id)
		SELECT r.tenant_id,r.id,p.id FROM role r JOIN permission p ON p.tenant_id=r.tenant_id
		WHERE r.tenant_id=$1 AND p.resource='phase031' AND
		  (r.code='school_admin' OR (r.code='grader' AND p.code <= 'phase031:32'))`, tenant)
	seed(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
		SELECT CASE WHEN n=1 THEN id ELSE gen_random_uuid() END,$1,school_id,'Synthetic exam ' || n,
		       'math','quiz',10,'draft','ai_assisted','manual_after_confirmation',$6
		FROM (VALUES ($2::uuid,$4::uuid),($3::uuid,$5::uuid)) AS schools(school_id,id)
		CROSS JOIN generate_series(1,24) AS n`, tenant, ownSchool, otherSchool, ownExam, otherExam, actor)
	seed(`INSERT INTO auth_session(tenant_id,user_id,token_hash,session_type,device_id,expires_at,last_seen_at)
		VALUES ($1,$2,$3,'public_device','phase031-device',now()+interval '1 hour',now())`, tenant, actor, HashToken(token))

	login := "auth_load_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	password := strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedLogin := pgx.Identifier{login}.Sanitize()
	if _, err := admin.ExecContext(ctx, "CREATE ROLE "+quotedLogin+" LOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT PASSWORD '"+password+"'"); err != nil {
		b.Fatal("failed to create isolated runtime login")
	}
	b.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(cleanup, "DROP ROLE "+quotedLogin); err != nil {
			b.Error("failed to remove isolated runtime login")
		}
	})
	seed("GRANT edugrade_tenant_runtime TO " + quotedLogin)

	runtimeURL, err := url.Parse(dsn)
	if err != nil || (runtimeURL.Scheme != "postgres" && runtimeURL.Scheme != "postgresql") {
		b.Fatal("expected a PostgreSQL fixture URL")
	}
	runtimeURL.Path = "/" + databaseName
	runtimeURL.User = url.UserPassword(login, password)
	query := runtimeURL.Query()
	for _, key := range []string{"database", "dbname", "password", "user"} {
		query.Del(key)
	}
	runtimeURL.RawQuery = query.Encode()
	var observedQueries atomic.Int64
	pool, closePool, err := db.OpenPostgres(config.PostgresConfig{
		DSN: runtimeURL.String(), TenantRLSEnabled: true, MaxOpenConns: 10, MaxIdleConns: 5,
		StatementTimeout: 15 * time.Second, LockTimeout: 5 * time.Second,
	}, db.QueryObserver{Observe: func(string, string, time.Duration, bool) { observedQueries.Add(1) }})
	if err != nil {
		b.Fatal("failed to open restricted application pool")
	}
	b.Cleanup(func() { _ = closePool() })

	redisClient, err := deps.NewRedisSessionGrantCacheClient(config.RedisConfig{
		Addr: redisAddress, Username: os.Getenv("EDUGRADE_REDIS_TEST_USERNAME"), Password: os.Getenv("EDUGRADE_REDIS_TEST_PASSWORD"),
	})
	if err != nil {
		b.Fatal("failed to create isolated Redis client")
	}
	b.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = redisClient.Del(cleanup, sessionGrantCacheKey(HashToken(token))).Err()
		_ = redisClient.Close()
	})
	timing := &grantReadTimings{}
	var hits, stale atomic.Int64
	cached := NewPostgresStore(pool).WithSessionGrantCache(NewRedisSessionGrantCache(
		timedGrantRedis{Cmdable: redisClient, timing: timing}, "synthetic-benchmark-key-do-not-use-in-deployment",
		func(outcome string) {
			switch outcome {
			case "hit":
				hits.Add(1)
			case "stale":
				stale.Add(1)
			}
		},
	))
	uncached := NewPostgresStore(pool)

	for b.Loop() {
		for _, path := range []string{"/api/v1/auth/me", "/api/v1/auth/sessions"} {
			for round, enabled := range []bool{false, true, true, false} {
				selected := uncached
				if enabled {
					selected = cached
				}
				store := timedGrantStore{PostgresStore: selected, timing: timing}
				handler := NewHandler(store, time.Hour)
				serve := handler.Me
				authenticate := AccountAuthMiddleware(store)
				if path == "/api/v1/auth/sessions" {
					serve = handler.ListSessions
					authenticate = AccountSessionListAuthMiddleware(store)
				}
				// 账户详情返回组织范围，会话列表只用已认证的租户和用户。两者都要读取当前授权。
				gateway := httptest.NewServer(authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					user, _ := UserFromContext(r.Context())
					scope, _ := AccessScopeFromContext(r.Context())
					if user.ID != actor || len(user.Roles) != 2 || len(user.Permissions) != 64 {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					if (path == "/api/v1/auth/me" && (!scope.AllowsExam(ownExam) || scope.AllowsExam(otherExam))) ||
						(path == "/api/v1/auth/sessions" && scope.HasDataAccess()) {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					serve(w, r)
				})))
				sampleCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				warmGrantReadPool(b, sampleCtx, pool)
				read := func() error {
					request, err := http.NewRequestWithContext(sampleCtx, http.MethodGet, gateway.URL+path, nil)
					if err != nil {
						return err
					}
					request.Header.Set("Authorization", "Bearer "+token)
					response, err := gateway.Client().Do(request)
					if err != nil {
						return err
					}
					defer response.Body.Close()
					if response.StatusCode != http.StatusOK {
						return fmt.Errorf("authenticated GET returned %d", response.StatusCode)
					}
					if path == "/api/v1/auth/sessions" {
						var body struct {
							Sessions []DeviceSession `json:"sessions"`
						}
						if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
							return err
						}
						if len(body.Sessions) != 1 || !body.Sessions[0].Current {
							return fmt.Errorf("session list did not return the current session")
						}
					}
					_, err = io.Copy(io.Discard, response.Body)
					return err
				}
				if err := read(); err != nil {
					cancel()
					gateway.Close()
					b.Fatal(err)
				}
				if enabled {
					before := hits.Load()
					if err := read(); err != nil || hits.Load() <= before {
						cancel()
						gateway.Close()
						b.Fatalf("Redis projection was not served during warmup: %v", err)
					}
				}
				timing.clear()
				hits.Store(0)
				previousQueries, previousPool := observedQueries.Load(), pool.Stats()
				latencies, errors := parallelGrantReads(read)
				currentPool := pool.Stats()
				cancel()
				gateway.Close()
				for _, err := range errors {
					if err != nil {
						b.Fatal(err)
					}
				}
				b.Logf("route=%s round=%d cache_enabled=%t reads=%d hit=%d postgres_observed_queries=%d http_p50=%s http_p95=%s pool_waits=%d pool_wait_duration=%s session_p95=%s scope_p95=%s handler_sql_p95=%s redis_getrange_p95=%s",
					path, round+1, enabled, len(latencies), hits.Load(), observedQueries.Load()-previousQueries,
					grantPercentile(latencies, 50), grantPercentile(latencies, 95),
					currentPool.WaitCount-previousPool.WaitCount, currentPool.WaitDuration-previousPool.WaitDuration,
					grantPercentile(timing.session, 95), grantPercentile(timing.scope, 95), grantPercentile(timing.list, 95), grantPercentile(timing.redis, 95))
			}
		}
	}

	// 再填充投影并提交角色授权变更。下一次读取必须看到变更，即使旧投影仍在 Redis。
	if user, err := cached.FindUserBySession(ctx, HashToken(token), time.Now()); err != nil || len(user.Permissions) != 64 {
		b.Fatalf("warm cached session failed before revocation: %v", err)
	}
	beforeHits := hits.Load()
	if _, err := cached.FindUserBySession(ctx, HashToken(token), time.Now()); err != nil || hits.Load() <= beforeHits {
		b.Fatalf("Redis projection was not served before revocation: %v", err)
	}
	beforeStale := stale.Load()
	seed(`UPDATE role_permission rp SET deleted_at=now() FROM permission p
		WHERE rp.tenant_id=$1 AND p.tenant_id=rp.tenant_id AND p.id=rp.permission_id AND p.code='phase031:64'`, tenant)
	if user, err := cached.FindUserBySession(ctx, HashToken(token), time.Now()); err != nil || len(user.Permissions) != 63 || stale.Load() <= beforeStale {
		b.Fatalf("first post-commit session read did not observe revocation: %v", err)
	}
}

type grantReadTimings struct {
	mu             sync.Mutex
	session, scope []time.Duration
	list, redis    []time.Duration
}

func (s *grantReadTimings) add(series *[]time.Duration, started time.Time) {
	elapsed := time.Since(started)
	s.mu.Lock()
	*series = append(*series, elapsed)
	s.mu.Unlock()
}

func (s *grantReadTimings) clear() {
	s.mu.Lock()
	s.session, s.scope, s.list, s.redis = nil, nil, nil, nil
	s.mu.Unlock()
}

type timedGrantStore struct {
	*PostgresStore
	timing *grantReadTimings
}

func (s timedGrantStore) FindUserBySession(ctx context.Context, token string, now time.Time) (User, error) {
	defer s.timing.add(&s.timing.session, time.Now())
	return s.PostgresStore.FindUserBySession(ctx, token, now)
}

func (s timedGrantStore) ResolveAccessScope(ctx context.Context, user User) (AccessScope, error) {
	defer s.timing.add(&s.timing.scope, time.Now())
	return s.PostgresStore.ResolveAccessScope(ctx, user)
}

func (s timedGrantStore) ListSessions(ctx context.Context, tenant, actor, token string, now time.Time) ([]DeviceSession, error) {
	defer s.timing.add(&s.timing.list, time.Now())
	return s.PostgresStore.ListSessions(ctx, tenant, actor, token, now)
}

type timedGrantRedis struct {
	redis.Cmdable
	timing *grantReadTimings
}

func (c timedGrantRedis) GetRange(ctx context.Context, key string, start, end int64) *redis.StringCmd {
	defer c.timing.add(&c.timing.redis, time.Now())
	return c.Cmdable.GetRange(ctx, key, start, end)
}

func warmGrantReadPool(b *testing.B, ctx context.Context, pool *sql.DB) {
	b.Helper()
	// 同时借出五条连接，让每轮从相同的空闲上限启动。额外物理连接仍按现有上限建立。
	for range 5 {
		connection, err := pool.Conn(ctx)
		if err != nil {
			b.Fatal(err)
		}
		defer connection.Close()
		if err := connection.PingContext(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func parallelGrantReads(read func() error) ([]time.Duration, []error) {
	const readers = 50
	start := make(chan struct{})
	var group sync.WaitGroup
	times, failures := make([]time.Duration, readers), make([]error, readers)
	for i := range readers {
		group.Go(func() {
			<-start
			begin := time.Now()
			failures[i] = read()
			times[i] = time.Since(begin)
		})
	}
	close(start)
	group.Wait()
	return times, failures
}

func grantPercentile(values []time.Duration, percentile int) time.Duration {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	return values[(len(values)*percentile+99)/100-1]
}
