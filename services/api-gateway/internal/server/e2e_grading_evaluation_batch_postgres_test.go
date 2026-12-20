package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/gradingevaluation"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

type gradingEvaluationInsertCounts struct {
	metrics          atomic.Int64
	difficulty       atomic.Int64
	observationPages atomic.Int64
	unboundedReads   atomic.Int64
}

func (c *gradingEvaluationInsertCounts) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	statement := strings.TrimSpace(data.SQL)
	switch {
	case strings.HasPrefix(statement, "INSERT INTO grading_evaluation_slice_metric("):
		c.metrics.Add(1)
	case strings.HasPrefix(statement, "INSERT INTO grading_evaluation_response_difficulty("):
		c.difficulty.Add(1)
	case strings.Contains(statement, "FROM grading_evaluation_observation WHERE") && strings.Contains(statement, "response_fingerprint,reference_kind,subject"):
		c.observationPages.Add(1)
		args := data.Args
		// pgx 的 database/sql 适配层会先传结果格式选项，该项不占 SQL 参数位置。
		if len(args) > 0 {
			if _, ok := args[0].(pgx.QueryResultFormatsByOID); ok {
				args = args[1:]
			}
		}
		if !strings.HasSuffix(statement, "ORDER BY observed_at,id LIMIT $3") || len(args) < 3 || fmt.Sprint(args[2]) != "100" {
			c.unboundedReads.Add(1)
		}
	}
	return ctx
}

