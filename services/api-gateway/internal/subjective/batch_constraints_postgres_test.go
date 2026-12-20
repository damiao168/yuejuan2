package subjective

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresSubjectiveRunIdentityAndBatchConstraints(t *testing.T) {
	_, db, tenantID := diagnosticsPostgresDB(t)
	store, _, actorID, execution, _ := seedRemediationCompletion(t, db, tenantID)
	batch, err := store.CreateBatch(t.Context(), tenantID, actorID, CreateBatchInput{
		IdempotencyKey: "batch-constraint", SegmentIDs: []string{execution.Context.SegmentID},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 从已通过外键检查的真实记录复制请求，单独验证重复身份不会写出第二条运行。
	for _, tc := range []struct {
		query      string
		id         string
		code       string
		constraint string
	}{
		{`INSERT INTO subjective_grading_run
		  (tenant_id,answer_segment_id,answer_version,question_id,rubric_version,model_version,prompt_version,request_id)
		  SELECT tenant_id,answer_segment_id,answer_version,question_id,rubric_version,model_version,prompt_version,request_id
		  FROM subjective_grading_run WHERE tenant_id=$1::uuid AND id=$2::uuid`, execution.Run.ID, "23505", "uq_subjective_grading_run_request"},
		{`UPDATE subjective_grading_run SET status='published' WHERE tenant_id=$1::uuid AND id=$2::uuid`, execution.Run.ID, "23514", "chk_subjective_grading_run_status"},
		{`UPDATE subjective_grading_batch SET succeeded_count=total_count+1 WHERE tenant_id=$1::uuid AND id=$2::uuid`, batch.ID, "23514", "chk_subjective_grading_batch_counts"},
	} {
		_, err := db.ExecContext(t.Context(), tc.query, tenantID, tc.id)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != tc.code || pgErr.ConstraintName != tc.constraint {
			t.Errorf("expected %s (%s), got %v", tc.constraint, tc.code, err)
		}
	}

	var count, succeeded int
	if err := db.QueryRowContext(t.Context(), `SELECT
	  (SELECT count(*) FROM subjective_grading_run WHERE tenant_id=$1::uuid AND request_id=$2),
	  (SELECT succeeded_count FROM subjective_grading_batch WHERE tenant_id=$1::uuid AND id=$3::uuid)`,
		tenantID, execution.Run.RequestID, batch.ID).Scan(&count, &succeeded); err != nil || count != 1 || succeeded != 0 {
		t.Fatalf("invalid write changed run identity or batch counters: runs=%d succeeded=%d err=%v", count, succeeded, err)
	}
	var indexReady bool
	if err := db.QueryRowContext(t.Context(), `SELECT EXISTS (
	  SELECT 1 FROM pg_index WHERE indexrelid=to_regclass('public.idx_subjective_grading_run_batch')
	  AND indrelid='public.subjective_grading_run'::regclass AND indisvalid AND indisready
	  AND pg_get_indexdef(indexrelid,1,false)='tenant_id' AND pg_get_indexdef(indexrelid,2,false)='batch_id')`).Scan(&indexReady); err != nil || !indexReady {
		t.Fatalf("migration lacks usable tenant/batch lookup index: %v", err)
	}
}
