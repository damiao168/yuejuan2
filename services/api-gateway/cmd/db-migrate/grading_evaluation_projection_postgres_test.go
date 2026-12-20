package main

import (
	"io"
	"testing"
	"testing/fstest"

	"edugrade-enterprise/services/api-gateway/migrations"
	"github.com/google/uuid"
)

func TestMigratePostgresGradingEvaluationDraftProjectionDeletion(t *testing.T) {
	ctx, connection, cfg := migrationTestDatabase(t)
	const repair = "000252_grading_evaluation_draft_projection_deletion.sql"
	plan, err := readMigrations(migrations.Files)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, item := range plan {
		if item.filename < repair {
			files[item.filename] = &fstest.MapFile{Data: []byte(item.sql)}
		}
	}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("apply migrations through 000251: %v", err)
	}

	tenant, draft, completed := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) int64 {
		t.Helper()
		result, err := connection.Exec(ctx, query, args...)
		if err != nil {
			t.Fatal(err)
		}
		return result.RowsAffected()
	}
	exec(`INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,$1::uuid::text,'Synthetic evaluation tenant','active')`, tenant)
	exec(`INSERT INTO grading_evaluation_run(id,tenant_id,run_key,display_name,model_reference,prompt_version,rubric_version,dataset_reference,dataset_sha256)
SELECT id,$1,id::text,'Synthetic run','model','prompt','rubric','synthetic',repeat('a',64)
FROM unnest($2::uuid[]) AS runs(id)`, tenant, []string{draft, completed})
	exec(`INSERT INTO grading_evaluation_slice_metric(tenant_id,run_id,dimension,slice_value,sample_count,mae,exact_rate,within_one_rate,severe_error_rate,false_zero_rate,false_full_rate,computed_at)
SELECT $1,id,'subject','mathematics',2,0,1,1,0,0,0,now() FROM unnest($2::uuid[]) AS runs(id)`, tenant, []string{draft, completed})
	exec(`INSERT INTO grading_evaluation_response_difficulty(tenant_id,run_id,response_key,response_fingerprint,difficulty_score,difficulty_band,normalized_error,severe_error,ocr_quality,answer_length,rubric_complexity,evidence_note,computed_at)
SELECT $1,id,'response-1',repeat('b',64),0,'low',0,false,'high','medium','low','offline_aligned_score_difference',now()
FROM unnest($2::uuid[]) AS runs(id)`, tenant, []string{draft, completed})
	exec(`UPDATE grading_evaluation_run SET status='completed',completed_at=now() WHERE tenant_id=$1 AND id=$2`, tenant, completed)

	deleteMetrics := `DELETE FROM grading_evaluation_slice_metric WHERE tenant_id=$1 AND run_id=$2`
	deleteDifficulty := `DELETE FROM grading_evaluation_response_difficulty WHERE tenant_id=$1 AND run_id=$2`
	// 在已有数据的旧库复现成功返回但零行删除，再确认升级自身不重算或移除现有投影。
	if metrics, difficulty := exec(deleteMetrics, tenant, draft), exec(deleteDifficulty, tenant, draft); metrics != 0 || difficulty != 0 {
		t.Fatalf("000251 deleted draft rows: metrics=%d difficulty=%d", metrics, difficulty)
	}
	body, err := migrations.Files.ReadFile(repair)
	if err != nil {
		t.Fatal(err)
	}
	files[repair] = &fstest.MapFile{Data: body}
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("upgrade populated 000251 database: %v", err)
	}
	assertProjections := func(runID string, want int) {
		t.Helper()
		var metrics, difficulty int
		err := connection.QueryRow(ctx, `SELECT
(SELECT count(*) FROM grading_evaluation_slice_metric WHERE tenant_id=$1 AND run_id=$2 AND sample_count=2),
(SELECT count(*) FROM grading_evaluation_response_difficulty WHERE tenant_id=$1 AND run_id=$2 AND response_key='response-1')`, tenant, runID).Scan(&metrics, &difficulty)
		if err != nil || metrics != want || difficulty != want {
			t.Fatalf("expected %d existing projections per table: metrics=%d difficulty=%d err=%v", want, metrics, difficulty, err)
		}
	}
	assertProjections(draft, 1)
	assertProjections(completed, 1)
	if metrics, difficulty := exec(deleteMetrics, tenant, draft), exec(deleteDifficulty, tenant, draft); metrics != 1 || difficulty != 1 {
		t.Fatalf("000252 did not delete both draft projections: metrics=%d difficulty=%d", metrics, difficulty)
	}
	assertProjections(draft, 0)
	assertProjections(completed, 1)
	if err := run(ctx, cfg, files, io.Discard); err != nil {
		t.Fatalf("recheck 000252 migration history: %v", err)
	}
	t.Log("000251 to 000252 preserved existing projections; explicit draft cleanup deleted one row in each table")
}
