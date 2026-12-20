package capture

import (
	"database/sql/driver"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/google/uuid"
)

func TestCaptureTargetsUseExamAndSelectorScopeAndKeepEveryPage(t *testing.T) {
	const submissionID = "20000000-0000-4000-8000-00000000000a"
	const studentID = "20000000-0000-4000-8000-00000000000b"
	query := printLedgerQuery{
		fragments: []string{"cp.tenant_id=sub.tenant_id", "cp.status<>'deleted'", "batch.tenant_id=cp.tenant_id", "batch.exam_id=sub.exam_id",
			"sub.tenant_id=$1::uuid AND sub.exam_id=$2::uuid AND sub.deleted_at IS NULL", "($3::uuid IS NULL OR sub.id=$3::uuid) AND ($4::uuid IS NULL OR sub.student_id=$4::uuid)"},
		args: []driver.Value{"tenant", "exam", submissionID, studentID}, columns: 4,
		values: [][]driver.Value{{"batch-one", submissionID, "page-one", "0042"}, {"batch-two", submissionID, "page-two", "0042"}},
	}
	queries := []printLedgerQuery{query, query, query}
	queries[1].args = []driver.Value{"tenant", "exam", submissionID, nil}
	queries[2].args = []driver.Value{"tenant", "exam", nil, studentID}
	store := printLedgerStore(t, queries)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /exams/{examId}/capture-targets", NewHandler(store, nil, nil, nil, nil).FindTargets)
	const endpoint = "/exams/exam/capture-targets"
	// 空筛选不应展开为整场考试的采集定位；有效筛选可能对应多个批次的页面。
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "GET", endpoint, "", nil, nil), http.StatusBadRequest, "capture_invalid_input")
	type response struct{ Targets []Target }
	want := []Target{
		{BatchID: "batch-one", SubmissionID: submissionID, PageID: "page-one", CandidateNo: "0042"},
		{BatchID: "batch-two", SubmissionID: submissionID, PageID: "page-two", CandidateNo: "0042"},
	}
	for _, filters := range []string{"?submission_id=" + submissionID + "&student_id=" + studentID, "?submission_id=" + submissionID, "?student_id=" + studentID} {
		out := captureWorkflowJSON[response](t, captureWorkflowRequest(t, mux, "GET", endpoint+filters, "", nil, nil), http.StatusOK)
		if !reflect.DeepEqual(out.Targets, want) {
			t.Fatalf("filters=%s targets=%+v want=%+v", filters, out.Targets, want)
		}
	}
	// 错写其中一个标识时，即使另一个可匹配，也必须返回 JSON 空数组。
	for _, filters := range []string{"?submission_id=invalid", "?submission_id=" + submissionID + "&student_id=%7B" + studentID + "%7D"} {
		out := captureWorkflowJSON[response](t, captureWorkflowRequest(t, mux, "GET", endpoint+filters, "", nil, nil), http.StatusOK)
		if out.Targets == nil || len(out.Targets) != 0 {
			t.Fatalf("filters=%s targets=%+v want a non-nil empty list", filters, out.Targets)
		}
	}

	query.readErr = errors.New("synthetic capture target cursor interrupted")
	partial := printLedgerStore(t, []printLedgerQuery{query})
	if _, err := partial.FindTargets(t.Context(), "tenant", "exam", submissionID, studentID); !errors.Is(err, query.readErr) {
		t.Fatalf("incomplete target rows were returned as success: %v", err)
	}
}

func TestPostgresCaptureTargetsUseNativeUUIDsWithinExamAndTenant(t *testing.T) {
	f := newCaptureIdentityFixture(t)
	batch, file := f.batchAndFile(t)
	otherBatch, otherFile := f.batchAndFile(t)
	submissionID := f.submission(t, f.student, 3)
	page := f.page(t, batch, file, submissionID, 1)
	deleted := f.page(t, batch, file, submissionID, 2)
	otherPage := f.page(t, otherBatch, otherFile, submissionID, 3)
	f.exec(t, `UPDATE capture_page SET status='deleted' WHERE tenant_id=$1 AND id=$2`, f.tenant, deleted)
	want := []Target{
		{BatchID: batch, SubmissionID: submissionID, PageID: page, CandidateNo: "001"},
		{BatchID: otherBatch, SubmissionID: submissionID, PageID: otherPage, CandidateNo: "001"},
	}
	if batch > otherBatch {
		want[0], want[1] = want[1], want[0]
	}
	for _, filters := range [][2]string{{submissionID, f.student}, {submissionID, ""}, {"", f.student}} {
		got, err := f.store.FindTargets(f.ctx, f.tenant, f.exam, filters[0], filters[1])
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("filters=%v targets=%+v err=%v want=%+v", filters, got, err, want)
		}
	}
	for _, scope := range []struct{ tenant, examID, student string }{
		{uuid.NewString(), f.exam, f.student},
		{f.tenant, uuid.NewString(), f.student},
		{f.tenant, f.exam, uuid.NewString()},
		{f.tenant, f.exam, "{" + f.student + "}"},
	} {
		got, err := f.store.FindTargets(f.ctx, scope.tenant, scope.examID, submissionID, scope.student)
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("scope=%+v targets=%+v err=%v want a non-nil empty list", scope, got, err)
		}
	}
}
