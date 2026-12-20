package capture

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPostgresCaptureExclusionPreservesSharedPageAndRetainedGrades(t *testing.T) {
	f, selectedBatch, selectedFile, selectedPage, retainedPage, submission, submissionPage := seedSharedExclusionPage(t)
	excludedSegment := seedSharedExclusionSegment(t, f, selectedPage, "1")
	retainedSegment := seedSharedExclusionSegment(t, f, retainedPage, "2")
	grade := uuid.NewString()
	f.exec(t, `INSERT INTO human_grade(id,tenant_id,review_task_id,answer_segment_id,reviewer_id,score,max_score,grade_round)
VALUES($1,$2,$3,$4,$5,4,5,'single')`, grade, f.tenant, uuid.NewString(), retainedSegment, f.actor)
	input := ExcludeFileInput{Reason: "排除误选的扫描来源"}
	batch, err := f.store.ExcludeFile(f.ctx, f.tenant, selectedFile, f.actor, input)
	if err != nil || batch.ID != selectedBatch || batch.PageCount != 0 {
		t.Fatalf("exclude selected capture source: batch=%+v error=%v", batch, err)
	}
	var selectedGone, retainedLive, submissionLive, canonicalPageLive, selectedSegmentGone, retainedGradeLive bool
	err = f.db.QueryRowContext(f.ctx, `SELECT
 EXISTS(SELECT 1 FROM capture_page WHERE tenant_id=$1 AND id=$2 AND status='deleted'),
 EXISTS(SELECT 1 FROM capture_page WHERE tenant_id=$1 AND id=$3 AND status='ready'),
 EXISTS(SELECT 1 FROM submission WHERE tenant_id=$1 AND id=$4 AND deleted_at IS NULL AND actual_page_count=1),
 EXISTS(SELECT 1 FROM submission_page WHERE tenant_id=$1 AND id=$5 AND deleted_at IS NULL),
 EXISTS(SELECT 1 FROM answer_segment WHERE tenant_id=$1 AND id=$6 AND processing_status='invalidated' AND deleted_at IS NOT NULL),
 EXISTS(SELECT 1 FROM answer_segment a JOIN human_grade g ON g.tenant_id=a.tenant_id AND g.answer_segment_id=a.id
   WHERE a.tenant_id=$1 AND a.id=$7 AND a.deleted_at IS NULL AND g.id=$8 AND g.score=4 AND g.deleted_at IS NULL)`,
		f.tenant, selectedPage, retainedPage, submission, submissionPage, excludedSegment, retainedSegment, grade).
		Scan(&selectedGone, &retainedLive, &submissionLive, &canonicalPageLive, &selectedSegmentGone, &retainedGradeLive)
	if err != nil || !selectedGone || !retainedLive || !submissionLive || !canonicalPageLive || !selectedSegmentGone || !retainedGradeLive {
		t.Fatalf("shared page facts: selected=%t retained=%t submission=%t page=%t crop=%t grade=%t error=%v",
			selectedGone, retainedLive, submissionLive, canonicalPageLive, selectedSegmentGone, retainedGradeLive, err)
	}
}

