package answergroup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type groupBuildQueryCounts struct {
	members, candidates, tasks int
}

func (c *groupBuildQueryCounts) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	switch {
	case strings.Contains(data.SQL, "INSERT INTO answer_group_member("):
		c.members++
	case strings.Contains(data.SQL, "INSERT INTO answer_group_automation_candidate("):
		c.candidates++
	case strings.Contains(data.SQL, "INSERT INTO review_task("):
		c.tasks++
	}
	return ctx
}

func (*groupBuildQueryCounts) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresGroupBatchPersistsMembersAndManualOutliers(t *testing.T) {
	f := newGroupSourceFixture(t)
	members := append([]Member(nil), f.group.Members...)
	var outliers []Member
	for n := range members {
		if !members[n].Representative && len(outliers) < 2 {
			members[n].Outlier = true
			outliers = append(outliers, members[n])
		}
	}
	if len(outliers) != 2 {
		t.Fatal("fixture requires two non-representative members")
	}

	// 已有人工任务必须保留原 ID。另一个离群成员应获得新任务，两条候选各自保留。
	existingTask := uuid.NewString()
	f.exec(t, `INSERT INTO review_task(id,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,
anonymous_code,source,status,priority,created_by)
VALUES($1,$2,$3,$4,'1',$5,$6,'existing-code','answer_group_outlier','pending',79,$7)`,
		existingTask, f.tenant, f.exam, f.question, outliers[0].SegmentID, outliers[0].SubmissionID, f.actor)
	var counts groupBuildQueryCounts
	traced := f.cfg.Copy()
	traced.Tracer = &counts
	observedDB := stdlib.OpenDB(*traced)
	t.Cleanup(func() { _ = observedDB.Close() })

	persist := func(groupID string) error {
		tx, err := observedDB.BeginTx(f.ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := copyGroupForBatchTest(f, tx, groupID); err != nil {
			return err
		}
		payload, err := json.Marshal([]postgresClusterGroup{{ID: groupID, Members: members}})
		if err != nil {
			return err
		}
		build := postgresGroupBuild{TenantID: f.tenant, Algorithm: DefaultAlgorithmVersion, ActorID: f.actor}
		if err := persistGroupMembers(f.ctx, tx, build, payload, []string{groupID}); err != nil {
			return err
		}
		return tx.Commit()
	}

	groupID := uuid.NewString()
	if err := persist(groupID); err != nil {
		t.Fatal(err)
	}
	if counts != (groupBuildQueryCounts{1, 1, 1}) {
		t.Fatalf("expected three write statements across %d members and %d outliers, got %+v", len(members), len(outliers), counts)
	}
	var memberCount, candidateCount, taskCount int
	if err := f.db.QueryRowContext(f.ctx, `
SELECT (SELECT count(*) FROM answer_group_member WHERE tenant_id=$1 AND group_id=$2),
       (SELECT count(*) FROM answer_group_automation_candidate c
        JOIN answer_group_member m ON m.tenant_id=c.tenant_id AND m.group_id=c.group_id AND m.segment_id=c.segment_id
        WHERE c.tenant_id=$1 AND c.group_id=$2 AND c.candidate_kind='individual_review'
          AND c.status='manual_required' AND c.score_candidate_json->>'reason'='high_outlier' AND m.is_outlier),
       (SELECT count(*) FROM review_task WHERE tenant_id=$1 AND exam_id=$3 AND source='answer_group_outlier')`,
		f.tenant, groupID, f.exam).Scan(&memberCount, &candidateCount, &taskCount); err != nil {
		t.Fatal(err)
	}
	if memberCount != len(members) || candidateCount != 2 || taskCount != 2 {
		t.Fatalf("batch wrote members=%d candidates=%d tasks=%d", memberCount, candidateCount, taskCount)
	}
	var firstID, firstCode, secondCode string
	if err := f.db.QueryRowContext(f.ctx, `
SELECT first.id::text, first.anonymous_code, second.anonymous_code
FROM review_task first JOIN review_task second ON second.tenant_id=first.tenant_id AND second.source=first.source
WHERE first.tenant_id=$1 AND first.source='answer_group_outlier'
  AND first.answer_segment_id=$2 AND second.answer_segment_id=$3`,
		f.tenant, outliers[0].SegmentID, outliers[1].SegmentID).Scan(&firstID, &firstCode, &secondCode); err != nil {
		t.Fatal(err)
	}
	if firstID != existingTask || firstCode != "existing-code" || secondCode != "ANON-"+outliers[1].SubmissionID[:8] {
		t.Fatalf("existing or new manual task changed: id=%q old=%q new=%q", firstID, firstCode, secondCode)
	}

	// 在最后一条语句制造失败，确认同一事务的分组、成员与候选全部回滚。
	f.exec(t, `ALTER TABLE review_task ADD CONSTRAINT test_outlier_task_failure CHECK(source<>'answer_group_outlier') NOT VALID`)
	failedGroup := uuid.NewString()
	var dbErr *pgconn.PgError
	if err := persist(failedGroup); !errors.As(err, &dbErr) || dbErr.ConstraintName != "test_outlier_task_failure" {
		t.Fatalf("expected final task insertion to fail: %v", err)
	}
	var remaining int
	if err := f.db.QueryRowContext(f.ctx, `
SELECT (SELECT count(*) FROM answer_group WHERE tenant_id=$1 AND id=$2)
     + (SELECT count(*) FROM answer_group_member WHERE tenant_id=$1 AND group_id=$2)
     + (SELECT count(*) FROM answer_group_automation_candidate WHERE tenant_id=$1 AND group_id=$2)`, f.tenant, failedGroup).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("failed group left %d artifacts", remaining)
	}
}

func copyGroupForBatchTest(f groupSourceFixture, tx *sql.Tx, groupID string) error {
	_, err := tx.ExecContext(f.ctx, `
INSERT INTO answer_group (id,tenant_id,exam_id,question_id,exam_question_snapshot_id,build_input_hash,algorithm_version,
                          representation_version,member_count,representative_submission_id,homogeneity,minimum_sample,created_by)
SELECT $3::uuid,tenant_id,exam_id,question_id,exam_question_snapshot_id,build_input_hash,algorithm_version,
       representation_version,member_count,representative_submission_id,homogeneity,minimum_sample,created_by
FROM answer_group WHERE tenant_id=$1 AND id=$2`, f.tenant, f.group.ID, groupID)
	return err
}