func (*gradingEvaluationInsertCounts) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func TestPostgresGradingEvaluationCompletesWithBatchedProjections(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for grading evaluation verification")
	}
	database := e2eOpenStory056Database(t, dsn)
	ctx := t.Context()
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin"})
	var databaseName, tenantID string
	if err := database.QueryRowContext(ctx, `SELECT current_database(),id::text FROM tenant WHERE code='demo'`).
		Scan(&databaseName, &tenantID); err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	counter := &gradingEvaluationInsertCounts{}
	config.Database, config.Tracer = databaseName, counter
	traced := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = traced.Close() })
	router := e2ePostgresRouter(traced)
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	store := gradingevaluation.NewPostgresStore(traced)
	const prefix = "/api/v1/grading-evaluations"

	createRun := func(t *testing.T, key string, count int) string {
		t.Helper()
		input := gradingevaluation.CreateRunInput{Key: key, DisplayName: "Batch SQL fixture", ModelReference: "local-shadow",
			PromptVersion: "p1", RubricVersion: "r1", DatasetReference: "synthetic-fixture", DatasetSHA256: strings.Repeat("a", 64)}
		created := e2ePostJSON(t, router, http.MethodPost, prefix, admin, story056JSON(t, input), http.StatusCreated)
		runID := e2eString(t, created["evaluation_run"].(map[string]any), "id")
		// 每条观测形成独立题型分段。固定学科用于核对汇总指标，交替参考分用于覆盖两种分数带和错误来源。
		bookmarkExec(t, database, `INSERT INTO grading_evaluation_observation(
 tenant_id,run_id,response_key,response_fingerprint,reference_kind,subject,archetype,ocr_quality,answer_length,rubric_complexity,
 reference_score,model_score,max_score,reference_score_band,error_source
)
SELECT $1::uuid,$2::uuid,'response-'||i,lpad(to_hex(i),64,'0'),'gold','mathematics','archetype-'||i,'high','medium','low',
       (i%2)*2,0,4,CASE WHEN i%2=1 THEN 'partial' ELSE 'zero' END,
       CASE WHEN i%2=1 THEN 'model_scoring' ELSE 'none' END
FROM generate_series(1,$3::int) AS i`, tenantID, runID, count)
		return runID
	}
	resetCounts := func() {
		counter.metrics.Store(0)
		counter.difficulty.Store(0)
	}
	complete := func(t *testing.T, runID string) gradingevaluation.Run {
		t.Helper()
		response := e2eExpectStatus(t, router, http.MethodPost, prefix+"/"+runID+"/complete", admin, "", http.StatusOK)
		var body struct {
			Run gradingevaluation.Run `json:"evaluation_run"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("invalid completion response: %v", err)
		}
		if body.Run.Status != gradingevaluation.RunCompleted || body.Run.CompletedAt == nil || body.Run.ID != runID {
			t.Fatalf("completion did not freeze the requested run: %#v", body.Run)
		}
		return body.Run
	}

	for _, size := range []int{2, 128} {
		t.Run(fmt.Sprintf("observations=%d", size), func(t *testing.T) {
			runID := createRun(t, fmt.Sprintf("batch-%d", size), size)
			resetCounts()
			run := complete(t, runID)
			gotMetrics, gotDifficulty := counter.metrics.Load(), counter.difficulty.Load()
			if run.ObservationCount != size {
				t.Fatalf("run counted %d observations, want %d", run.ObservationCount, size)
			}
			assertEvaluationBatchProjections(t, router, admin, prefix+"/"+runID, run, size)
			t.Logf("%d observations, %d metric INSERT and %d difficulty INSERT statements", size, gotMetrics, gotDifficulty)
			if gotMetrics != 1 || gotDifficulty != 1 {
				t.Fatal("evaluation projection SQL count grew with the sample")
			}
		})
	}

	t.Run("reads all tied observations in one paginated snapshot", func(t *testing.T) {
		runID := createRun(t, "batch-paged-snapshot", 201)
		var orderedKeys string
		var timestamps int
		if err := database.QueryRowContext(ctx, `SELECT string_agg(response_key,',' ORDER BY observed_at,id),count(DISTINCT observed_at)
FROM grading_evaluation_observation WHERE tenant_id=$1::uuid AND run_id=$2::uuid`, tenantID, runID).Scan(&orderedKeys, &timestamps); err != nil {
			t.Fatal(err)
		}
		want := strings.Split(orderedKeys, ",")
		if len(want) != 201 || timestamps != 1 {
			t.Fatalf("invalid fixture: %d keys across %d timestamps", len(want), timestamps)
		}

		// 相同时间戳的较大 UUID 在后页范围内。第一页读出后提交该样本，本次快照仍须读完原 201 条。
		counter.observationPages.Store(0)
		counter.unboundedReads.Store(0)
		got := []string{}
		err := store.VisitObservations(ctx, tenantID, runID, func(item gradingevaluation.Observation) {
			got = append(got, item.ResponseKey)
			if len(got) == 1 {
				bookmarkExec(t, database, `INSERT INTO grading_evaluation_observation(
 id,tenant_id,run_id,response_key,response_fingerprint,reference_kind,subject,archetype,ocr_quality,answer_length,rubric_complexity,
 reference_score,model_score,max_score,reference_score_band,observed_at,page_match_correct,crop_iou,error_source,needs_human_review
)
SELECT 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid,tenant_id,run_id,'snapshot-late',repeat('f',64),'gold',
 subject,archetype,ocr_quality,answer_length,rubric_complexity,0,0,4,'zero',observed_at,false,0,'model_scoring',true
FROM grading_evaluation_observation WHERE tenant_id=$1::uuid AND run_id=$2::uuid LIMIT 1`, tenantID, runID)
			}
		})
		if err != nil || !slices.Equal(got, want) || counter.observationPages.Load() != 3 || counter.unboundedReads.Load() != 0 {
			t.Fatalf("snapshot count=%d, want=%d, queries=%d, unbounded=%d, error=%v", len(got), len(want), counter.observationPages.Load(), counter.unboundedReads.Load(), err)
		}

		path := prefix + "/" + runID + "/quality-summary"
		response := e2eExpectStatus(t, router, http.MethodGet, path, admin, "", http.StatusOK)
		var body struct {
			Summary gradingevaluation.QualitySummary `json:"quality_summary"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		summary := body.Summary
		if summary.SampleCount != 202 || summary.PageMatchAccuracy.ObservedCount != 1 || summary.PageMatchAccuracy.Rate == nil || *summary.PageMatchAccuracy.Rate != 0 ||
			summary.MeanCropIoU.ObservedCount != 1 || summary.MeanCropIoU.Mean == nil || *summary.MeanCropIoU.Mean != 0 ||
			counter.observationPages.Load() != 6 || counter.unboundedReads.Load() != 0 {
			t.Fatalf("quality summary=%+v, queries=%d, unbounded=%d", summary, counter.observationPages.Load(), counter.unboundedReads.Load())
		}
		t.Log("201 same-timestamp observations across 3 bounded queries; late insert excluded from active snapshot, included in next HTTP quality summary")
	})

	t.Run("distinguishes an empty run from a run outside the tenant", func(t *testing.T) {
		runID := createRun(t, "batch-paged-empty", 0)
		traced.SetMaxOpenConns(1)
		defer traced.SetMaxOpenConns(0)
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		service := gradingevaluation.NewService(store)
		got, err := service.QualitySummary(readCtx, tenantID, runID)
		if err != nil || got.SampleCount != 0 || got.ErrorAttribution == nil {
			t.Fatalf("empty quality summary=%+v, %v", got, err)
		}
		_, err = service.QualitySummary(readCtx, "00000000-0000-4000-8000-000000000001", runID)
		if !errors.Is(err, gradingevaluation.ErrNotFound) {
			t.Fatalf("cross-tenant summary: %v", err)
		}
	})

	t.Run("replaces draft rows and rejects deletion after completion or invalidation", func(t *testing.T) {
		runID := createRun(t, "batch-replace-draft", 2)
		path := prefix + "/" + runID
		// 预留两张派生表中与新结果同键的旧行。完成时必须真删除，否则批量插入会触发唯一约束。
		var oldMetricID, oldDifficultyID string
		if err := database.QueryRowContext(ctx, `INSERT INTO grading_evaluation_slice_metric(
 tenant_id,run_id,dimension,slice_value,sample_count,mae,exact_rate,within_one_rate,severe_error_rate,false_zero_rate,false_full_rate,computed_at
) VALUES ($1::uuid,$2::uuid,'subject','mathematics',99,0,1,1,0,0,0,now()) RETURNING id::text`, tenantID, runID).Scan(&oldMetricID); err != nil {
			t.Fatal(err)
		}
		if err := database.QueryRowContext(ctx, `INSERT INTO grading_evaluation_response_difficulty(
 tenant_id,run_id,response_key,response_fingerprint,difficulty_score,difficulty_band,normalized_error,severe_error,ocr_quality,answer_length,rubric_complexity,evidence_note,computed_at
) VALUES ($1::uuid,$2::uuid,'response-1',repeat('b',64),0,'low',0,false,'high','medium','low','offline_aligned_score_difference',now())
RETURNING id::text`, tenantID, runID).Scan(&oldDifficultyID); err != nil {
			t.Fatal(err)
		}
		run := complete(t, runID)
		var oldMetricExists, oldDifficultyExists bool
		if err := database.QueryRowContext(ctx, `SELECT
 EXISTS (SELECT 1 FROM grading_evaluation_slice_metric WHERE id=$1::uuid),
 EXISTS (SELECT 1 FROM grading_evaluation_response_difficulty WHERE id=$2::uuid)`, oldMetricID, oldDifficultyID).
			Scan(&oldMetricExists, &oldDifficultyExists); err != nil {
			t.Fatal(err)
		}
		if oldMetricExists || oldDifficultyExists {
			t.Fatalf("completion kept old rows: metric=%t difficulty=%t", oldMetricExists, oldDifficultyExists)
		}

		assertDeleteRejected := func(status gradingevaluation.RunStatus) {
			t.Helper()
			// 直接走 SQL，确认数据库触发器在结算与作废两种状态下拒绝删除已保存的派生结果。
			for _, table := range []string{"grading_evaluation_slice_metric", "grading_evaluation_response_difficulty"} {
				_, err := database.ExecContext(ctx, "DELETE FROM "+table+" WHERE tenant_id=$1::uuid AND run_id=$2::uuid", tenantID, runID)
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.Message != "derived metrics may only be written while completing a draft run" {
					t.Fatalf("delete %s projection from %s run: got %v, want draft-run trigger rejection", table, status, err)
				}
			}
			assertEvaluationBatchProjections(t, router, admin, path, run, 2)
		}
		assertDeleteRejected(gradingevaluation.RunCompleted)
		invalidated := e2ePostJSON(t, router, http.MethodPost, path+"/invalidate", admin, `{"reason":"synthetic fixture"}`, http.StatusOK)
		if status := e2eString(t, invalidated["evaluation_run"].(map[string]any), "status"); status != string(gradingevaluation.RunInvalid) {
			t.Fatalf("expected invalidated run, got %s", status)
		}
		assertDeleteRejected(gradingevaluation.RunInvalid)
	})

	t.Run("rolls back and retries after a bad difficulty row", func(t *testing.T) {
		runID := createRun(t, "batch-retry", 2)
		nextMetrics := []gradingevaluation.SliceMetric{{Dimension: "subject", Value: "replacement", Metrics: gradingevaluation.Metrics{SampleCount: 1}}}
		first := gradingevaluation.ResponseDifficulty{ResponseKey: "replacement", ResponseFingerprint: strings.Repeat("b", 64),
			DifficultyBand: "low", OCRQuality: "high", AnswerLength: "medium", RubricComplexity: "low", EvidenceNote: "offline_aligned_score_difference"}
		bad := first
		bad.ResponseKey, bad.DifficultyBand = "bad", "unsupported"
		// 难度批次中的一个结果违反约束时，先写入的分段及同批的其它难度结果也必须回滚。
		resetCounts()
		_, err := store.ReplaceComputed(ctx, tenantID, runID, 2, nextMetrics, []gradingevaluation.ResponseDifficulty{first, bad}, time.Now())
		if !errors.Is(err, gradingevaluation.ErrInvalidInput) || counter.metrics.Load() != 1 || counter.difficulty.Load() != 1 {
			t.Fatalf("expected difficulty constraint failure after writing metrics: %v", err)
		}
		run, err := store.GetRun(ctx, tenantID, runID)
		if err != nil || run.Status != gradingevaluation.RunDraft || run.CompletedAt != nil {
			t.Fatalf("failed projection changed run state: %#v %v", run, err)
		}
		metrics, err := store.ListSliceMetrics(ctx, tenantID, runID)
		if err != nil || len(metrics) != 0 {
			t.Fatalf("failed completion left metric slices: %#v %v", metrics, err)
		}
		difficulty, err := store.ListResponseDifficulty(ctx, tenantID, runID)
		if err != nil || len(difficulty) != 0 {
			t.Fatalf("failed completion left difficulty results: %#v %v", difficulty, err)
		}
		assertEvaluationBatchProjections(t, router, admin, prefix+"/"+runID, complete(t, runID), 2)
	})
}

