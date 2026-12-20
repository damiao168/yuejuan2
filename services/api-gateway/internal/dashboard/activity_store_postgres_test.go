package dashboard

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func openDashboardPostgresTest(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL test DSN required")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = admin.Close() })
	schema := "dashboard_test_" + uuid.NewString()[:8]
	if _, err := admin.ExecContext(t.Context(), `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Error(err)
		}
	})
	config.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func dashboardSchoolScope(t *testing.T, tenantID string, schoolIDs ...string) auth.AccessScope {
	t.Helper()
	scope, err := auth.ResolveDeclaredAccessScope(auth.User{
		ID:       uuid.NewString(),
		TenantID: tenantID,
		Roles:    []string{"school_admin"},
		DataScope: map[string]any{
			"school_admin": map[string]any{"scope": "school", "school_ids": schoolIDs},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func TestPostgresActivityListRecentScopesBeforeOrderingAndLimit(t *testing.T) {
	db := openDashboardPostgresTest(t)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE activity_event (
		id uuid PRIMARY KEY, tenant_id uuid NOT NULL, school_id uuid NOT NULL, exam_id uuid NOT NULL,
		event_type text NOT NULL DEFAULT 'exam.updated', target_type text NOT NULL DEFAULT 'exam',
		target_id uuid, title text NOT NULL DEFAULT '', summary text NOT NULL DEFAULT '',
		severity text NOT NULL DEFAULT 'info', happened_at timestamptz NOT NULL, action_path text NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}

	const (
		otherSchool = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		otherExam   = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		older       = "00000000-0000-4000-8000-000000000009"
		tieLow      = "00000000-0000-4000-8000-000000000002"
		tieHigh     = "00000000-0000-4000-8000-000000000003"
		sameSchool  = "00000000-0000-4000-8000-000000000004"
		otherSite   = "00000000-0000-4000-8000-000000000005"
		foreign     = "00000000-0000-4000-8000-000000000006"
	)
	tenant, school, exam := uuid.NewString(), uuid.NewString(), uuid.NewString()
	foreignTenant, foreignSchool, foreignExam := uuid.NewString(), uuid.NewString(), uuid.NewString()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, row := range []struct {
		id, tenantID, schoolID, examID string
		offset                         time.Duration
	}{
		{older, tenant, school, exam, -time.Hour},
		{tieLow, tenant, school, exam, 0},
		{tieHigh, tenant, school, exam, 0},
		{sameSchool, tenant, school, otherExam, time.Hour},
		{otherSite, tenant, otherSchool, uuid.NewString(), 2 * time.Hour},
		{foreign, foreignTenant, foreignSchool, foreignExam, 3 * time.Hour},
	} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO activity_event (id,tenant_id,school_id,exam_id,happened_at) VALUES ($1,$2,$3,$4,$5)`,
			row.id, row.tenantID, row.schoolID, row.examID, now.Add(row.offset)); err != nil {
			t.Fatal(err)
		}
	}

	// 同时放入格式错误的 ID、大写的现存 ID 和外租户的规范 ID，检查筛选仍受原文本匹配和租户边界约束。
	store := NewPostgresActivityStore(db)
	for _, test := range []struct {
		name  string
		scope auth.AccessScope
		limit int
		want  []string
	}{
		{
			name:  "tenant orders by time then ID",
			scope: auth.AccessScope{TenantID: tenant, TenantWide: true},
			limit: 3,
			want:  []string{otherSite, sameSchool, tieHigh},
		},
		{
			name:  "school filters before applying limit",
			scope: dashboardSchoolScope(t, tenant, "invalid-school-id", school, strings.ToUpper(otherSchool), foreignSchool),
			limit: 3,
			want:  []string{sameSchool, tieHigh, tieLow},
		},
		{
			name: "class uses exam membership",
			scope: auth.AccessScope{
				TenantID:  tenant,
				SchoolIDs: []string{school, otherSchool},
				ExamIDs:   []string{"invalid-exam-id", exam, strings.ToUpper(otherExam), foreignExam},
			},
			limit: 3,
			want:  []string{tieHigh, tieLow, older},
		},
		{
			name:  "school with no canonical members",
			scope: dashboardSchoolScope(t, tenant, strings.ToUpper(otherSchool)),
			limit: 5,
		},
		{
			name:  "class with no canonical exam members",
			scope: auth.AccessScope{TenantID: tenant, ExamIDs: []string{strings.ToUpper(otherExam)}},
			limit: 5,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			activities, err := store.ListRecent(t.Context(), tenant, test.scope, test.limit)
			if err != nil {
				t.Fatal(err)
			}
			ids := make([]string, 0, len(activities))
			for _, activity := range activities {
				ids = append(ids, activity.ID)
			}
			if !slices.Equal(ids, test.want) {
				t.Fatalf("activity IDs=%v, want %v", ids, test.want)
			}
		})
	}
}
