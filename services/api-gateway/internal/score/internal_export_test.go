package score

import (
	"bytes"
	"encoding/csv"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestInternalGradesCSVPreservesLegacyShape(t *testing.T) {
	const exportedAt = "2026-12-02T10:00:00Z"
	const watermark = "EduGrade export internal-draft tenant=tenant exam=exam actor=actor at=" + exportedAt
	var content bytes.Buffer
	grade := SubmissionGrade{SubmissionID: "submission", StudentID: "student", AnonymousCode: "=1+1", TotalScore: 2.5, MaxScore: 5, Status: "locked", Locked: true}
	if err := writeInternalGradesCSV(&content, []SubmissionGrade{grade}, "actor", exportedAt, watermark); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&content).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || !slices.Equal(rows[0], []string{
		"submission_id", "student_id", "anonymous_code", "total_score", "max_score", "status", "locked", "exported_by", "exported_at", "watermark",
	}) || !slices.Equal(rows[1], []string{"submission", "student", "'=1+1", "2.50", "5.00", "locked", "true", "actor", exportedAt, watermark}) {
		t.Fatalf("unexpected internal grades CSV: %#v", rows)
	}
}

func TestInternalGradesCSVPropagatesBufferedWriteFailures(t *testing.T) {
	syntheticWriteError := errors.New("output unavailable")
	for _, anonymousCode := range []string{"A1", strings.Repeat("A", 8192)} {
		// 小记录在 Flush 时失败，大记录在写入当行时失败。两条路径均应返回原错误。
		err := writeInternalGradesCSV(failedInternalCSVWriter{err: syntheticWriteError}, []SubmissionGrade{{AnonymousCode: anonymousCode}}, "actor", "now", "synthetic")
		if !errors.Is(err, syntheticWriteError) {
			t.Fatalf("record length %d returned %v", len(anonymousCode), err)
		}
	}
}

type failedInternalCSVWriter struct{ err error }

func (writer failedInternalCSVWriter) Write([]byte) (int, error) { return 0, writer.err }

func TestInternalExportShortWriteDoesNotAppendErrorResponse(t *testing.T) {
	response := &shortInternalExportResponse{ResponseRecorder: httptest.NewRecorder()}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	writeInternalExportResponse(response, request, ExportResult{Filename: "draft.csv", ContentType: "text/csv", Content: []byte("csv-body")})
	if response.Code != http.StatusOK || response.Header().Get("X-EduGrade-Score-Source") != "internal-draft" ||
		response.writes != 1 || response.Body.String() != "csv" {
		t.Fatalf("short response headers=%v status=%d writes=%d body=%q", response.Header(), response.Code, response.writes, response.Body.String())
	}
}

type shortInternalExportResponse struct {
	*httptest.ResponseRecorder
	writes int
}

func (response *shortInternalExportResponse) Write(content []byte) (int, error) {
	response.writes++
	return response.ResponseRecorder.Write(content[:min(3, len(content))])
}
