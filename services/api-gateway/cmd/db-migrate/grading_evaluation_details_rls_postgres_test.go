package main

import (
	"errors"
	"fmt"
	"io"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestMigratePostgresGradingEvaluationDetailsTenantRLS(t *testing.T) {
	ctx, conn, cfg := migrationTestDatabase(t)
	const previous = "000253_legacy_configuration_tenant_rls.sql"
	const migration = "000254_grading_evaluation_details_tenant_rls.sql"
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
		t.Fatalf("apply through 000253: %v", err)
	}
	assertLedger := func(want string) {
		t.Helper()
		var latest string
		if err := conn.QueryRow(ctx, `SELECT max(filename) FROM public.schema_migration`).Scan(&latest); err != nil || latest != want {
			t.Fatalf("latest migration=%q want=%q err=%v", latest, want, err)
		}
	}
	assertLedger(previous)

	tables := []struct {
		name, insert string
	}{
		{"grading_evaluation_observation", `INSERT INTO public.grading_evaluation_observation(
 tenant_id,run_id,response_key,response_fingerprint,reference_kind,subject,archetype,ocr_quality,
 answer_length,rubric_complexity,reference_score,model_score,max_score,reference_score_band)
 VALUES ($1,$2,$3,repeat('a',64),'gold','mathematics','synthetic','high','medium','low',0,0,4,'zero')`},
		{"grading_evaluation_response_difficulty", `INSERT INTO public.grading_evaluation_response_difficulty(
 tenant_id,run_id,response_key,response_fingerprint,difficulty_score,difficulty_band,normalized_error,
 severe_error,ocr_quality,answer_length,rubric_complexity,evidence_note,computed_at)
 VALUES ($1,$2,$3,repeat('a',64),0,'low',0,false,'high','medium','low','offline_aligned_score_difference',now())`},
		{"grading_evaluation_slice_metric", `INSERT INTO public.grading_evaluation_slice_metric(
 tenant_id,run_id,dimension,slice_value,sample_count,mae,exact_rate,within_one_rate,severe_error_rate,
 false_zero_rate,false_full_rate,computed_at)
 VALUES ($1,$2,'subject',$3,1,0,1,1,0,0,0,now())`},
	}
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	runA, runB := uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, fixture := range []struct{ tenant, run, key string }{
		{tenantA, runA, "historical-a"}, {tenantB, runB, "historical-b"},
	} {
		exec(`INSERT INTO public.tenant(id,tenant_id,code,name,status)
 VALUES ($1,$1,$1::uuid::text,'Synthetic evaluation tenant','active')`, fixture.tenant)
		exec(`INSERT INTO public.grading_evaluation_run(
 id,tenant_id,run_key,display_name,model_reference,prompt_version,rubric_version,dataset_reference,dataset_sha256)
 VALUES ($1,$2,'rls-fixture','synthetic','fixture-model','p1','r1','fixture',repeat('b',64))`, fixture.run, fixture.tenant)
		for _, table := range tables {
			exec(table.insert, fixture.tenant, fixture.run, fixture.key)
		}
	}
	exec(`UPDATE public.grading_evaluation_run SET status='completed',completed_at=now() WHERE id=$1`, runB)

	snapshotSQL := func(table string) string {
		relation := pgx.Identifier{"public", table}.Sanitize()
		return `SELECT COALESCE((SELECT to_jsonb(row_data)::text FROM ` + relation + ` row_data WHERE run_id=$1),''),
 COALESCE((SELECT to_jsonb(row_data)::text FROM ` + relation + ` row_data WHERE run_id=$2),'')`
	}
	// 保存两个历史租户的完整行。升级要保留身份和内容，行数相同也可能掩盖数据改写。
	snapshots := make(map[string][2]string, len(tables))
	for _, table := range tables {
		var before [2]string
		if err := conn.QueryRow(ctx, snapshotSQL(table.name), runA, runB).Scan(&before[0], &before[1]); err != nil || before[0] == "" || before[1] == "" {
			t.Fatalf("capture historical rows for %s: %v", table.name, err)
		}
		snapshots[table.name] = before
	}

	body, err := migrations.Files.ReadFile(migration)
	if err != nil {
		t.Fatal(err)
	}
	files[migration] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000253 database: %v", err)
	}
	assertLedger(migration)

	// 事务结束后复用同一连接。维护事务结束后，无租户请求仍应看不到历史行。
	withScope := func(scope string, verify func(pgx.Tx) error) error {
		return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL ROLE edugrade_tenant_runtime"); err != nil {
				return err
			}
			if scope != "" {
				if _, err := tx.Exec(ctx, `SELECT set_config('edugrade.tenant_id',$1,true)`, scope); err != nil {
					return err
				}
			}
			return verify(tx)
		})
	}
	if err := withScope("", func(tx pgx.Tx) error {
		var role string
		var bypass bool
		if err := tx.QueryRow(ctx, `SELECT rolname,rolsuper OR rolbypassrls FROM pg_roles WHERE rolname=current_user`).Scan(&role, &bypass); err != nil {
			return err
		}
		if role != "edugrade_tenant_runtime" || bypass {
			return fmt.Errorf("unexpected runtime role %q (bypass=%t)", role, bypass)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			var enabled, forced bool
			var policies, expected int
			err := conn.QueryRow(ctx, `
SELECT relation.relrowsecurity,relation.relforcerowsecurity,
 count(policy.oid),count(policy.oid) FILTER (
   WHERE policy.polname='edugrade_tenant_isolation' AND policy.polcmd='*' AND policy.polpermissive
     AND policy.polroles=ARRAY[0::oid] AND policy.polqual IS NOT NULL AND policy.polwithcheck IS NOT NULL
 )
FROM pg_class relation LEFT JOIN pg_policy policy ON policy.polrelid=relation.oid
WHERE relation.oid=$1::regclass
GROUP BY relation.relrowsecurity,relation.relforcerowsecurity`, "public."+table.name).Scan(&enabled, &forced, &policies, &expected)
			if err != nil || !enabled || !forced || policies != 1 || expected != 1 {
				t.Fatalf("catalog enabled=%t forced=%t policies=%d matching=%d err=%v", enabled, forced, policies, expected, err)
			}

			before := snapshots[table.name]
			for _, visibility := range []struct {
				name, scope string
				want        [2]string
			}{
				{"unscoped", "", [2]string{}},
				{"tenant A", tenantA, [2]string{before[0], ""}},
				{"tenant B", tenantB, [2]string{"", before[1]}},
				{"maintenance", "maintenance", before},
				{"unscoped after maintenance", "", [2]string{}},
			} {
				err := withScope(visibility.scope, func(tx pgx.Tx) error {
					var got [2]string
					if err := tx.QueryRow(ctx, snapshotSQL(table.name), runA, runB).Scan(&got[0], &got[1]); err != nil {
						return err
					}
					if got != visibility.want {
						return errors.New("historical rows changed or were visible outside tenant scope")
					}
					return nil
				})
				if err != nil {
					t.Fatalf("%s: %v", visibility.name, err)
				}
			}

			for _, scope := range []string{"", tenantB} {
				err := withScope(scope, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, table.insert, tenantA, runA, "blocked")
					return err
				})
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
					t.Fatalf("expected RLS insert rejection for scope %q: %v", scope, err)
				}
			}
			if err := withScope(tenantA, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, table.insert, tenantA, runA, "new"); err != nil {
					return err
				}
				relation := pgx.Identifier{"public", table.name}.Sanitize()
				for _, query := range []string{
					"UPDATE " + relation + " SET run_id=run_id WHERE run_id=$1",
					"DELETE FROM " + relation + " WHERE run_id=$1",
				} {
					tag, err := tx.Exec(ctx, query, runB)
					if err != nil {
						return err
					}
					if tag.RowsAffected() != 0 {
						return errors.New("cross-tenant mutation affected a historical row")
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("tenant writes: %v", err)
			}
		})
	}
}