func TestPostgresCaptureExclusionRejectsAmbiguousSharedPageOrGradedSource(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"retained capture references a different image", errSharedExclusionSource},
		{"selected capture references another submission's page", errSharedExclusionSource},
		{"grade comes from the source being removed", ErrFileHasGrades},
		{"concurrent capture changes hold the collection lock", ErrConflict},
		{"capture collection already sealed", errCaptureCollectionClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, file, selected, retained, _, _ := seedSharedExclusionPage(t)
			switch tc.want {
			case ErrFileHasGrades:
				segment := seedSharedExclusionSegment(t, f, selected, "1")
				f.exec(t, `INSERT INTO human_grade(tenant_id,review_task_id,answer_segment_id,reviewer_id,score,max_score,grade_round)
VALUES($1,$2,$3,$4,4,5,'single')`, f.tenant, uuid.NewString(), segment, f.actor)
			}
			if tc.name == "retained capture references a different image" {
				f.exec(t, `UPDATE capture_page SET decoded_file_asset_id=$3 WHERE tenant_id=$1 AND id=$2`, f.tenant, retained, uuid.NewString())
			}
			if tc.name == "selected capture references another submission's page" {
				unrelated := f.submission(t, "", 1)
				f.exec(t, `UPDATE capture_page SET submission_id=$3 WHERE tenant_id=$1 AND id=$2`, f.tenant, selected, unrelated)
			}
			if tc.want == errCaptureCollectionClosed {
				f.exec(t, `UPDATE capture_collection SET completed_at=now(),completed_by=$3 WHERE tenant_id=$1 AND exam_id=$2`, f.tenant, f.exam, f.actor)
			}
			before := f.facts(t)
			if tc.name == "concurrent capture changes hold the collection lock" {
				// 模拟另一批次先改采集事实。收卷锁不可用时，排除请求要提示重试。
				tx, err := f.db.BeginTx(f.ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err := tx.ExecContext(f.ctx, `SELECT revision FROM capture_collection
WHERE tenant_id=$1 AND exam_id=$2 FOR UPDATE`, f.tenant, f.exam); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
			defer cancel()
			_, err := f.store.ExcludeFile(ctx, f.tenant, file, f.actor, ExcludeFileInput{Reason: "核对后撤回这份扫描"})
			if !errors.Is(err, tc.want) || f.facts(t) != before {
				t.Fatalf("failed exclusion changed capture facts or returned %v, want %v", err, tc.want)
			}
		})
	}
}

func seedSharedExclusionPage(t *testing.T) (
	fixture captureIdentityFixture, selectedBatch, selectedFile, selectedPage, retainedPage, submission, submissionPage string,
) {
	t.Helper()
	fixture = newCaptureIdentityFixture(t)
	seedCaptureMoveDependencies(t, fixture)
	fixture.exec(t, `CREATE TABLE human_grade (LIKE public.human_grade INCLUDING ALL)`)
	selectedBatch, selectedFile = fixture.batchAndFile(t)
	retainedBatch, retainedFile := fixture.batchAndFile(t)
	submission = fixture.submission(t, fixture.student, 1)
	selectedPage = fixture.page(t, selectedBatch, selectedFile, submission, 1)
	retainedPage = uuid.NewString()
	// 两个批次引用同一提交页和同一张原图，裁切各自绑定到不同的配准。
	fixture.exec(t, `INSERT INTO capture_page(id,tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,
 submission_page_id,assigned_page_no,sequence_no,decoded_file_asset_id,status)
SELECT $5,tenant_id,$3,$4,source_index,submission_id,submission_page_id,assigned_page_no,sequence_no,decoded_file_asset_id,status
FROM capture_page WHERE tenant_id=$1 AND id=$2`, fixture.tenant, selectedPage, retainedBatch, retainedFile, retainedPage)
	if err := fixture.db.QueryRowContext(fixture.ctx, `SELECT submission_page_id::text FROM capture_page WHERE tenant_id=$1 AND id=$2`,
		fixture.tenant, selectedPage).Scan(&submissionPage); err != nil {
		t.Fatal(err)
	}
	return fixture, selectedBatch, selectedFile, selectedPage, retainedPage, submission, submissionPage
}

func seedSharedExclusionSegment(t *testing.T, f captureIdentityFixture, capturePage, questionNo string) string {
	t.Helper()
	run, segment := uuid.NewString(), uuid.NewString()
	hash := strings.Repeat("a", 64)
	f.exec(t, `INSERT INTO page_registration_run(id,tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,
 template_id,template_content_hash,page_no,profile_version,processing_status,match_status)
SELECT $3,tenant_id,id,submission_page_id,decoded_file_asset_id,$4,$5,$4,assigned_page_no,'fixture','completed','needs_review'
FROM capture_page WHERE tenant_id=$1 AND id=$2`, f.tenant, capturePage, run, hash, uuid.NewString())
	f.exec(t, `INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status,
 registration_run_id,processing_status)
SELECT $3,tenant_id,submission_id,submission_page_id,$4,$5,'{}','configured_answer_area','accepted',$6,'completed'
FROM capture_page WHERE tenant_id=$1 AND id=$2`, f.tenant, capturePage, segment, uuid.NewString(), questionNo, run)
	return segment
}
