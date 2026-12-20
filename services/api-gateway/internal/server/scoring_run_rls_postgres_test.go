package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestScoringRunTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	// 与迁移回归共用两个学校的试题和答卷。每校既有取消中断的运行，也有等待观察回执、尚未汇总的条目。
	seed, err := os.ReadFile(filepath.Join("..", "..", "cmd", "db-migrate", "testdata", "grading_answer_rule_rls_seed.sql"))
	if err != nil {
		t.Fatal(err)
	}
	bookmarkExec(t, admin, string(seed)+"\n"+scoringRecoveryRLSFixture)
	worker := maintenanceRLSFixturePool(t, admin, dsn)
	runtime := workerruntime.NewPostgresStore(worker).WithMaintenancePool(worker)
	coordinator := grading.NewScoringCoordinator(grading.NewPostgresStore(worker), runtime, scoringImageExecutor{}, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	maintenance := db.WithTenantMaintenance(ctx)

	// 维护池本身不授予全校可见性。显式切换后两种扫描都要找到两校记录，写入时由测试触发器核对实际租户。
	var visible int
	if err := worker.QueryRowContext(ctx, `SELECT count(*) FROM scoring_run WHERE idempotency_key IN ('scope-cancel','scope-resume')`).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	if visible != 0 {
		t.Fatalf("unscoped worker read %d scoring runs before recovery", visible)
	}
	if err := coordinator.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var untouched int
	if err := worker.QueryRowContext(maintenance, `SELECT count(*) FROM scoring_run
WHERE (idempotency_key='scope-cancel' AND status='cancelling')
   OR (idempotency_key='scope-resume' AND status='queued' AND queued_count=0)`).Scan(&untouched); err != nil || untouched != 4 {
		t.Fatalf("unexpected runs after unscoped pass: untouched=%d err=%v", untouched, err)
	}
	if err := coordinator.RunOnce(maintenance); err != nil {
		t.Fatal(err)
	}
	var cancelled, resumed int
	err = worker.QueryRowContext(maintenance, `SELECT
 count(DISTINCT r.tenant_id) FILTER (WHERE r.idempotency_key='scope-cancel' AND r.status='cancelled'
   AND r.cancelled_at IS NOT NULL AND item.processing_status='cancelled'),
 count(DISTINCT r.tenant_id) FILTER (WHERE r.idempotency_key='scope-resume' AND r.status='processing'
   AND r.queued_count=1 AND item.processing_status='waiting_dependency')
FROM scoring_run r JOIN scoring_run_item item ON item.tenant_id=r.tenant_id AND item.scoring_run_id=r.id`).Scan(&cancelled, &resumed)
	if err != nil || cancelled != 2 || resumed != 2 {
		t.Fatalf("scoring coordinator tenant counts: cancelled=%d resumed=%d err=%v", cancelled, resumed, err)
	}
	if err := worker.QueryRowContext(ctx, `SELECT count(*) FROM scoring_run`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("worker retained scoring scope: visible=%d err=%v", visible, err)
	}
}

const scoringRecoveryRLSFixture = `
CREATE TEMP TABLE scoring_recovery_fixture ON COMMIT DROP AS
SELECT f.*,gen_random_uuid() AS profile_id,gen_random_uuid() AS snapshot_id,gen_random_uuid() AS input_id
FROM pg_temp.grading_answer_rule_fixture f;

INSERT INTO subject_profile(id,tenant_id,code,education_stage,subject_code,version)
SELECT profile_id,tenant_id,'synthetic-scoring-rls','junior','physics',1 FROM pg_temp.scoring_recovery_fixture;
INSERT INTO exam_question_snapshot(id,tenant_id,exam_id,question_id,subject_profile_id,subject_profile_version,
 archetype_code,allowed_evidence_types,risk_tier,profile_snapshot_json,archetype_snapshot_json,rubric_snapshot_json,
 scoring_policy_snapshot_json,content_hash)
SELECT snapshot_id,tenant_id,exam_id,question_id,profile_id,1,'exact_text','["exact_text"]','R1','{}','{}','{}',
 '{"mode":"RULE_AUTO"}',repeat('c',64) FROM pg_temp.scoring_recovery_fixture;
INSERT INTO answer_input_version(id,tenant_id,answer_segment_id,submission_id,crop_file_asset_id,crop_sha256,
 template_content_hash,answer_scope,members_json,input_hash)
SELECT input_id,tenant_id,segment_id,submission_id,asset_id,repeat('a',64),repeat('b',64),'question','[{}]',repeat('d',64)
FROM pg_temp.scoring_recovery_fixture;
INSERT INTO scoring_run(tenant_id,exam_id,idempotency_key,status,total_count,started_by)
SELECT f.tenant_id,f.exam_id,b.command,b.status,1,f.actor_id
FROM pg_temp.scoring_recovery_fixture f CROSS JOIN (VALUES ('scope-cancel','cancelling'),('scope-resume','queued')) b(command,status);
INSERT INTO scoring_run_item(tenant_id,scoring_run_id,answer_segment_id,question_id,input_version_id,assessment_snapshot_id,route)
SELECT f.tenant_id,r.id,f.segment_id,f.question_id,f.input_id,f.snapshot_id,'observe_rule'
FROM pg_temp.scoring_recovery_fixture f JOIN scoring_run r ON r.tenant_id=f.tenant_id AND r.exam_id=f.exam_id;

CREATE FUNCTION scoring_recovery_require_tenant() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR current_setting('edugrade.tenant_id',true) IS DISTINCT FROM NEW.tenant_id::text THEN
    RAISE EXCEPTION 'scoring recovery did not bind the row tenant';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER scoring_recovery_run_scope BEFORE UPDATE ON scoring_run
FOR EACH ROW EXECUTE FUNCTION scoring_recovery_require_tenant();
CREATE TRIGGER scoring_recovery_item_scope BEFORE UPDATE ON scoring_run_item
FOR EACH ROW EXECUTE FUNCTION scoring_recovery_require_tenant();
`
