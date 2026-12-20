package assessment

import (
	"context"
	"os"
	"regexp"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresScoringEvidencePagesKeepAnswerScope(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for the isolated PostgreSQL regression")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !regexp.MustCompile(`^edugrade_ci_shared_[a-f0-9]{32}_test$`).MatchString(cfg.Database) {
		t.Fatal("this test requires the migrated disposable PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	schema := pgx.Identifier{"assessment_pagination_" + uuid.NewString()}.Sanitize()
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanup, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	// 复制正式列和索引。夹具只写独立 schema，并测试真实 UUID 和时间范围比较。
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	if _, err := db.ExecContext(ctx, "CREATE TABLE scoring_evidence (LIKE public.scoring_evidence INCLUDING ALL)"); err != nil {
		t.Fatal(err)
	}
	tenant, answer, question, snapshot, asset := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	stamp := time.Date(2026, 11, 26, 1, 2, 3, 0, time.UTC)
	first := "00000000-0000-0000-0000-000000000001"
	second := "00000000-0000-0000-0000-000000000002"
	put := func(id, scopeTenant, scopeAnswer, scopeQuestion string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO scoring_evidence(id,tenant_id,submission_id,question_id,exam_question_snapshot_id,evidence_type,source_artifact_id,payload_json,created_at)
VALUES($1,$2,$3,$4,$5,'text_span',$6,'{"text":"fixture evidence"}',$7)
`, id, scopeTenant, scopeAnswer, scopeQuestion, snapshot, asset, stamp); err != nil {
			t.Fatal(err)
		}
	}
	put(second, tenant, answer, question)
	put(first, tenant, answer, question)
	put(uuid.NewString(), uuid.NewString(), answer, question)
	put(uuid.NewString(), tenant, uuid.NewString(), question)
	put(uuid.NewString(), tenant, answer, uuid.NewString())
	store := NewPostgresStore(db)
	page, err := store.ListScoringEvidence(ctx, tenant, answer, question, pagination.Cursor{}, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != first || page.Next.ID != first {
		t.Fatalf("unexpected first page: %+v %v", page, err)
	}
	page, err = store.ListScoringEvidence(ctx, tenant, answer, question, page.Next, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != second || page.Next.ID != "" {
		t.Fatalf("unexpected continuation: %+v %v", page, err)
	}
}
