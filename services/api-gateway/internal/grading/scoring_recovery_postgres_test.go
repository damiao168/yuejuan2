package grading

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresScoringRecoveryCoordinatorTakeover(t *testing.T) {
	ctx, ownerDB := newDurableScoringFixture(t)
	ownerDB.SetMaxOpenConns(1)
	var schema string
	var ownerPID int
	if err := ownerDB.QueryRowContext(ctx, `SELECT current_schema(),pg_backend_pid()`).Scan(&schema, &ownerPID); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = schema + ",public"
	contenderDB := stdlib.OpenDB(*cfg)
	contenderDB.SetMaxOpenConns(1)
	defer contenderDB.Close()
	controlDB := stdlib.OpenDB(*cfg)
	defer controlDB.Close()

	aiReviewExec(t, ctx, ownerDB, "CREATE TABLE ai_grade (LIKE public.ai_grade INCLUDING ALL)")
	tenant, actor, exam, submission, run := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	aiReviewExec(t, ctx, ownerDB, `INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1,$1,'Synthetic takeover',$2,'active')`, tenant, "recovery-"+tenant)
	aiReviewExec(t, ctx, ownerDB, `INSERT INTO submission(id,tenant_id,exam_id,candidate_no,source_type,status,collected_by) VALUES($1,$2,$3,'synthetic','manual_import','created',$4)`, submission, tenant, exam, actor)
	aiReviewExec(t, ctx, ownerDB, `INSERT INTO scoring_run(id,tenant_id,exam_id,idempotency_key,status,total_count,queued_count,started_by) VALUES($1,$2,$3,'takeover','processing',1,1,$4)`, run, tenant, exam, actor)
	item := seedBlockedReviewItem(t, ctx, ownerDB, tenant, actor, exam, submission, run, "14", "observe_rule")
	// 规则成绩已经提交，但条目投影还没更新。恢复需要采用持久成绩，不能重复生成成绩。
	aiReviewExec(t, ctx, ownerDB, `UPDATE scoring_run_item SET processing_status='queued',reason_code='',next_action='wait' WHERE scoring_run_id=$1`, run)
	aiReviewExec(t, ctx, ownerDB, `INSERT INTO question_grade(tenant_id,exam_id,submission_id,question_id,answer_segment_id,scoring_run_id,source,status,score,max_score,confirmed_by) VALUES($1,$2,$3,$4,$5,$6,'rule_confirmed','confirmed',5,5,$7)`, tenant, exam, submission, item.question, item.segment, run, actor)
	var startRevision int64
	if err := ownerDB.QueryRowContext(ctx, `SELECT revision FROM scoring_run_item WHERE scoring_run_id=$1`, run).Scan(&startRevision); err != nil {
		t.Fatal(err)
	}

	newCoordinator := func(database *sql.DB) *ScoringCoordinator {
		runtime := workerruntime.NewPostgresStore(database)
		return NewScoringCoordinator(NewPostgresStore(database), runtime, &coordinatorFixtureImages{db: database, runtime: runtime}, time.Minute)
	}
	owner, contender := newCoordinator(ownerDB), newCoordinator(contenderDB)
	blocker, err := controlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	var blockerPID int
	if err := blocker.QueryRowContext(ctx, `SELECT pg_backend_pid() FROM scoring_run WHERE id=$1 FOR UPDATE`, run).Scan(&blockerPID); err != nil {
		t.Fatal(err)
	}
	// 先锁住父运行，观察所有者已取得会话锁但尚未更新条目。另一个协调器应立即跳过同一运行。
	done := make(chan error, 1)
	go func() { done <- owner.RunOnce(ctx) }()
	waitCtx, stopWait := context.WithTimeout(ctx, 5*time.Second)
	defer stopWait()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var held bool
		if err := controlDB.QueryRowContext(waitCtx, `
SELECT $2=ANY(pg_blocking_pids($1)) AND EXISTS(
  SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='advisory' AND granted
)`, ownerPID, blockerPID).Scan(&held); err != nil {
			t.Fatal(err)
		}
		if held {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("owner exited before reaching the locked run: %v", err)
		case <-waitCtx.Done():
			t.Fatal("owner did not hold a recovery lock while waiting for the parent row")
		case <-ticker.C:
		}
	}
	attempt, endAttempt := context.WithTimeout(ctx, 2*time.Second)
	err = contender.RunOnce(attempt)
	endAttempt()
	if err != nil {
		t.Fatalf("competing recovery must skip the owned run without waiting: %v", err)
	}
	// 仅终止本测试记录的 PostgreSQL 会话，复现容器退出。它的事务与会话锁都应由数据库回收。
	var terminated bool
	if err := controlDB.QueryRowContext(ctx, `SELECT pg_terminate_backend($1)`, ownerPID).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("terminate recovery owner: %t %v", terminated, err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("recovery continued after its owning session was terminated")
		}
	case <-ctx.Done():
		t.Fatal("owner did not return after its session was terminated")
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	attempt, endAttempt = context.WithTimeout(ctx, 5*time.Second)
	defer endAttempt()
	if err := contender.RunOnce(attempt); err != nil {
		t.Fatalf("recover after session loss with one connection: %v", err)
	}
	var residualLock bool
	if err := contenderDB.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM pg_locks WHERE pid=pg_backend_pid() AND locktype='advisory' AND granted
)`).Scan(&residualLock); err != nil || residualLock {
		t.Fatalf("successful recovery returned a locked session to the pool: %t %v", residualLock, err)
	}

	var completed, updated time.Time
	var revision int64
	var status, decision string
	var grades int
	readState := func() {
		t.Helper()
		if err := contenderDB.QueryRowContext(ctx, `
SELECT r.completed_at,r.updated_at,r.status,item.revision,item.decision_status,
       (SELECT count(*) FROM question_grade WHERE scoring_run_id=r.id)
FROM scoring_run r JOIN scoring_run_item item ON item.scoring_run_id=r.id WHERE r.id=$1
`, run).Scan(&completed, &updated, &status, &revision, &decision, &grades); err != nil {
			t.Fatal(err)
		}
	}
	readState()
	if status != "completed" || decision != "auto_confirmed" || revision != startRevision+1 || grades != 1 {
		t.Fatalf("recovered state: status=%s decision=%s revision=%d->%d grades=%d", status, decision, startRevision, revision, grades)
	}
	firstCompleted, firstUpdated := completed, updated
	replayStore := NewPostgresStore(contenderDB)
	if _, err := replayStore.projectRuleCandidate(ctx, tenant, run, item.segment, "auto_confirmed", "", "none"); err != nil {
		t.Fatal(err)
	}
	if _, err := replayStore.RefreshScoringRun(ctx, tenant, run); err != nil {
		t.Fatal(err)
	}
	readState()
	if !completed.Equal(firstCompleted) || !updated.Equal(firstUpdated) || revision != startRevision+1 || grades != 1 {
		t.Fatalf("replay altered completion or revision: %s / %s revision=%d grades=%d", completed, updated, revision, grades)
	}
}