func assertEvaluationBatchProjections(t *testing.T, router http.Handler, token, path string, run gradingevaluation.Run, size int) {
	t.Helper()
	var metrics struct {
		Items []gradingevaluation.SliceMetric `json:"slice_metrics"`
	}
	response := e2eExpectStatus(t, router, http.MethodGet, path+"/slice-metrics", token, "", http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &metrics); err != nil || len(metrics.Items) != size+8 {
		t.Fatalf("invalid persisted metric slices: count=%d err=%v", len(metrics.Items), err)
	}
	var subject, single gradingevaluation.Metrics
	for _, item := range metrics.Items {
		if item.ID == "" || item.RunID != run.ID || !item.ComputedAt.Equal(*run.CompletedAt) {
			t.Fatalf("metric lost run identity or timestamp: %#v", item)
		}
		switch item.Value {
		case "mathematics":
			subject = item.Metrics
		case "archetype-1":
			single = item.Metrics
		}
	}
	if subject.SampleCount != size || subject.MAE != 1 || subject.ExactRate != .5 || subject.WithinOneRate != .5 ||
		subject.SevereErrorRate != .5 || subject.FalseZeroRate != .5 || subject.FalseFullRate != 0 ||
		!subject.QWKAvailable || subject.QWK == nil || *subject.QWK != 0 || subject.QWKUnavailableReason != "" {
		t.Fatalf("subject metrics changed: %#v", subject)
	}
	if single.SampleCount != 1 || single.QWKAvailable || single.QWK != nil || single.QWKUnavailableReason != "requires_at_least_two_aligned_observations" {
		t.Fatalf("single-sample QWK must remain NULL with its reason: %#v", single)
	}
	var difficulty struct {
		Items []gradingevaluation.ResponseDifficulty `json:"response_difficulty"`
	}
	response = e2eExpectStatus(t, router, http.MethodGet, path+"/response-difficulty", token, "", http.StatusOK)
	if err := json.Unmarshal(response.Body.Bytes(), &difficulty); err != nil || len(difficulty.Items) != size {
		t.Fatalf("invalid response difficulty: count=%d err=%v", len(difficulty.Items), err)
	}
	first := difficulty.Items[0]
	if first.ID == "" || first.RunID != run.ID || !first.ComputedAt.Equal(*run.CompletedAt) ||
		first.ResponseKey != "response-1" || first.ResponseFingerprint != fmt.Sprintf("%064x", 1) ||
		first.DifficultyScore != .5 || first.DifficultyBand != "medium" || first.NormalizedError != .5 || !first.SevereError ||
		first.OCRQuality != "high" || first.AnswerLength != "medium" || first.RubricComplexity != "low" ||
		first.EvidenceNote != "offline_aligned_score_difference" {
		t.Fatalf("difficulty values or ordering changed: %#v", first)
	}
}
