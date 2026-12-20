package answergroup

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type groupBuildStatementCounter struct{ statements int }

func (c *groupBuildStatementCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	switch strings.TrimSpace(strings.ToLower(data.SQL)) {
	case "begin", "commit", "rollback":
	default:
		c.statements++
	}
	return ctx
}

func (*groupBuildStatementCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresGroupBuildBatchesAcrossClusters(t *testing.T) {
	for _, requested := range []int{2, 32} {
		t.Run(fmt.Sprintf("groups=%d", requested), func(t *testing.T) {
			f := newGroupSourceFixture(t)
			// 测试表在独立 schema 中复制。补上构建依赖的外键，验证组、成员、候选的写入顺序。
			f.exec(t, `
ALTER TABLE answer_group_member ADD FOREIGN KEY (tenant_id,group_id) REFERENCES answer_group(tenant_id,id);
ALTER TABLE answer_group_automation_candidate ADD FOREIGN KEY (tenant_id,group_id,segment_id)
  REFERENCES answer_group_member(tenant_id,group_id,segment_id)
`)
			for i := 1; i < requested; i++ {
				seedDistinctGroupAnswer(t, f, i)
			}
			var trace groupBuildStatementCounter
			cfg := f.cfg.Copy()
			cfg.Tracer = &trace
			database := stdlib.OpenDB(*cfg)
			defer database.Close()
			store := NewPostgresStore(database, nil, DefaultPolicy())
			groups, err := store.Build(f.ctx, f.tenant, f.exam, f.question, f.actor, BuildInput{})
			if err != nil || len(groups) != requested || trace.statements != 11 {
				t.Fatalf("build(%d) returned %d groups using %d statements: %v", requested, len(groups), trace.statements, err)
			}
			t.Logf("built %d groups and %d manual outlier paths using %d SQL statements", requested, requested-1, trace.statements)
			if groups[0].MemberCount != 6 || groups[0].Status != StatusSampling {
				t.Fatalf("main group lost its existing answer representation: %+v", groups[0])
			}
			groupIDs := make([]string, 0, requested)
			for i, group := range groups {
				groupIDs = append(groupIDs, group.ID)
				if i > 0 && (group.MemberCount != 1 || len(group.Members) != 1 || !group.Members[0].Outlier ||
					!group.Members[0].Representative || group.Status != StatusSampling || group.CanConfirm) {
					t.Fatalf("singleton should require manual review: %+v", group)
				}
			}
			assertBatchGroupOutlierFacts(t, f, groupIDs, requested)
			trace.statements = 0
			again, err := store.Build(f.ctx, f.tenant, f.exam, f.question, f.actor, BuildInput{})
			if err != nil || !reflect.DeepEqual(groups, again) || trace.statements != 6 {
				t.Fatalf("replay should reuse the same groups: got %d groups, %d statements: %v", len(again), trace.statements, err)
			}
			if requested == 2 {
				assertGroupBuildBatchRollback(t, f)
			}
		})
	}
}

func seedDistinctGroupAnswer(t *testing.T, f groupSourceFixture, index int) {
	t.Helper()
	submission, segment := uuid.NewString(), uuid.NewString()
	f.exec(t, `INSERT INTO submission(id,tenant_id,exam_id,source_type,status,collected_by) VALUES($1,$2,$3,'manual_import','created',$4)`,
		submission, f.tenant, f.exam, f.actor)
	f.exec(t, `INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,$5,'1','{}','manual','accepted')`, segment, f.tenant, submission, uuid.NewString(), f.question)
	// 每条单字答案都不同，确定性表示之间无相似度，因此各自形成一个单成员组。
	f.record(t, segment, string(rune(0x4e00+index)), "manual_entry", nil)
}

func assertBatchGroupOutlierFacts(t *testing.T, f groupSourceFixture, groupIDs []string, requested int) {
	t.Helper()
	var candidates, tasks, events int
	if err := f.db.QueryRowContext(f.ctx, `
SELECT
  (SELECT count(*) FROM answer_group_automation_candidate
   WHERE tenant_id=$1 AND group_id=ANY($2::uuid[]) AND candidate_kind='individual_review' AND status='manual_required'),
  (SELECT count(*) FROM review_task WHERE tenant_id=$1 AND exam_id=$3 AND source='answer_group_outlier' AND status='pending'),
  (SELECT count(*) FROM event_outbox WHERE tenant_id=$1 AND aggregate_id=$4 AND event_type='answer_group.build_completed'
       AND (payload->>'group_count')::int=$5)
`, f.tenant, groupIDs, f.exam, f.question, requested).Scan(&candidates, &tasks, &events); err != nil ||
		candidates != requested-1 || tasks != requested-1 || events != 1 {
		t.Fatalf("batch outlier propagation: candidates=%d tasks=%d events=%d error=%v", candidates, tasks, events, err)
	}
}

func assertGroupBuildBatchRollback(t *testing.T, f groupSourceFixture) {
	t.Helper()
	seedDistinctGroupAnswer(t, f, 50)
	// 仅在三组的构建事件写入时制造失败。此时所有新组、成员与离群任务均已写入当前事务。
	f.exec(t, `ALTER TABLE event_outbox ADD CONSTRAINT test_reject_group_build_event
CHECK (event_type<>'answer_group.build_completed' OR (payload->>'group_count')::int<>3)`)
	before := groupBuildFacts(t, f)
	groups, err := f.store.Build(f.ctx, f.tenant, f.exam, f.question, f.actor, BuildInput{})
	var pgErr *pgconn.PgError
	if groups != nil || !errors.As(err, &pgErr) || pgErr.ConstraintName != "test_reject_group_build_event" {
		t.Fatalf("expected final outbox write to fail: %+v %v", groups, err)
	}
	if after := groupBuildFacts(t, f); after != before {
		t.Fatalf("failed build changed persisted facts: before=%q after=%q", before, after)
	}
}

func groupBuildFacts(t *testing.T, f groupSourceFixture) string {
	t.Helper()
	var facts string
	if err := f.db.QueryRowContext(f.ctx, `
SELECT jsonb_build_array(
  (SELECT count(*) FROM answer_group WHERE tenant_id=$1),
  (SELECT count(*) FROM answer_group_member WHERE tenant_id=$1),
  (SELECT count(*) FROM answer_group_automation_candidate WHERE tenant_id=$1),
  (SELECT count(*) FROM review_task WHERE tenant_id=$1),
  (SELECT count(*) FROM event_outbox WHERE tenant_id=$1)
)::text
`, f.tenant).Scan(&facts); err != nil {
		t.Fatal(err)
	}
	return facts
}
