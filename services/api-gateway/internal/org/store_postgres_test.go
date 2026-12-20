package org

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
)

func TestOrganizationHandlersRejectMalformedUUIDInsideCursor(t *testing.T) {
	// 外层游标可解码，最后一段却不是数据库产生的规范编号，应在查询前返回 400。
	h := NewHandler(NewPostgresStore(nil), nil)
	cursor := pagination.EncodeParts("A01", "00000000000000000000000000000001")
	for path, list := range map[string]http.HandlerFunc{"/api/v1/students": h.ListStudents, "/api/v1/tenants": h.ListTenants} {
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), auth.User{TenantID: auth.PlatformTenantID}), http.MethodGet, path+"?cursor="+cursor, nil)
		rec := httptest.NewRecorder()
		list(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_pagination") {
			t.Fatalf("%s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestPostgresOrganizationWritesCheckParentTenant(t *testing.T) {
	raw, err := os.ReadFile("store_postgres.go")
	if err != nil {
		t.Fatalf("read postgres store: %v", err)
	}
	sqlText := compactSQL(string(raw))
	for want, expected := range map[string]int{
		"FROM school WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL":                                          2,
		"FROM school WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL":                                              1,
		"FROM grade WHERE tenant_id = $1 AND id = $3::uuid AND school_id = $2::uuid AND deleted_at IS NULL FOR SHARE":        1,
		"FROM school_class WHERE tenant_id = $1 AND id = $3::uuid AND school_id = $2::uuid AND deleted_at IS NULL FOR SHARE": 1,
	} {
		if got := strings.Count(sqlText, want); got != expected {
			t.Fatalf("parent tenant check %q appears %d times, want %d", want, got, expected)
		}
	}
}

func compactSQL(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
