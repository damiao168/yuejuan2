package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/org"
	"edugrade-enterprise/services/api-gateway/internal/platformschools"
	"github.com/google/uuid"
)

func TestPublicSchoolBoundariesWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	owner := e2eOpenMigratedPostgresTestDB(t, dsn)
	runtime := panelRoleRLSPostgresDB(t, owner, dsn)
	router := e2ePostgresRLSRouter(runtime, maintenanceRLSFixturePool(t, owner, dsn))
	store := platformschools.NewPostgresStore(runtime)
	tenant, school := uuid.NewString(), uuid.NewString()
	bookmarkExec(t, owner, `INSERT INTO tenant(id,tenant_id,name,code,status)
VALUES($1,$1,'Synthetic school','public-name-fixture','active')`, tenant)
	bookmarkExec(t, owner, `INSERT INTO school(id,tenant_id,name,code,status)
VALUES($1,$2,'Private campus','campus-name-fixture','active')`, school, tenant)
	const path = "/api/v1/public/schools/"
	platform := db.WithTenant(t.Context(), auth.PlatformTenantID)
	// 匿名只可按租户代码核对名称。平台可查经营汇总，但不能因此直读学校行。
	check := func(wantVisible bool) {
		t.Helper()
		var hidden bool
		err := runtime.QueryRowContext(platform, `SELECT row_security_active('public.school')
 AND NOT EXISTS (SELECT FROM school WHERE id=$1)
 AND NOT EXISTS (SELECT FROM tenant WHERE id=$2)`, school, tenant).Scan(&hidden)
		if err != nil || !hidden {
			t.Fatalf("platform read a private school: %v", err)
		}
		summaries, err := store.ListSummaries(platform, 7)
		if err != nil {
			t.Fatal(err)
		}
		matched := 0
		for _, item := range summaries {
			if item.TenantID == tenant {
				matched++
				if item.SchoolID != school {
					t.Fatal("wrong school in platform summary")
				}
			}
		}
		if wantVisible && matched != 1 || !wantVisible && matched != 0 {
			t.Fatalf("summary count=%d want visible=%t", matched, wantVisible)
		}
		if !wantVisible {
			e2eExpectStatus(t, router, http.MethodGet, path+"public-name-fixture", "", "", http.StatusNotFound)
			return
		}
		rec := e2eExpectStatus(t, router, http.MethodGet, path+"public-name-fixture", "", "", http.StatusOK)
		var result map[string]map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || len(result) != 1 || len(result["school"]) != 2 ||
			result["school"]["name"] != "Synthetic school" || result["school"]["code"] != "public-name-fixture" ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected public projection: %v", err)
		}
	}
	check(true)
	// 平台按名称或代码查目录；学校即使误传全局列表参数，也不能读到别校目录。
	organizations := org.NewPostgresStore(runtime)
	filter := org.TenantListFilter{Query: "public-name-fixture"}
	entries, err := organizations.ListTenants(platform, auth.PlatformTenantID, true, filter)
	if err != nil || len(entries) != 1 || entries[0].ID != tenant || entries[0].Status != "active" {
		t.Fatalf("platform directory: entries=%d err=%v", len(entries), err)
	}
	if ready, err := organizations.HasManagedTenant(platform); err != nil || !ready {
		t.Fatalf("platform onboarding did not see managed schools: %v", err)
	}
	local := db.WithTenant(t.Context(), tenant)
	if own, err := organizations.ListTenants(local, tenant, false, filter); err != nil || len(own) != 1 || own[0].ID != tenant {
		t.Fatalf("school did not see its own tenant: %v", err)
	}
	if all, err := organizations.ListTenants(local, tenant, true, org.TenantListFilter{}); err != nil || len(all) != 0 {
		t.Fatalf("school accessed the platform directory: entries=%d err=%v", len(all), err)
	}
	for _, code := range []string{"missing", "platform", "campus-name-fixture"} {
		e2eExpectStatus(t, router, http.MethodGet, path+code, "", "", http.StatusNotFound)
	}
	bookmarkExec(t, owner, "UPDATE school SET deleted_at=now() WHERE id=$1", school)
	check(false)
	bookmarkExec(t, owner, "UPDATE school SET deleted_at=NULL WHERE id=$1", school)
	check(true)
	bookmarkExec(t, owner, "UPDATE tenant SET status='disabled' WHERE id=$1", tenant)
	e2eExpectStatus(t, router, http.MethodGet, path+"public-name-fixture", "", "", http.StatusNotFound)
}
