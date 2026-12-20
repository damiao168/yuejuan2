package capture

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestPostgresCaptureMatchingPagesEnforceCursorAndBatchScope(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	batch, file := f.batchAndFile(t)
	otherBatch, otherFile := f.batchAndFile(t)
	selected := f.submission(t, f.student, 2)
	retained := f.page(t, batch, file, selected, 1)
	f.exec(t, `UPDATE capture_page SET status='deleted' WHERE tenant_id=$1 AND id=$2`, f.tenant, retained)
	f.page(t, otherBatch, otherFile, selected, 2)
	other := f.submission(t, "", 1)
	f.page(t, otherBatch, otherFile, other, 3)
	// 当前批次之外的页面以及可恢复的页状态，用于核对页数与原工作区一致。
	const large = 502
	f.exec(t, `
WITH inserted AS (
 INSERT INTO submission(tenant_id,exam_id,source_type,status,expected_page_count,actual_page_count,quality_status,collected_by,identity_status)
 SELECT $1,$2,'image_upload','pages_uploaded',1,1,'passed',$3,'unassigned' FROM generate_series(1,$6::int)
 RETURNING id
), numbered AS (
 SELECT id,(row_number() OVER (ORDER BY id)+1)::int AS page_no FROM inserted
)
INSERT INTO capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,assigned_page_no,sequence_no,decoded_file_asset_id,status)
SELECT $1,$4,$5,page_no,id,page_no,page_no,gen_random_uuid(),'ready' FROM numbered
`, f.tenant, f.exam, f.actor, batch, file, large)
	h := NewHandler(f.store, nil, nil, nil, nil)
	query := url.Values{"view": {"submissions"}}
	first := decodeMatchingPage[MatchingSubmissionPage](t, matchingPageRequest(h, f.tenant, batch, query))
	if first.View != "submissions" || first.BatchID != batch || first.ExamID != f.exam || len(first.Submissions) != 100 || !first.HasMore {
		t.Fatalf("unexpected matching first page size or scope: %+v", first)
	}
	query.Set("limit", "500")
	first = decodeMatchingPage[MatchingSubmissionPage](t, matchingPageRequest(h, f.tenant, batch, query))
	query.Set("cursor", first.NextCursor)
	last := decodeMatchingPage[MatchingSubmissionPage](t, matchingPageRequest(h, f.tenant, batch, query))
	if len(first.Submissions) != 500 || !first.HasMore || len(last.Submissions) != 3 || last.HasMore || last.NextCursor != "" {
		t.Fatalf("unexpected matching page boundaries: first=%d last=%d", len(first.Submissions), len(last.Submissions))
	}
	previous := ""
	for _, item := range append(first.Submissions, last.Submissions...) {
		if item.ID <= previous || item.ID == other || item.PageCount != 1 {
			t.Fatalf("out of sequence or out of scope: %+v", item)
		}
		previous = item.ID
	}
	query.Del("cursor")
	query.Set("submission_id", selected)
	response := matchingPageRequest(h, f.tenant, batch, query)
	exact := decodeMatchingPage[MatchingSubmissionPage](t, response)
	if len(exact.Submissions) != 1 || exact.Submissions[0].StudentName != "Synthetic student" || exact.Submissions[0].StudentID != f.student ||
		exact.Submissions[0].StudentNo != "001" || exact.Submissions[0].StudentClassName != "Synthetic class" ||
		exact.Submissions[0].CandidateNo != "001" || exact.Submissions[0].IdentityStatus != "matched" || strings.Contains(response.Body.String(), `"pages"`) {
		t.Fatalf("unexpected selected matching summary: %s", response.Body)
	}
	query.Set("submission_id", other)
	if foreign := decodeMatchingPage[MatchingSubmissionPage](t, matchingPageRequest(h, f.tenant, batch, query)); len(foreign.Submissions) != 0 {
		t.Fatalf("another batch leaked a submission: %+v", foreign.Submissions)
	}
	if denied := matchingPageRequest(h, uuid.NewString(), batch, query); denied.Code != http.StatusNotFound {
		t.Fatalf("another tenant was not rejected: %d", denied.Code)
	}
	f.exec(t, `
INSERT INTO exam_candidate_snapshot(tenant_id,exam_id,student_id,student_no_snapshot,student_name_snapshot,
  grade_id_snapshot,grade_name_snapshot,class_id_snapshot,class_name_snapshot)
SELECT $1,$2,gen_random_uuid(),'unrelated-'||n,'Synthetic candidate',gen_random_uuid(),'Synthetic grade',$3,'Synthetic class'
FROM generate_series(1,$4::int) AS n
`, f.tenant, f.exam, f.class, large)
	query = url.Values{"view": {"candidates"}, "submission_id": {selected}, "limit": {"500"}}
	firstCandidates := decodeMatchingPage[MatchingCandidatePage](t, matchingPageRequest(h, f.tenant, batch, query))
	query.Set("cursor", firstCandidates.NextCursor)
	lastCandidates := decodeMatchingPage[MatchingCandidatePage](t, matchingPageRequest(h, f.tenant, batch, query))
	if len(firstCandidates.Candidates) != 500 || !firstCandidates.HasMore || len(lastCandidates.Candidates) != 3 || lastCandidates.HasMore || lastCandidates.NextCursor != "" {
		t.Fatalf("unexpected roster page boundaries: first=%d last=%d", len(firstCandidates.Candidates), len(lastCandidates.Candidates))
	}
}

