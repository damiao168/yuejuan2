package main

import (
	"errors"
	"io"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMigratePostgresLegacyConfigurationTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const migration = "000253_legacy_configuration_tenant_rls.sql"
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename < migration {
			files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
		}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply migrations through 000252: %v", err)
	}

	tenantA, tenantB, ownerA, ownerB := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO tenant(id,tenant_id,code,name,status)
SELECT id,id,id::text,'Synthetic legacy configuration tenant','active' FROM unnest($1::uuid[]) AS tenants(id)`, []string{tenantA, tenantB})
	exec(`INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
VALUES ($1,$2,'synthetic-legacy-owner','Synthetic owner','unused','active'),
       ($3,$4,'synthetic-legacy-owner','Synthetic owner','unused','active')`, ownerA, tenantA, ownerB, tenantB)

	tables := []struct {
		name, label, insert string
	}{
		{"review_comment_template", "title", `INSERT INTO review_comment_template(id,tenant_id,owner_id,created_by,updated_by,title,content,shortcut)
VALUES ($1,$2,$3,$3,$3,$4,'synthetic comment',left($1::uuid::text,8))`},
		{"scanner_profile", "name", `INSERT INTO scanner_profile(id,tenant_id,created_by,device_fingerprint,name,dpi,duplex,color_mode,paper_size,auto_rotate,compression,template_preset)
VALUES ($1,$2,$3,'synthetic-device',$4,300,true,'grayscale','A4',true,'pdf','synthetic')`},
	}
	oldA, oldB := uuid.NewString(), uuid.NewString()
	for _, table := range tables {
		exec(table.insert, oldA, tenantA, ownerA, "historical-a")
		exec(table.insert, oldB, tenantB, ownerB, "historical-b")
	}
	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000252 database: %v", err)
	}
	var latest string
	if err := conn.QueryRow(ctx, `SELECT max(filename) FROM schema_migration`).Scan(&latest); err != nil || latest != migration {
		t.Fatalf("schema migration ledger latest=%q err=%v", latest, err)
	}

	// 每次切换事务内角色和租户。复用连接可检查维护事务结束后无作用域请求仍被拒绝。
	withScope := func(scope string, check func(pgx.Tx) error) error {
		return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE edugrade_tenant_runtime"); err != nil {
				return err
			}
			if scope != "" {
				if _, err := tx.Exec(ctx, `SELECT set_config('edugrade.tenant_id', $1, true)`, scope); err != nil {
					return err
				}
			}
			return check(tx)
		})
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			var enabled, forced bool
			err := conn.QueryRow(ctx, `SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE oid=$1::regclass`, "public."+table.name).Scan(&enabled, &forced)
			if err != nil || !enabled || !forced {
				t.Fatalf("RLS enabled=%t forced=%t err=%v", enabled, forced, err)
			}
			assertRead := func(scope string, wantA, wantB int) {
				t.Helper()
				err := withScope(scope, func(tx pgx.Tx) error {
					var countA, countB int
					query := "SELECT count(*) FILTER (WHERE id=$1 AND " + table.label + "='historical-a'), count(*) FILTER (WHERE id=$2 AND " + table.label + "='historical-b') FROM " + table.name
					if err := tx.QueryRow(ctx, query, oldA, oldB).Scan(&countA, &countB); err != nil {
						return err
					}
					if countA != wantA || countB != wantB {
						t.Errorf("scope %q sees historical rows (%d,%d), want (%d,%d)", scope, countA, countB, wantA, wantB)
					}
					return nil
				})
				if err != nil {
					t.Fatalf("scope %q read: %v", scope, err)
				}
			}
			assertRead("", 0, 0)
			assertRead(tenantA, 1, 0)
			assertRead(tenantB, 0, 1)
			assertRead("maintenance", 1, 1)
			assertRead("", 0, 0)

			fresh := uuid.NewString()
			err = withScope(tenantA, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, table.insert, fresh, tenantA, ownerA, "updated-a"); err != nil {
					return err
				}
				for _, mutation := range []struct {
					query string
					id    string
					want  int64
				}{
					{"UPDATE " + table.name + " SET " + table.label + "='updated'", fresh, 1},
					{"UPDATE " + table.name + " SET " + table.label + "='updated'", oldB, 0},
					{"DELETE FROM " + table.name, fresh, 1},
					{"DELETE FROM " + table.name, oldB, 0},
				} {
					result, err := tx.Exec(ctx, mutation.query+" WHERE id=$1", mutation.id)
					if err != nil {
						return err
					}
					if result.RowsAffected() != mutation.want {
						t.Errorf("%s affected %d rows, want %d", mutation.query, result.RowsAffected(), mutation.want)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatalf("tenant writes: %v", err)
			}
			for _, scope := range []string{"", tenantB} {
				err = withScope(scope, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, table.insert, uuid.NewString(), tenantA, ownerA, "blocked-a")
					return err
				})
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
					t.Fatalf("scope %q must reject writes for other or missing tenant: %v", scope, err)
				}
			}
			assertRead("maintenance", 1, 1)
		})
	}
}
