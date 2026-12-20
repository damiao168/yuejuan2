package server

import (
	"edugrade-enterprise/services/api-gateway/internal/deps"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/platformschools"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func TestPublicSchoolNameRouteDoesNotExposePlatformSchoolReadModel(t *testing.T) {
	stores := NewMemoryApplicationStores()
	schools := platformschools.NewMemoryStore()
	schools.PutSchool(platformschools.PlatformSchoolSummary{TenantID: "private-id", SchoolID: "private-school", Code: "known", Name: "学校名称", Status: "active", Administrator: platformschools.AdministratorSummary{Username: "private-account"}})
	stores.PlatformSchools = schools
	router := NewRouterWithApplicationStores(testConfig(), logger.New(io.Discard, "error"), nil, files.NewMemoryObjectStorage(), stores)
	for _, path := range []string{"/api/v1/public/schools/known", "/api/v1/public/schools/platform", "/api/v1/public/schools/missing", "/api/v1/platform/schools"} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		switch path {
		case "/api/v1/public/schools/known":
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "学校名称") || strings.Contains(rec.Body.String(), "private-") {
				t.Fatalf("public=%d %s", rec.Code, rec.Body)
			}
		case "/api/v1/platform/schools":
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("platform guard=%d %s", rec.Code, rec.Body)
			}
		default:
			if rec.Code != http.StatusNotFound {
				t.Fatalf("unknown=%d %s", rec.Code, rec.Body)
			}
		}
	}
}

func TestPublicSchoolLookupQuotaSharedByTwoRedisRouters(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("EDUGRADE_REDIS_TEST_ADDRESS"))
	if address == "" {
		t.Skip("EDUGRADE_REDIS_TEST_ADDRESS is required for the real Redis route test")
	}
	cfg := testConfig()
	cfg.Redis.Addr = address
	cfg.Auth.LoginLimiterFailClosed = true
	cfg.Security.TrustedProxyCIDRs = []string{"192.0.2.0/24"}
	makeRouter := func() http.Handler {
		t.Helper()
		client, err := deps.NewRedisRequestLimiterClient(cfg.Redis)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		stores := NewMemoryApplicationStores()
		schools := platformschools.NewMemoryStore()
		schools.PutSchool(platformschools.PlatformSchoolSummary{TenantID: "fixture-school", Code: "known", Name: "合成学校", Status: "active"})
		stores.PlatformSchools = schools
		logg := logger.New(io.Discard, "error")
		modules := NewApplicationModules(ApplicationDependencies{
			Config: cfg, ObjectStore: files.NewMemoryObjectStorage(),
			PublicSchoolLimiter: platformschools.NewRedisPublicSchoolReadLimiter(client),
		}, stores)
		return NewRouterComplete(RouterDependencies{Config: cfg, Logger: logg, Modules: modules})
	}
	routers := []http.Handler{makeRouter(), makeRouter()}
	// 使用两个代理和两个网关，但来源不变。换代码也不能获得一份新额度。
	id := uuid.New()
	copy(id[:], []byte{0x20, 0x01, 0x0d, 0xb8})
	source := netip.AddrFrom16(id)
	proxies := []string{"192.0.2.10", "192.0.2.11"}
	lookup := func(server int, ip netip.Addr, code string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/public/schools/"+code, nil)
		req.RemoteAddr = net.JoinHostPort(proxies[server], "12345")
		req.Header.Set("X-Forwarded-For", "198.51.100.9, "+ip.String())
		response := httptest.NewRecorder()
		routers[server].ServeHTTP(response, req)
		return response
	}

	const requests = 64
	codes := []string{"known", "missing"}
	results := make(chan *httptest.ResponseRecorder, requests)
	start := make(chan struct{})
	var group sync.WaitGroup
	for index := range requests {
		group.Go(func() {
			<-start
			results <- lookup(index%len(routers), source, codes[index%len(codes)])
		})
	}
	close(start)
	group.Wait()
	close(results)
	allowed, limited := 0, 0
	for response := range results {
		switch response.Code {
		case http.StatusOK, http.StatusNotFound:
			allowed++
		case http.StatusTooManyRequests:
			limited++
			if response.Header().Get("Retry-After") != "60" ||
				response.Header().Get("X-EduGrade-Error-Code") != "school_lookup_rate_limited" {
				t.Errorf("rate limit contract changed: headers=%v", response.Header())
			}
		default:
			t.Errorf("public school route returned %d: %s", response.Code, response.Body)
		}
	}
	if allowed != 60 || limited != requests-60 {
		t.Fatalf("two routers admitted %d and limited %d lookups, want 60 and %d", allowed, limited, requests-60)
	}
	if response := lookup(1, source.Next(), "known"); response.Code != http.StatusOK {
		t.Fatalf("independent source was not admitted: %d %s", response.Code, response.Body)
	}
}
