package main

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestPrepareSegmentsUsesQualityCheckedRevision(t *testing.T) {
	for _, test := range []struct {
		name, submission, wantError string
		status                      int
		wantQueries                 int
	}{
		{name: "current_revision", submission: `{"quality_status":"passed","revision":7}`, status: http.StatusOK, wantQueries: 3},
		{name: "changed_after_quality", submission: `{"quality_status":"passed","revision":7}`, status: http.StatusConflict, wantError: "mark C001 ready for OCR"},
		{name: "incorrect_status_receipt", submission: `{"quality_status":"passed","revision":7}`, status: http.StatusOK, wantError: "ready receipt"},
		{name: "changed_after_status", submission: `{"quality_status":"passed","revision":7}`, status: http.StatusOK, wantError: "revision changed before segmentation", wantQueries: 1},
		{name: "wrong_page_receipt", submission: `{"quality_status":"passed","revision":7}`, status: http.StatusOK, wantError: "segment receipt does not match Q1", wantQueries: 3},
		{name: "missing_revision", submission: `{"quality_status":"passed"}`, wantError: "valid revision"},
		{name: "fractional_revision", submission: `{"quality_status":"passed","revision":7.5}`, wantError: "valid revision"},
		{name: "requires_review", submission: `{"quality_status":"review","revision":7}`, wantError: "requires operator action"},
	} {
		t.Run(test.name, func(t *testing.T) {
			statusCalls := 0
			receipt := batch9ReadyReceipt
			if test.name == "incorrect_status_receipt" {
				receipt = strings.Replace(receipt, `"revision":8`, `"revision":9`, 1)
			}
			client := batch9Client(func(request *http.Request) (*http.Response, error) {
				switch request.URL.Path {
				case "/api/v1/submissions/submission/quality-check":
					return batch9Response(request, http.StatusOK, `{"result":{"valid":true}}`), nil
				case "/api/v1/submissions/submission/run-quality-check":
					return batch9Response(request, http.StatusAccepted, `{}`), nil
				case "/api/v1/submissions/submission":
					return batch9Response(request, http.StatusOK, `{"submission":`+test.submission+`}`), nil
				case "/api/v1/submissions/submission/status":
					statusCalls++
					var body struct {
						Status   string `json:"status"`
						Revision int    `json:"expected_revision"`
					}
					if err := json.NewDecoder(request.Body).Decode(&body); err != nil || body.Status != "ready_for_ocr" || body.Revision != 7 {
						t.Fatalf("transition body=%+v, err=%v", body, err)
					}
					return batch9Response(request, test.status, receipt), nil
				default:
					t.Fatalf("unexpected request: %s", request.URL.Path)
					return nil, nil
				}
			})
			questions := []questionDef{{QuestionNo: "Q1"}}
			segmentQuery := batch9SegmentQuery(questions)
			script := &batch9SQLScript{queryResult: func(query string, args []any) [][]driver.Value {
				if strings.Contains(query, "SELECT true FROM submission") {
					if statusCalls != 1 || args[5] != int64(8) {
						t.Fatalf("segmentation locked the wrong revision: %v", args)
					}
					if test.name == "changed_after_status" {
						return [][]driver.Value{}
					}
				}
				rows := segmentQuery(query, args)
				if test.name == "wrong_page_receipt" && strings.Contains(query, "INSERT INTO answer_segment(") {
					rows[0][3] = "another-page"
				}
				return rows
			}}
			run := candidateImport{
				candidate: candidateDef{CandidateNo: "C001", Synthetic: true}, client: client, submissionID: "submission",
				db: openBatch9DB(t, script), examID: "exam", users: importUsers{tenantID: "tenant", adminID: "admin"},
				data: dataset{Questions: questions}, questions: importQuestionBindings{questionIDs: map[string]string{"Q1": "question-1"}},
				pages: []pageRecord{{ID: "page-1", PageNo: 1, FileAsset: map[string]any{"id": "asset-4"}}},
			}
			result := importResult{}
			err := run.prepareSegments(context.Background(), &result)
			if script.queryCount != test.wantQueries {
				t.Fatalf("queried %d times, want %d: %v", script.queryCount, test.wantQueries, script.events)
			}
			if test.wantError == "" {
				if err != nil || statusCalls != 1 || result.AnswerSegmentCount != 1 || run.segmentByQuestion["Q1"] != "segment-Q1" {
					t.Fatalf("success: err=%v status=%d result=%+v", err, statusCalls, result)
				}
			} else {
				// 状态冲突是新事实的信号；导入必须停住，不能换修订号重试后继续分段。
				if err == nil || !strings.Contains(err.Error(), test.wantError) || statusCalls > 1 || result.AnswerSegmentCount != 0 {
					t.Fatalf("rejected: err=%v status=%d", err, statusCalls)
				}
				if test.wantQueries > 0 && script.events[len(script.events)-1].Kind != "rollback" {
					t.Fatalf("rejected segmentation must roll back: %v", script.events)
				}
			}
		})
	}
}