func TestPostgresCaptureMatchingCandidatesKeepFrozenSearchAndOccupiedBoundary(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	batch, file := f.batchAndFile(t)
	otherBatch, otherFile := f.batchAndFile(t)
	selected := f.submission(t, f.student, 1)
	f.page(t, batch, file, selected, 1)
	taken, outside, tied := uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.roster(t, f.tenant, f.exam, taken, "002")
	f.roster(t, f.tenant, f.exam, outside, "003")
	f.roster(t, f.tenant, f.exam, tied, "003")
	f.roster(t, f.tenant, uuid.NewString(), uuid.NewString(), "004")
	f.roster(t, uuid.NewString(), f.exam, uuid.NewString(), "005")
	other := f.submission(t, "", 1)
	f.page(t, batch, file, other, 2)
	f.exec(t, `UPDATE submission SET student_id=$1,candidate_no='002',identity_status='matched' WHERE id=$2`, taken, other)
	outsideSubmission := f.submission(t, "", 1)
	f.page(t, otherBatch, otherFile, outsideSubmission, 1)
	f.exec(t, `UPDATE submission SET student_id=$1,candidate_no='003',identity_status='matched' WHERE id=$2`, outside, outsideSubmission)
	f.exec(t, `UPDATE exam_candidate_snapshot SET student_name_snapshot='Freeze 10%_literal' WHERE tenant_id=$1 AND exam_id=$2 AND student_id=$3`, f.tenant, f.exam, tied)

	h := NewHandler(f.store, nil, nil, nil, nil)
	query := url.Values{"view": {"candidates"}, "submission_id": {selected}, "limit": {"1"}}
	var rows []StudentCandidate
	for range 3 {
		page := decodeMatchingPage[MatchingCandidatePage](t, matchingPageRequest(h, f.tenant, batch, query))
		if page.View != "candidates" || page.BatchID != batch || page.ExamID != f.exam || len(page.Candidates) != 1 {
			t.Fatalf("incorrect candidate page: %+v", page)
		}
		rows = append(rows, page.Candidates[0])
		if page.HasMore != (len(rows) < 3) || (page.NextCursor != "") != page.HasMore {
			t.Fatalf("candidate cursor or final page flag incorrect: %+v", page)
		}
		query.Set("cursor", page.NextCursor)
	}
	if rows[0].ID != f.student || rows[1].StudentNo != "003" || rows[2].StudentNo != "003" || rows[1].ID >= rows[2].ID ||
		!(rows[1].ID == outside || rows[1].ID == tied) || !(rows[2].ID == outside || rows[2].ID == tied) {
		t.Fatalf("occupied student, selected student or tied cursor incorrect: %+v", rows)
	}
	query.Set("search", "%_")
	literal := decodeMatchingPage[MatchingCandidatePage](t, matchingPageRequest(h, f.tenant, batch, query))
	if len(literal.Candidates) != 1 || literal.Candidates[0].ID != tied || literal.Candidates[0].Name != "Freeze 10%_literal" {
		t.Fatalf("search matched nonliteral wildcard or wrong roster: %+v", literal)
	}
	query.Set("submission_id", outsideSubmission)
	if denied := matchingPageRequest(h, f.tenant, batch, query); denied.Code != http.StatusNotFound {
		t.Fatalf("submission from another batch leaked matching candidates: %d", denied.Code)
	}
}
