package grading

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPostgresScoringRulesKeepUUIDScopeAndPublication(t *testing.T) {
	owner, runtime, tenant := gradingAIPlanTestDB(t)
	ctx := t.Context()
	var actor string
	if err := owner.QueryRowContext(ctx, `SELECT id FROM app_user WHERE tenant_id=$1 AND username='tenant_admin'`, tenant).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	school, exam, question := uuid.NewString(), uuid.NewString(), uuid.NewString()
	seed := func(query string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	seed(`INSERT INTO school (id,tenant_id,name,code,status) VALUES ($1,$2,'Synthetic rules school',$1::uuid::text,'active')`, school, tenant)
	seed(`INSERT INTO exam (id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES ($1,$2,$3,'Synthetic rules exam','physics','quiz',5,'draft','ai_assisted','manual_after_confirmation',$4)`, exam, tenant, school, actor)
	seed(`INSERT INTO question (id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES ($1,$2,$3,'Q1','numeric',5,1,'draft')`, question, tenant, exam)

	store := NewPostgresStore(runtime)
	create := func(maximum float64) ScoringRule {
		t.Helper()
		rule, err := store.CreateScoringRule(ctx, tenant, question, actor, CreateScoringRuleInput{
			RuleType: "numeric",
			Config:   map[string]any{"max_score": maximum, "absolute": 0.05},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rule
	}
	first := create(5)
	if published, err := store.PublishScoringRule(ctx, tenant, first.ID, actor); err != nil || published.Status != "published" {
		t.Fatalf("publish first revision: %+v %v", published, err)
	}
	// 每题最多一条活动草稿。发布首个版本后才提交会与题目满分冲突的新草稿。
	second := create(6)
	update := UpdateScoringRuleInput{Config: map[string]any{"max_score": 5, "absolute": 0.1}, ExpectedRevision: 1}
	// PostgreSQL 接受无连字符和大括号。旧文本条件不会匹配它们，且不同租户也不能更新规则。
	if rows, err := store.ListScoringRules(ctx, tenant, strings.ReplaceAll(question, "-", "")); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("noncanonical list should return an empty slice: %+v %v", rows, err)
	}
	if _, err := store.UpdateScoringRule(ctx, tenant, "{"+second.ID+"}", update); !errors.Is(err, ErrNotFound) {
		t.Fatalf("noncanonical update: %v", err)
	}
	if _, err := store.PublishScoringRule(ctx, tenant, strings.ReplaceAll(second.ID, "-", ""), actor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("noncanonical publish: %v", err)
	}
	foreign := uuid.NewString()
	if rows, err := store.ListScoringRules(ctx, foreign, question); err != nil || len(rows) != 0 {
		t.Fatalf("foreign list: %+v %v", rows, err)
	}
	if _, err := store.UpdateScoringRule(ctx, foreign, second.ID, update); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign update: %v", err)
	}
	if _, err := store.PublishScoringRule(ctx, foreign, second.ID, actor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign publish: %v", err)
	}
	if _, err := store.PublishScoringRule(ctx, tenant, second.ID, actor); !errors.Is(err, ErrStaleScoringRule) {
		t.Fatalf("conflicting maximum should block publish: %v", err)
	}
	rows, err := store.ListScoringRules(ctx, tenant, question)
	if err != nil || len(rows) != 2 || rows[0].ID != second.ID || rows[0].Status != "draft" ||
		rows[1].ID != first.ID || rows[1].Status != "published" {
		t.Fatalf("blocked publish should preserve the existing active version: %+v %v", rows, err)
	}
	if updated, err := store.UpdateScoringRule(ctx, tenant, second.ID, update); err != nil || updated.Revision != 2 || updated.ContentHash == second.ContentHash {
		t.Fatalf("update draft revision: %+v %v", updated, err)
	}
	if _, err := store.UpdateScoringRule(ctx, tenant, second.ID, update); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale revision update: %v", err)
	}
	if rule, err := store.PublishScoringRule(ctx, tenant, second.ID, actor); err != nil || rule.Status != "published" || rule.Revision != 3 {
		t.Fatalf("publish corrected rule: %+v %v", rule, err)
	}
	rows, err = store.ListScoringRules(ctx, tenant, question)
	if err != nil || len(rows) != 2 || rows[0].ID != second.ID || rows[0].Status != "published" ||
		rows[1].ID != first.ID || rows[1].Status != "retired" {
		t.Fatalf("publishing should retire only the old version: %+v %v", rows, err)
	}
}
