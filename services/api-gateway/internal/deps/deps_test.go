package deps

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
)

func TestNewRedisCheckerConfiguresACLAndTLS(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caFile, []byte("not-a-certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewRedisChecker(config.RedisConfig{
		Addr:       "redis:6379",
		TLSEnabled: true,
		TLSCAFile:  caFile,
	}); err == nil || !strings.Contains(err.Error(), "contains no valid certificates") {
		t.Fatalf("invalid Redis CA must fail startup, got %v", err)
	}

	checker, closeRedis, err := NewRedisChecker(config.RedisConfig{
		Addr:     "redis:6379",
		Username: "edugrade-api",
		Password: "test-password",
		DB:       2,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer closeRedis()
	options := checker.client.Options()
	if options.Username != "edugrade-api" || options.Password != "test-password" || options.DB != 2 {
		t.Fatalf("unexpected Redis ACL options: %#v", options)
	}
}

func TestRedisRequestLimiterClientKeepsDedicatedTimeoutAndRetryPolicy(t *testing.T) {
	cfg := config.RedisConfig{
		Addr: "redis:6379", Username: "fixture-limiter", Password: "fixture-password", DB: 2,
		TLSEnabled: true, TLSServerName: "redis.example.test",
	}
	checker, closeChecker, err := NewRedisChecker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeChecker()
	client, err := NewRedisRequestLimiterClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	options := client.Options()
	if options.Addr != cfg.Addr || options.Username != cfg.Username || options.Password != cfg.Password ||
		options.DB != cfg.DB || options.TLSConfig == nil || options.TLSConfig.ServerName != cfg.TLSServerName {
		t.Fatal("lookup limiter lost shared Redis configuration")
	}
	if options.MaxRetries != 0 || !options.ContextTimeoutEnabled ||
		options.DialTimeout != 500*time.Millisecond || options.ReadTimeout != 500*time.Millisecond ||
		options.WriteTimeout != 500*time.Millisecond || options.PoolTimeout != 500*time.Millisecond ||
		options.MaxActiveConns != 10 {
		t.Fatal("lookup limiter lost its bounded non-retrying transport")
	}
	// 新增公开查询时，登录和依赖探针需要保留原有 Redis 客户端的超时及重试口径。
	primary := checker.client.Options()
	if primary.MaxRetries != 3 || primary.ContextTimeoutEnabled || primary.ReadTimeout != 3*time.Second {
		t.Fatal("public lookup changed the existing Redis client policy")
	}
}

func TestCheckAllOnlyBlocksReadinessForRequiredDependencies(t *testing.T) {
	results, ready := CheckAll(context.Background(), time.Second, []Checker{
		StaticChecker{CheckerName: "postgres"},
		NotConfiguredChecker{CheckerName: "ai_service", DetailText: "optional"},
	})
	if !ready {
		t.Fatal("optional dependency must not block readiness")
	}
	if len(results) != 2 || !results[0].Required || results[1].Required || results[1].Status != "not_configured" {
		t.Fatalf("unexpected dependency results: %#v", results)
	}

	_, ready = CheckAll(context.Background(), time.Second, []Checker{
		StaticChecker{CheckerName: "postgres", Err: errors.New("offline")},
	})
	if ready {
		t.Fatal("required dependency failure must block readiness")
	}
}

func TestCheckAllSharesEarliestDeadlineAcrossProbes(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		request, config, want time.Duration
	}{
		{"shorter_request", time.Millisecond, time.Second, time.Millisecond},
		{"shorter_configuration", time.Second, 50 * time.Millisecond, 50 * time.Millisecond},
		{"reserve_response_time", time.Minute, time.Minute, 4500 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tc.request)
				defer cancel()
				started := make(chan time.Time, 2)
				blocked := NewAuthRateLimiterChecker(nil).WithProbe(func(ctx context.Context) error {
					deadline, _ := ctx.Deadline()
					started <- deadline
					<-ctx.Done()
					return ctx.Err()
				})
				start := time.Now()
				results, ready := CheckAll(ctx, tc.config, []Checker{
					blocked, blocked, StaticChecker{CheckerName: "postgres"},
					NotConfiguredChecker{CheckerName: "qdrant"}, StatusChecker{CheckerName: "ai_service", StatusValue: "mock"},
				})
				if ready || len(results) != 5 || time.Since(start) != tc.want || len(started) != 2 {
					t.Fatalf("elapsed=%s started=%d ready=%t results=%#v", time.Since(start), len(started), ready, results)
				}
				for i := range 2 {
					if deadline := <-started; !deadline.Equal(start.Add(tc.want)) ||
						results[i].Status != "error" || results[i].Error != context.DeadlineExceeded.Error() {
						t.Fatalf("probe %d deadline=%v result=%#v", i, deadline, results[i])
					}
				}
				if results[2].Name != "postgres" || results[2].Status != "ok" || results[2].DurationMS != 0 ||
					results[3].Status != "not_configured" || results[4].Status != "mock" {
					t.Fatalf("lost completed probes behind timed-out dependencies: %#v", results)
				}
			})
		})
	}
}

