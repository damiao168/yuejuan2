package answergroup

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type groupConfirmationBatchTrace struct {
	groupBuildStatementCounter
	candidateWrites int
}

func (trace *groupConfirmationBatchTrace) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(strings.TrimSpace(data.SQL), "INSERT INTO answer_group_automation_candidate(") {
		trace.candidateWrites++
	}
	return trace.groupBuildStatementCounter.TraceQueryStart(ctx, conn, data)
}

func TestPostgresConfirmationBatchesCandidatesAcrossMembers(t *testing.T) {
	for _, memberCount := range []int{2, 32} {
		t.Run(fmt.Sprintf("members=%d", memberCount), func(t *testing.T) {
			f := newGroupSourceFixtureWithMembers(t, memberCount)
			trace := &groupConfirmationBatchTrace{}
			cfg := f.cfg.Copy()
			cfg.Tracer = trace
			database := stdlib.OpenDB(*cfg)
			t.Cleanup(func() { _ = database.Close() })
			group, candidates, err := NewPostgresStore(database, nil, DefaultPolicy()).Confirm(
				f.ctx, f.tenant, f.group.ID, f.actor, ConfirmInput{ExpectedRevision: f.group.Decision.Revision},
			)
			if err != nil || group.Status != StatusConfirmed || len(candidates) != memberCount {
				t.Fatalf("confirm(%d): status=%s candidates=%d error=%v", memberCount, group.Status, len(candidates), err)
			}
			t.Logf("confirmed %d members using %d statements, including %d candidate inserts", memberCount, trace.statements, trace.candidateWrites)
			if trace.statements != 12 || trace.candidateWrites != 1 {
				t.Fatalf("confirm(%d) must use 12 statements including one candidate insert", memberCount)
			}
			assertConfirmedBatchCandidates(t, f, group, candidates)
		})
	}
}

func assertConfirmedBatchCandidates(t *testing.T, f groupSourceFixture, group Group, candidates []Candidate) {
	t.Helper()
	ids := make([]string, 0, len(candidates))
	submissions := make([]string, 0, len(candidates))
	segments := make([]string, 0, len(candidates))
	for i, item := range candidates {
		member := f.group.Members[i]
		if item.SubmissionID != member.SubmissionID || item.SegmentID != member.SegmentID || item.GroupID != group.ID ||
			item.Status != CandidateActive || item.Kind != CandidateGroupScore || item.DecisionRevision != group.Decision.Revision ||
			item.RollbackReference != group.Decision.RollbackReference || item.AlgorithmVersion != group.AlgorithmVersion ||
			!item.CreatedAt.Truncate(time.Microsecond).Equal(*group.Decision.ConfirmedAt) || !reflect.DeepEqual(item.ScoreCandidate, group.Decision.ScoreCandidate) ||
			!reflect.DeepEqual(item.RubricSelection, group.Decision.RubricSelection) {
			t.Fatalf("candidate loses confirmed item fields or original order at %d: %+v", i, item)
		}
		ids = append(ids, item.ID)
		submissions = append(submissions, item.SubmissionID)
		segments = append(segments, item.SegmentID)
	}
	assertGroupingCandidatesAreProposals(t, candidates, group.Decision.RollbackReference)
	var saved, events int
	err := f.db.QueryRowContext(f.ctx, `
SELECT
 (SELECT count(*) FROM answer_group_automation_candidate c
  JOIN unnest($3::uuid[],$4::uuid[],$5::uuid[]) AS expected(id,submission_id,segment_id)
    ON expected.id=c.id AND expected.submission_id=c.submission_id AND expected.segment_id=c.segment_id
  JOIN answer_group_decision d ON d.tenant_id=c.tenant_id AND d.group_id=c.group_id
  WHERE c.tenant_id=$1 AND c.group_id=$2 AND c.created_by=$6 AND c.candidate_kind='group_score' AND c.status='active'
    AND c.algorithm_version=$7 AND c.decision_revision=d.revision AND c.rollback_reference=d.rollback_reference
    AND c.score_candidate_json=d.score_candidate_json AND c.rubric_selection_json=d.rubric_selection_json),
 (SELECT count(*) FROM event_outbox WHERE tenant_id=$1 AND aggregate_id=$2 AND event_type='answer_group.confirmed'
    AND payload->>'affected_count'=$8 AND payload->>'rollback_reference'=$9)
`, f.tenant, group.ID, ids, submissions, segments, f.actor, group.AlgorithmVersion,
		fmt.Sprint(len(candidates)), group.Decision.RollbackReference).Scan(&saved, &events)
	if err != nil || saved != len(candidates) || events != 1 {
		t.Fatalf("persisted confirmation: candidates=%d events=%d error=%v", saved, events, err)
	}
}

func TestPostgresConfirmationCandidateFailureRollsBackWholeDecision(t *testing.T) {
	f := newGroupSourceFixture(t)
	// 在原成员顺序的最后一条拒绝写入。任何候选已入库都必须随确认回滚。
	rejectedID := f.group.Members[len(f.group.Members)-1].SegmentID
	f.exec(t, `ALTER TABLE answer_group_automation_candidate ADD CONSTRAINT test_candidate_batch_failure
CHECK(segment_id <> '`+rejectedID+`'::uuid) NOT VALID`)
	input := ConfirmInput{ExpectedRevision: f.group.Decision.Revision}
	_, created, err := f.store.Confirm(f.ctx, f.tenant, f.group.ID, f.actor, input)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "test_candidate_batch_failure" || len(created) != 0 {
		t.Fatalf("last candidate must reject the entire confirmation: candidates=%d error=%v", len(created), err)
	}
	f.assertNoConfirmation(t)
	var status string
	var events int
	if err := f.db.QueryRowContext(f.ctx, `
SELECT g.status,(SELECT count(*) FROM event_outbox WHERE tenant_id=$1 AND aggregate_id=$2 AND event_type='answer_group.confirmed')
FROM answer_group g WHERE g.tenant_id=$1 AND g.id=$2
`, f.tenant, f.group.ID).Scan(&status, &events); err != nil || status != StatusReady || events != 0 {
		t.Fatalf("failed confirmation left group state or event: status=%s events=%d error=%v", status, events, err)
	}
	f.exec(t, `ALTER TABLE answer_group_automation_candidate DROP CONSTRAINT test_candidate_batch_failure`)
	group, candidates, err := f.store.Confirm(f.ctx, f.tenant, f.group.ID, f.actor, input)
	if err != nil || group.Status != StatusConfirmed || len(candidates) != f.group.MemberCount {
		t.Fatalf("retry after rollback: status=%s candidates=%d error=%v", group.Status, len(candidates), err)
	}
	assertConfirmedBatchCandidates(t, f, group, candidates)
}
