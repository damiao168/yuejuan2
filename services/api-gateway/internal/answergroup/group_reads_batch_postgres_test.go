package answergroup

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type groupBatchReadTrace struct{ statements int }

func (c *groupBatchReadTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "FROM answer_group") {
		c.statements++
	}
	return ctx
}

func (*groupBatchReadTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresGroupBatchReadsHistoricalAndCurrentGroups(t *testing.T) {
	f := newGroupSourceFixture(t)
	confirmed, _, err := f.store.Confirm(f.ctx, f.tenant, f.group.ID, f.actor, ConfirmInput{ExpectedRevision: f.group.Decision.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.Decision == nil {
		t.Fatal("confirmed group has no decision")
	}
	historical, _, err := f.store.Rollback(f.ctx, f.tenant, f.group.ID, f.actor, RollbackInput{
		RollbackReference: confirmed.Decision.RollbackReference,
		Reason:            "operator correction",
	})
	if err != nil {
		t.Fatal(err)
	}
	if historical.Status != StatusRolledBack || historical.Decision == nil || historical.Decision.RolledBackAt == nil {
		t.Fatalf("fixture requires rolled-back history: %#v", historical)
	}

	// 历史组和新组共用答题片段。新组的单成员仍需人工复核，也不能带入历史采样记录。
	f.record(t, f.group.Members[0].SegmentID, "ADP", "manual_entry", nil)
	f.record(t, f.group.Members[1].SegmentID, "GTP", "manual_entry", nil)
	built, err := f.store.Build(f.ctx, f.tenant, f.exam, f.question, f.actor, BuildInput{})
	if err != nil || len(built) != 3 {
		t.Fatalf("build: groups=%d err=%v", len(built), err)
	}
	if built[0].MemberCount != 4 || built[1].MemberCount != 1 || built[2].MemberCount != 1 || built[1].ID >= built[2].ID {
		t.Fatalf("expected member counts descending and tied singletons ordered by ID: %#v", built)
	}
	for _, group := range built[1:] {
		if len(group.Members) != 1 || !group.Members[0].Outlier || group.Members[0].SampledAt != nil || group.ReviewedSampleCount != 0 || group.Decision != nil || group.CanConfirm {
			t.Fatalf("singleton lost its manual review state: %#v", group)
		}
	}
	reused, err := f.store.Build(f.ctx, f.tenant, f.exam, f.question, f.actor, BuildInput{})
	if err != nil || !reflect.DeepEqual(reused, built) {
		t.Fatalf("repeated build did not reuse full groups: groups=%d err=%v", len(reused), err)
	}

	var trace groupBatchReadTrace
	cfg := f.cfg.Copy()
	cfg.Tracer = &trace
	observedDB := stdlib.OpenDB(*cfg)
	defer observedDB.Close()
	observedDB.SetMaxOpenConns(1)
	store := NewPostgresStore(observedDB, nil, DefaultPolicy())
	// 单连接事务也需要执行完整读取，各查询须在上一结果集关闭后运行。
	tx, err := observedDB.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	readCtx := db.WithReadTransaction(f.ctx, observedDB, tx)
	groups, err := store.List(readCtx, f.tenant, f.exam, f.question)
	want := append([]Group{historical}, built...)
	if err != nil || !reflect.DeepEqual(groups, want) {
		t.Fatalf("list did not preserve complete groups in order: groups=%#v err=%v", groups, err)
	}
	if trace.statements != 4 {
		t.Fatalf("listing %d groups used %d group statements, want 4", len(groups), trace.statements)
	}
	for _, group := range groups {
		got, err := f.store.Get(f.ctx, f.tenant, group.ID)
		if err != nil || !reflect.DeepEqual(got, group) {
			t.Fatalf("list and get differ for group %s: err=%v", group.ID, err)
		}
	}
	otherTenant := uuid.NewString()
	groups, err = store.List(readCtx, otherTenant, f.exam, f.question)
	if err != nil || groups == nil || len(groups) != 0 || trace.statements != 5 {
		t.Fatalf("empty tenant list should skip detail queries: groups=%#v statements=%d err=%v", groups, trace.statements, err)
	}
	groups, err = store.groupsByIDs(readCtx, tx, otherTenant, []string{historical.ID})
	if !errors.Is(err, ErrNotFound) || groups != nil {
		t.Fatalf("batch crossed tenant scope: groups=%#v err=%v", groups, err)
	}
	groups, err = store.groupsByIDs(readCtx, tx, f.tenant, []string{historical.ID, uuid.NewString()})
	if !errors.Is(err, ErrNotFound) || groups != nil {
		t.Fatalf("missing group produced partial output: groups=%#v err=%v", groups, err)
	}
}