func TestProbeSetBoundsLateCallsAndRecoversAfterRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 模拟底层连接仍在等待自身的读超时。重复探测只允许有限次进入该依赖，其他依赖照常检查。
		release := make(chan struct{})
		var calls atomic.Int32
		blocked := NewAuthRateLimiterChecker(nil).WithProbe(func(context.Context) error {
			calls.Add(1)
			<-release
			return nil
		})
		probes := NewProbeSet([]Checker{blocked, StaticChecker{CheckerName: "postgres"}}, nil)
		limit := cap(probes.slots[0])
		var last []CheckResult
		for range limit + 3 {
			results, ready := probes.CheckAll(t.Context(), time.Millisecond)
			if ready || results[0].Status != "error" || results[1].Status != "ok" {
				t.Fatalf("unexpected readiness while blocked: %#v", results)
			}
			last = results
		}
		if got := int(calls.Load()); got != limit {
			t.Fatalf("started %d blocked calls, want %d", got, limit)
		}
		close(release)
		synctest.Wait()
		if len(probes.slots[0]) != 0 || last[0].Status != "error" {
			t.Fatal("late completion retained a slot or overwrote the timed-out result")
		}
		if _, ready := probes.CheckAll(t.Context(), time.Millisecond); !ready || int(calls.Load()) != limit+1 {
			t.Fatal("probe did not recover after slow calls drained")
		}
	})
}

func TestCheckAllSkipsAlreadyCanceledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var called atomic.Bool
	checker := NewAuthRateLimiterChecker(nil).WithProbe(func(context.Context) error {
		called.Store(true)
		return nil
	})
	results, ready := CheckAll(ctx, time.Minute, []Checker{checker})
	if called.Load() || ready || results[0].Error != context.Canceled.Error() {
		t.Fatalf("canceled readiness started a probe or returned success: %#v", results)
	}
}

func TestAuthRateLimiterDegradationBlocksReadiness(t *testing.T) {
	checker := NewAuthRateLimiterChecker(func() bool { return true })
	if err := checker.Check(context.Background()); err == nil {
		t.Fatal("degraded authentication rate limiter must block readiness")
	}
}

func TestAuthRateLimiterReadinessProbeCanRecoverState(t *testing.T) {
	degraded := true
	checker := NewAuthRateLimiterChecker(func() bool { return degraded }).WithProbe(func(context.Context) error {
		degraded = false
		return nil
	})
	if err := checker.Check(context.Background()); err != nil {
		t.Fatalf("successful probe must clear stale degraded state: %v", err)
	}

	probeFailure := errors.New("limiter write unavailable")
	checker = NewAuthRateLimiterChecker(func() bool { return false }).WithProbe(func(context.Context) error { return probeFailure })
	if err := checker.Check(context.Background()); !errors.Is(err, probeFailure) {
		t.Fatalf("probe failure must block readiness, got %v", err)
	}
}

func TestMinIOCheckerRequiresConfiguredBucketToExist(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/edugrade-files/" && r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
			return
		}
		if r.Method != http.MethodHead || r.URL.Path != "/edugrade-files/" {
			t.Fatalf("unexpected MinIO readiness request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	checker, err := NewMinIOChecker(config.MinIOConfig{
		Endpoint:  strings.TrimPrefix(server.URL, "http://"),
		AccessKey: "test-app-access",
		SecretKey: "test-app-secret",
	}, "edugrade-files")
	if err != nil {
		t.Fatal(err)
	}
	if err := checker.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "restore it") {
		t.Fatalf("missing bucket must fail readiness with recovery guidance, got %v", err)
	}
}

func TestPostgresCheckerDoesNotOverrideConfiguredPoolLimits(t *testing.T) {
	database, err := sql.Open("pgx", "postgres://test:test@127.0.0.1:5432/test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(17)

	_ = NewPostgresChecker(database)
	if database.Stats().MaxOpenConnections != 17 {
		t.Fatalf("readiness checker changed configured pool ceiling: %d", database.Stats().MaxOpenConnections)
	}
}

func TestHTTPProbeUsesBoundedClientAndRequestDeadline(t *testing.T) {
	if httpProbeClient.Timeout != 5*time.Second {
		t.Fatalf("probe client timeout = %v", httpProbeClient.Timeout)
	}

	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	probe := NewAIServiceChecker(config.AIServiceConfig{URL: server.URL}, "test")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- probe.Check(ctx)
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not connect to local upstream")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled probe error = %v", err)
	}
}

func TestHTTPProbeRejectsRedirectWithoutForwardingProbeHeaders(t *testing.T) {
	var forwarded atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Header.Get("api-key") != "synthetic-probe-key" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer upstream.Close()
	probe := NewQdrantChecker(config.QdrantConfig{URL: upstream.URL, APIKey: "synthetic-probe-key"})
	if err := probe.Check(t.Context()); err == nil || err.Error() != "qdrant health endpoint returned 302" {
		t.Fatalf("redirect must surface as an unhealthy probe, got %v", err)
	}
	if forwarded.Load() {
		t.Fatal("redirect destination received the probe request")
	}
}
