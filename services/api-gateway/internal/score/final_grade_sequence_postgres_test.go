package score

import (
	"os"
	"path/filepath"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
)

func TestPostgresFinalGradeSequencePreservesLegacyAndUsesInsertionOrder(t *testing.T) {
	database := confirmationTestDBThrough(t, "000244_arbitration_reviewer_conflict.sql")
	f := newAutomaticReadFixture(t, database)
	f.submitSingleReview(t, 1, 3, "submitted")
	f.submitSingleReview(t, 2, 2, "submitted")
	ctx := t.Context()
	const insertFinal = `INSERT INTO final_grade (
  id,tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,anonymous_code,score,max_score,source,created_by
)
SELECT $1::uuid,seg.tenant_id,sub.exam_id,seg.question_id,seg.question_no,seg.id,sub.id,sub.candidate_no,$2,5,'double_mark_auto',$4::uuid
FROM answer_segment seg JOIN submission sub ON sub.tenant_id=seg.tenant_id AND sub.id=seg.submission_id
WHERE seg.id=$3::uuid`
	insertPair := func(first, second string, firstScore, secondScore int) {
		t.Helper()
		tx, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, insertFinal, first, firstScore, f.segmentIDs[0], f.actor); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, insertFinal, second, secondScore, f.segmentIDs[0], f.actor); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	// 每对的 UUID 降序都与写入先后相反，且同一事务内两条记录的默认创建时间相同。
	const legacyWinner, legacySecond = "00000000-0000-4000-8000-000000000010", "00000000-0000-4000-8000-000000000009"
	const first, second = "00000000-0000-4000-8000-000000000008", "00000000-0000-4000-8000-000000000007"
	insertPair(legacyWinner, legacySecond, 2, 3)
	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000245_final_grade_sequence.sql"))
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, string(migration))

	probe := newAutomaticReadProbe(t, f)
	finalize := func(want float64, firstItem string, versionCount int) {
		t.Helper()
		result, err := probe.store.FinalizeExam(ctx, f.tenant, f.exam, f.actor)
		if err != nil || len(result.SubmissionGrades) != 1 {
			t.Fatalf("finalization=%+v err=%v", result, err)
		}
		grade := result.SubmissionGrades[0]
		if grade.TotalScore != want || len(grade.Items) != versionCount || grade.Items[0].ID != firstItem {
			t.Fatalf("grade=%+v, want total=%v first=%s versions=%d", grade, want, firstItem, versionCount)
		}
	}
	finalize(7, legacyWinner, 4)
	insertPair(first, second, 4, 1)
	var allocated bool
	if err := database.QueryRowContext(ctx, `SELECT a.created_at=b.created_at AND a.grade_sequence>0 AND b.grade_sequence>a.grade_sequence
FROM final_grade a JOIN final_grade b ON b.id=$2::uuid WHERE a.id=$1::uuid`, first, second).Scan(&allocated); err != nil || !allocated {
		t.Fatalf("same-transaction sequence order=%t err=%v", allocated, err)
	}
	finalize(6, second, 6)
	f.exec(t, `UPDATE final_grade SET deleted_at=now() WHERE id=$1::uuid`, second)
	finalize(9, first, 5)

	draft, err := probe.releases.Create(ctx, f.tenant, f.exam, f.actor, scorerelease.CreateInput{Reason: "publish chosen final", IdempotencyKey: "final-grade-sequence"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := probe.releases.Publish(ctx, f.tenant, draft.ID, f.actor); err != nil {
		t.Fatal(err)
	}
	// 新写入的终评不改变已经发布的题分与来源 ID。
	f.exec(t, insertFinal, "00000000-0000-4000-8000-000000000006", 5, f.segmentIDs[0], f.actor)
	published, err := probe.releases.CurrentPublished(ctx, f.tenant, f.exam)
	if err != nil || len(published.Items) != 1 || published.Items[0].TotalScore != 9 || len(published.Questions) != 3 || published.Questions[0].FinalGradeID != first {
		t.Fatalf("published result changed: %+v err=%v", published, err)
	}
}
