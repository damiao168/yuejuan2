package capture

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func TestCaptureStudentMatchRejectsConcurrentDecisionAtSameRevision(t *testing.T) {
	store := NewMemoryStore()
	batch, err := store.CreateBatch(t.Context(), "tenant", "exam", "operator", CreateBatchInput{Name: "Review candidate", SourceType: "web_upload"})
	if err != nil {
		t.Fatal(err)
	}
	file, err := store.RegisterFile(t.Context(), "tenant", batch.ID, "operator", RegisterFileInput{FileAssetID: "source", IdempotencyKey: "source"}, FileAssetSnapshot{ID: "source", SHA256: "source", SizeBytes: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.QueueBatch(t.Context(), "tenant", batch.ID, "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyFileResult(t.Context(), "tenant", file.ID, []DecodedPageInput{{SourceIndex: 1, FileAssetID: "decoded"}}); err != nil {
		t.Fatal(err)
	}
	pages, err := store.ListPages(t.Context(), "tenant", batch.ID)
	if err != nil || len(pages) != 1 {
		t.Fatalf("decoded page setup: %v, %v", pages, err)
	}
	submissionID := pages[0].SubmissionID
	handler := NewHandler(store, nil, nil, nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/submissions/{id}/student-match/confirm", handler.ConfirmStudentMatch)
	mux.HandleFunc("POST /api/v1/submissions/{id}/student-match/unknown", handler.MarkStudentUnknown)
	mux.HandleFunc("GET /api/v1/capture-batches/{id}/matching-queue", handler.GetMatchingQueue)
	path := "/api/v1/submissions/" + submissionID + "/student-match"

	type matchResponse struct{ Submission MatchingSubmission }
	type decision struct {
		operator, student string
		response          *httptest.ResponseRecorder
	}
	start := make(chan struct{})
	responses := make(chan decision, 2)
	for _, choice := range []decision{{operator: "first-operator", student: "student-a"}, {operator: "second-operator", student: "student-b"}} {
		body := captureWorkflowBody(t, ConfirmStudentMatchInput{StudentID: choice.student, Revision: 1, Reason: "verified roster entry"})
		request := httptest.NewRequest(http.MethodPost, path+"/confirm", strings.NewReader(body))
		request = request.WithContext(auth.WithUser(t.Context(), auth.User{ID: choice.operator, TenantID: "tenant"}))
		go func() {
			<-start
			choice.response = httptest.NewRecorder()
			mux.ServeHTTP(choice.response, request)
			responses <- choice
		}()
	}
	// 两名操作员都看到修订 1。无论哪次提交先取得写锁，只能接受其中一次。
	close(start)
	first, second := <-responses, <-responses
	if first.response.Code != http.StatusOK {
		first, second = second, first
	}
	winner := captureWorkflowJSON[matchResponse](t, first.response, http.StatusOK).Submission
	requireCaptureWorkflowError(t, second.response, http.StatusConflict, "capture_revision_conflict")
	if winner.StudentID != first.student || winner.IdentityRevision != 2 || winner.IdentityStatus != "matched" || winner.IdentityEvidence["actor_id"] != first.operator {
		t.Fatalf("winner response does not retain the accepted decision and owner: %+v", winner)
	}
	checkQueue := func(status, student string, revision int) {
		t.Helper()
		queuePath := "/api/v1/capture-batches/" + batch.ID + "/matching-queue"
		queue := captureWorkflowJSON[MatchingQueue](t, captureWorkflowRequest(t, mux, "GET", queuePath, "", nil, nil), http.StatusOK)
		if queue.BatchID != batch.ID || queue.ExamID != batch.ExamID || len(queue.Submissions) != 1 {
			t.Fatalf("matching decision not visible in batch: %+v", queue)
		}
		match := queue.Submissions[0]
		if match.ID != submissionID || match.IdentityStatus != status || match.StudentID != student || match.IdentityRevision != revision ||
			len(match.Pages) != 1 || match.Pages[0].ID != pages[0].ID {
			t.Fatalf("unexpected matching projection: %+v", match)
		}
	}
	requireCaptureWorkflowError(t, captureWorkflowRequest(t, mux, "POST", path+"/unknown", `{"revision":1,"reason":"stale review"}`, nil, nil), http.StatusConflict, "capture_revision_conflict")
	checkQueue("matched", first.student, 2)
	unknown := captureWorkflowJSON[matchResponse](t, captureWorkflowRequest(t, mux, "POST", path+"/unknown", `{"revision":2,"reason":"roster evidence withdrawn"}`, nil, nil), http.StatusOK).Submission
	if unknown.IdentityEvidence["method"] != "manual_unknown" || unknown.IdentityEvidence["reason"] != "roster evidence withdrawn" {
		t.Fatalf("unknown decision did not record the new reason: %+v", unknown)
	}
	checkQueue("unknown", "", 3)
}
