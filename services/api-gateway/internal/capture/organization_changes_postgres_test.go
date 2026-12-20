package capture

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
)

func TestPostgresCaptureOrganizationChangesReadOnlyAffectedSubmissions(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	seedCaptureMoveDependencies(t, f)
	batch, file := f.batchAndFile(t)
	source := f.submission(t, f.student, 3)
	retained := f.page(t, batch, file, source, 1)
	moved, _ := seedMovableCapturePages(t, f, batch, file, source, 2)

	// 为同一批次加入大量无关答卷和冻结名册。拆合交接只需受影响的答卷和页面。
	const unrelated = 512
	f.exec(t, `
INSERT INTO exam_candidate_snapshot(tenant_id,exam_id,student_id,student_no_snapshot,student_name_snapshot,
  grade_id_snapshot,grade_name_snapshot,class_id_snapshot,class_name_snapshot)
SELECT $1,$2,gen_random_uuid(),'unrelated-'||n,'Synthetic candidate',gen_random_uuid(),'Synthetic grade',$3,'Synthetic class'
FROM generate_series(1,$4::int) AS n
`, f.tenant, f.exam, f.class, unrelated)
	f.exec(t, `
WITH inserted AS (
  INSERT INTO submission(tenant_id,exam_id,source_type,status,expected_page_count,actual_page_count,quality_status,collected_by,identity_status)
  SELECT $1,$2,'image_upload','pages_uploaded',1,1,'passed',$3,'unassigned' FROM generate_series(1,$6::int)
  RETURNING id
), numbered AS (
  SELECT id,(row_number() OVER (ORDER BY id)+3)::int AS page_no FROM inserted
)
INSERT INTO capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,assigned_page_no,sequence_no,decoded_file_asset_id,status)
SELECT $1,$4,$5,page_no,id,page_no,page_no,gen_random_uuid(),'ready' FROM numbered
`, f.tenant, f.exam, f.actor, batch, file, unrelated)

	store, trace := traceCaptureMoveStatements(t, f)
	handler := NewHandler(store, nil, nil, nil, nil)
	split := SplitSubmissionInput{SubmissionID: source, PageIDs: moved, Reason: "separate synthetic scans"}
	response := captureOrganizationChangesRequest(t, f, batch, handler.SplitSubmission, split)
	var changes MatchingQueue
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &changes) != nil {
		t.Fatalf("split returned %d: %s", response.Code, response.Body)
	}
	newID := movedCaptureSubmission(t, f, source)
	assertCaptureOrganizationChanges(t, changes, batch, f.exam, "", map[string][]string{
		source: {retained}, newID: moved,
	})
	assertCaptureOrganizationReadBudget(t, "split", trace)

	*trace = captureMoveStatementCount{}
	merge := MergeSubmissionsInput{TargetSubmissionID: source, SourceSubmissionID: newID, Reason: "combine synthetic scans"}
	response = captureOrganizationChangesRequest(t, f, batch, handler.MergeSubmissions, merge)
	changes = MatchingQueue{}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &changes) != nil {
		t.Fatalf("merge returned %d: %s", response.Code, response.Body)
	}
	assertCaptureOrganizationChanges(t, changes, batch, f.exam, newID, map[string][]string{
		source: append([]string{retained}, moved...),
	})
	assertCaptureOrganizationReadBudget(t, "merge", trace)
}

func TestPostgresCaptureOrganizationChangesReadFailureRollsBack(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	seedCaptureMoveDependencies(t, f)
	batch, file := f.batchAndFile(t)
	source := f.submission(t, "", 2)
	f.page(t, batch, file, source, 1)
	pages, _ := seedMovableCapturePages(t, f, batch, file, source, 1)
	before := f.facts(t)
	// 审计写入发生于移动后。制造只会在读取响应时触发的解码错误，核对移动及审计都回滚。
	f.exec(t, `
CREATE FUNCTION invalidate_split_response() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE submission SET identity_evidence='[]'::jsonb WHERE tenant_id=NEW.tenant_id AND id=NEW.target_id;
 RETURN NEW;
END $$;
CREATE TRIGGER invalidate_split_response AFTER INSERT ON capture_operation
FOR EACH ROW EXECUTE FUNCTION invalidate_split_response()
`)
	handler := NewHandler(f.store, nil, nil, nil, nil)
	input := SplitSubmissionInput{SubmissionID: source, PageIDs: pages, Reason: "separate synthetic scans"}
	response := captureOrganizationChangesRequest(t, f, batch, handler.SplitSubmission, input)
	if response.Code != http.StatusInternalServerError || f.facts(t) != before {
		t.Fatalf("response read failure did not roll back: HTTP %d %s", response.Code, response.Body)
	}
	f.exec(t, `DROP TRIGGER invalidate_split_response ON capture_operation`)
	response = captureOrganizationChangesRequest(t, f, batch, handler.SplitSubmission, input)
	if response.Code != http.StatusOK {
		t.Fatalf("retry after rollback returned %d: %s", response.Code, response.Body)
	}
}

func captureOrganizationChangesRequest(t *testing.T, f captureIdentityFixture, batch string, handler http.HandlerFunc, input any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithUser(f.ctx, auth.User{TenantID: f.tenant, ID: f.actor})
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/?view=changes", strings.NewReader(string(payload)))
	r.SetPathValue("id", batch)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, r)
	return response
}

func assertCaptureOrganizationChanges(t *testing.T, changes MatchingQueue, batch, exam, removed string, expected map[string][]string) {
	t.Helper()
	if changes.BatchID != batch || changes.ExamID != exam || changes.View != matchingOrganizationChangesView ||
		changes.RemovedSubmissionID != removed || changes.Candidates == nil || len(changes.Candidates) != 0 || len(changes.Submissions) != len(expected) {
		t.Fatalf("unexpected changes response: %+v", changes)
	}
	for _, item := range changes.Submissions {
		var pages []string
		for _, page := range item.Pages {
			pages = append(pages, page.ID)
			if page.SubmissionID != item.ID || page.CaptureBatchID != batch {
				t.Fatalf("page escaped selected submission or batch: %+v", page)
			}
		}
		if _, err := uuid.Parse(item.ID); err != nil || !slices.Equal(pages, expected[item.ID]) || item.IdentityStatus != "unassigned" {
			t.Fatalf("submission %s has pages %v or invalid identity, want %v", item.ID, pages, expected[item.ID])
		}
	}
}

func assertCaptureOrganizationReadBudget(t *testing.T, action string, trace *captureMoveStatementCount) {
	t.Helper()
	if !trace.committed || trace.statements != 22 || trace.afterCommit != 0 || trace.rosterReads != 0 {
		t.Fatalf("%s response read tested %d queries before commit, %d after, %d frozen roster reads, committed=%t",
			action, trace.statements, trace.afterCommit, trace.rosterReads, trace.committed)
	}
}
