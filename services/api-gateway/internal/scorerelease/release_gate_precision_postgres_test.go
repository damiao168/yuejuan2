package scorerelease

import "testing"

func TestPostgresReleaseGateUsesStoredHundredths(t *testing.T) {
	db := formalExportTestDB(t)
	// 0.104 和 0.195 按数据库百分位舍入为 0.10 和 0.20。
	f := seedPublicationScores(t, db, [2]string{"0.61", "0.49"}, [2]string{"0.104", "0.195"})
	ctx := t.Context()
	store := NewPostgresStore(db, nil)
	write := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	gate := func(prepared bool, releaseID string) Gate {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		result, err := store.gateTx(ctx, tx, f.tenantID, f.examID, releaseID, nil, prepared)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	assertLiveCounts := func(coverage, integrity int) {
		t.Helper()
		for _, prepared := range []bool{false, true} {
			result := gate(prepared, "")
			if result.Counts["question_coverage_incomplete"] != coverage || result.Counts["score_integrity_mismatch"] != integrity {
				t.Fatalf("prepared=%v: mismatched release gate counts %+v", prepared, result.Counts)
			}
		}
	}
	assertLiveCounts(0, 0)

	// 两道题的终评满分合计仍为 1.10，只有逐题比对才能发现 0.01 的错配。
	write(`UPDATE final_grade SET max_score=CASE WHEN question_id=$3::uuid THEN 0.62 ELSE 0.48 END WHERE tenant_id=$1 AND exam_id=$2`, f.tenantID, f.examID, f.questionIDs[0])
	assertLiveCounts(1, 0)
	write(`UPDATE final_grade SET max_score=CASE WHEN question_id=$3::uuid THEN 0.61 ELSE 0.49 END WHERE tenant_id=$1 AND exam_id=$2`, f.tenantID, f.examID, f.questionIDs[0])
	write(`UPDATE submission_grade SET total_score=0.31 WHERE tenant_id=$1 AND exam_id=$2`, f.tenantID, f.examID)
	assertLiveCounts(0, 1)
	write(`UPDATE submission_grade SET total_score=0.30 WHERE tenant_id=$1 AND exam_id=$2`, f.tenantID, f.examID)

	draft, err := NewService(store).Create(ctx, f.tenantID, f.examID, f.actorID, CreateInput{Reason: "synthetic decimal marks", IdempotencyKey: "decimal-mark-check"})
	if err != nil {
		t.Fatal(err)
	}
	if got := gate(false, draft.ID).Counts["release_snapshot_incomplete"]; got != 0 {
		t.Fatalf("draft with exact hundredths was blocked: %d", got)
	}
	write(`UPDATE score_release_item SET total_score=0.31 WHERE tenant_id=$1 AND release_id=$2`, f.tenantID, draft.ID)
	if got := gate(false, draft.ID).Counts["release_snapshot_incomplete"]; got != 1 {
		t.Fatalf("draft with one hundredth discrepancy should be blocked: %d", got)
	}

	// PostgreSQL 允许 NaN 写入这些 NUMERIC 列，并将两个 NaN 判为相等。
	// 人为损坏两边的事实，验证两边同时失真时仍阻断发布。
	write(`UPDATE final_grade SET score='NaN',max_score='NaN' WHERE tenant_id=$1 AND exam_id=$2`, f.tenantID, f.examID)
	write(`UPDATE submission_grade SET total_score='NaN',max_score='NaN' WHERE tenant_id=$1 AND exam_id=$2`, f.tenantID, f.examID)
	assertLiveCounts(1, 1)
	write(`UPDATE score_release_item SET total_score='NaN',max_score='NaN' WHERE tenant_id=$1 AND release_id=$2`, f.tenantID, draft.ID)
	write(`UPDATE score_release_question SET score='NaN',max_score='NaN' WHERE tenant_id=$1 AND release_id=$2`, f.tenantID, draft.ID)
	if got := gate(false, draft.ID).Counts["release_snapshot_incomplete"]; got != 1 {
		t.Fatalf("draft with non-finite scores should be blocked: %d", got)
	}
}
