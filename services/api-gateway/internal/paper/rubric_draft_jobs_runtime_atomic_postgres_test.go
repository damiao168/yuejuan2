package paper

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresRubricDraftRuntimeSettlementRollsBackWithDomainResult(t *testing.T) {
	ctx, database, _, migrate := newRubricDraftArchivePostgresFixture(t)
	migrate()
	record, _, _ := seedRubricDraftArchivePostgresExam(t, ctx, database, false)
	store := NewPostgresStore(database)
	seedRubricDraftJob(t, store, record)
	claimed, err := store.claimRubricDraftJob(ctx, time.Minute, record.Job.ID)
	if err != nil || claimed == nil {
		t.Fatalf("claim rubric: %#v %v", claimed, err)
	}
	runtime := workerruntime.NewPostgresStore(database)
	task, err := runtime.GetBySource(ctx, record.TenantID, workerruntime.RubricDraftSourceType, record.Job.ID)
	if err != nil {
		t.Fatal(err)
	}

	readSlot := func() sql.NullInt64 {
		t.Helper()
		var slot sql.NullInt64
		if err := database.QueryRowContext(ctx, `SELECT execution_slot FROM question_rubric_draft_job WHERE id=$1`, record.Job.ID).Scan(&slot); err != nil {
			t.Fatal(err)
		}
		return slot
	}
	occupied := readSlot()
	if !occupied.Valid {
		t.Fatal("claim did not reserve a slot")
	}

	// 统一队列先写任务及尝试，再写业务结果。用约束拒绝最后一步，验证前两笔和占位一起回滚。
	if _, err := database.ExecContext(ctx, `ALTER TABLE question_rubric_draft_job
ADD CONSTRAINT reject_rubric_test_result CHECK (status <> 'succeeded')`); err != nil {
		t.Fatal(err)
	}
	result := &MathRubricDraftResponse{SuggestedRubricCandidates: []MathRubricDraftSuggestion{{CandidateID: "synthetic"}}}
	err = store.finishRubricDraftJob(ctx, *claimed, "succeeded", result, "", time.Time{})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "reject_rubric_test_result" {
		t.Fatalf("expected the domain result constraint to abort settlement: %v", err)
	}

	job, err := store.getRubricDraftJob(ctx, record.TenantID, record.ActorID, record.Job.ExamID, record.Job.ID)
	if err != nil || job.Job.Status != "running" || job.Job.Result != nil || job.LeaseToken != claimed.LeaseToken ||
		!job.LeaseUntil.Equal(claimed.LeaseUntil) || readSlot() != occupied {
		t.Fatalf("the failed settlement changed the rubric job, lease, or slot: %#v %v", job, err)
	}
	active, err := runtime.Get(ctx, task.TenantID, task.ID)
	if err != nil || active.Status != workerruntime.StatusLeased || active.LeaseToken != claimed.LeaseToken ||
		active.LeaseExpiresAt == nil || !active.LeaseExpiresAt.Equal(claimed.LeaseUntil) || active.CompletedAt != nil ||
		active.Revision != task.Revision || len(active.Attempts) != 1 || active.Attempts[0].Status != workerruntime.StatusLeased ||
		active.Attempts[0].LeaseToken != claimed.LeaseToken || active.Attempts[0].CompletedAt != nil {
		t.Fatalf("the failed settlement changed the canonical task or attempt: %#v %v", active, err)
	}

	if _, err := database.ExecContext(ctx, `ALTER TABLE question_rubric_draft_job DROP CONSTRAINT reject_rubric_test_result`); err != nil {
		t.Fatal(err)
	}
	if err := store.finishRubricDraftJob(ctx, *claimed, "succeeded", result, "", time.Time{}); err != nil {
		t.Fatalf("retry with the original lease: %v", err)
	}
	job, err = store.getRubricDraftJob(ctx, record.TenantID, record.ActorID, record.Job.ExamID, record.Job.ID)
	if err != nil || job.Job.Status != "succeeded" || job.Job.Result == nil ||
		len(job.Job.Result.SuggestedRubricCandidates) != 1 || job.Job.Result.SuggestedRubricCandidates[0].CandidateID != "synthetic" ||
		job.LeaseToken != "" || !job.LeaseUntil.IsZero() || readSlot().Valid {
		t.Fatalf("retry did not store the rubric result and free the slot: %#v %v", job, err)
	}
	completed, err := runtime.Get(ctx, task.TenantID, task.ID)
	if err != nil || completed.Status != workerruntime.StatusSucceeded || completed.LeaseToken != "" || completed.LeaseExpiresAt != nil ||
		completed.CompletedAt == nil || len(completed.Attempts) != 1 || completed.Attempts[0].Status != workerruntime.StatusSucceeded ||
		completed.Attempts[0].CompletedAt == nil || len(completed.Result) != 1 || completed.Result["stored_in_source"] != true {
		t.Fatalf("retry did not settle the original attempt and receipt: %#v %v", completed, err)
	}
}
