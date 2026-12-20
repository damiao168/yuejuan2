package org

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestTenantTimezonePostgresReadsOnlyRequestedActiveTenant(t *testing.T) {
	f := newCohortPostgresFixture(t)
	ctx := t.Context()
	otherTenant := uuid.NewString()
	if _, err := f.db.ExecContext(ctx, `
INSERT INTO tenant(id, tenant_id, name, code, status, timezone)
VALUES($1, $1, 'Other synthetic org', 'other', 'active', 'America/Los_Angeles')`, otherTenant); err != nil {
		t.Fatal(err)
	}
	dayBoundary := time.Date(2026, 4, 1, 6, 59, 59, 0, time.UTC)
	// 洛杉矶回拨前后都为 01:30。保留该时点的偏移才能区分这两个时刻。
	for _, sample := range []struct {
		tenantID string
		instant  time.Time
		zone     string
		want     string
	}{
		{f.tenant, dayBoundary, "Asia/Shanghai", "2026-04-01T14:59:59+08:00"},
		{otherTenant, dayBoundary, "America/Los_Angeles", "2026-03-31T23:59:59-07:00"},
		{otherTenant, time.Date(2026, 11, 1, 8, 30, 0, 0, time.UTC), "America/Los_Angeles", "2026-11-01T01:30:00-07:00"},
		{otherTenant, time.Date(2026, 11, 1, 9, 30, 0, 0, time.UTC), "America/Los_Angeles", "2026-11-01T01:30:00-08:00"},
	} {
		got, err := f.store.TenantLocalTime(ctx, sample.tenantID, sample.instant)
		if err != nil || !got.Equal(sample.instant) || got.Location().String() != sample.zone || got.Format(time.RFC3339) != sample.want {
			t.Fatalf("tenant %s local time=%v (%s) err=%v want=%s (%s)", sample.tenantID, got, got.Location(), err, sample.want, sample.zone)
		}
	}
	if _, err := f.db.ExecContext(ctx, `UPDATE tenant SET deleted_at=now() WHERE id=$1`, otherTenant); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.TenantLocalTime(ctx, otherTenant, dayBoundary); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted tenant timezone lookup: %v", err)
	}
}
