package files

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresFileAssetUUIDPredicatesKeepScopeAndLifecycle(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	ctx := t.Context()
	_, err = database.ExecContext(ctx, `CREATE TEMP TABLE submission (id uuid, tenant_id uuid, student_id uuid, deleted_at timestamptz);
CREATE TEMP TABLE file_asset (
  id uuid, tenant_id uuid, school_id uuid, exam_id uuid, submission_id uuid, owner_type text NOT NULL DEFAULT 'test', owner_id uuid,
  original_name text NOT NULL DEFAULT 'test.pdf', content_type text NOT NULL DEFAULT 'application/pdf', size_bytes bigint NOT NULL DEFAULT 10,
  hash_sha256 text NOT NULL DEFAULT 'hash', storage_bucket text NOT NULL DEFAULT 'test', storage_key text NOT NULL DEFAULT 'files/test',
  visibility text NOT NULL DEFAULT 'private', uploaded_by uuid, lifecycle_status text NOT NULL DEFAULT 'active', revision bigint NOT NULL DEFAULT 1,
  last_storage_error text, delete_attempts int NOT NULL DEFAULT 0, last_storage_error_at timestamptz, retention_until timestamptz,
  legal_hold boolean NOT NULL DEFAULT false, verified_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(),
  deleted_at timestamptz, updated_at timestamptz
)`)
	if err != nil {
		t.Fatal(err)
	}
	const tenant = "aaaaaaaa-0000-4000-8000-000000000001"
	const otherTenant = "aaaaaaaa-0000-4000-8000-000000000002"
	const owner = "bbbbbbbb-0000-4000-8000-000000000001"
	const active = "cccccccc-0000-4000-8000-000000000001"
	const unowned = "cccccccc-0000-4000-8000-000000000002"
	const foreign = "cccccccc-0000-4000-8000-000000000003"
	_, err = database.ExecContext(ctx, `INSERT INTO file_asset(id,tenant_id,owner_id) VALUES ($1,$2,$3),($4,$2,NULL),($5,$6,$3)`, active, tenant, owner, unowned, foreign, otherTenant)
	if err != nil {
		t.Fatal(err)
	}
	store := NewPostgresStore(database)
	for _, target := range []struct{ owner, id string }{{owner, active}, {"", unowned}, {strings.ToUpper(owner), ""}, {"bad", ""}} {
		asset, found, err := store.FindDuplicate(ctx, tenant, "test", target.owner, "hash")
		if err != nil || found != (target.id != "") || asset.ID != target.id {
			t.Fatalf("duplicate owner=%q asset=%q found=%v err=%v, want %q", target.owner, asset.ID, found, err, target.id)
		}
	}
	asset, err := store.Get(ctx, tenant, active)
	if err != nil || asset.ID != active || asset.Revision != 1 {
		t.Fatalf("active file lookup asset=%#v err=%v", asset, err)
	}
	for _, missing := range []string{strings.ToUpper(active), "bad", foreign} {
		if _, err := store.Get(ctx, tenant, missing); !errors.Is(err, ErrNotFound) {
			t.Fatalf("lookup %q: %v", missing, err)
		}
		if _, err := store.MarkMissing(ctx, tenant, missing, 1); !errors.Is(err, ErrNotFound) {
			t.Fatalf("update %q: %v", missing, err)
		}
	}
	if _, err := store.GetScoped(ctx, auth.AccessScope{TenantID: tenant}, strings.ToUpper(active)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("scoped noncanonical lookup: %v", err)
	}
	if _, err := store.MarkMissing(ctx, tenant, active, 99); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision did not return conflict: %v", err)
	}
	asset, err = store.MarkMissing(ctx, tenant, active, 1)
	if err != nil || asset.Lifecycle != LifecycleMissingObject || asset.Revision != 2 {
		t.Fatalf("marked missing asset=%#v err=%v", asset, err)
	}
	if _, err := store.Get(ctx, tenant, active); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file read: %v", err)
	}
	if _, err := store.Delete(ctx, tenant, active); err != nil {
		t.Fatalf("delete missing file: %v", err)
	}
	if _, err := store.Delete(ctx, tenant, active); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted file read: %v", err)
	}
}
