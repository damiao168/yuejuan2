package report

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestExportLeavesUnavailableQualityMetricEmptyWithReason(t *testing.T) {
	result, err := buildExportCSV("tenant-a", "exam-a", "teacher-a", OverviewReport{}, nil, nil, GradingQualityReport{
		AIAdoptionRate: Metric{Available: false, Reason: "no_ai_grades"},
		OCRFailureRate: Metric{Available: true, Value: 0, Denominator: 4},
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(strings.NewReader(string(result.Content))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for _, row := range rows[1:] {
		if len(row) >= 3 {
			values[row[1]] = row[2]
		}
	}
	if values["ai_adoption_rate"] != "" || values["ai_adoption_rate_available"] != "false" || values["ai_adoption_rate_reason"] != "no_ai_grades" {
		t.Fatalf("unavailable metric must remain distinguishable from zero: %#v", values)
	}
	if values["ocr_failure_rate"] != "0.00" || values["ocr_failure_rate_available"] != "true" {
		t.Fatalf("available zero metric lost its meaning: %#v", values)
	}
	if values["ai_adoption_rate_numerator"] != "0" || values["ai_adoption_rate_denominator"] != "0" || values["ocr_failure_rate_numerator"] != "0" || values["ocr_failure_rate_denominator"] != "4" {
		t.Fatalf("export lost sample counts: %#v", values)
	}
}

func TestExportWriterSurfacesOutputFailure(t *testing.T) {
	writeErr := errors.New("artifact write failed")
	for _, test := range []struct {
		name    string
		classes []ClassReport
	}{
		{name: "final flush"},
		// 超长班级行会在最终 Flush 之前让 CSV 缓冲区写到底层。
		{name: "write row", classes: []ClassReport{{ClassName: strings.Repeat("A", 16<<10)}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := writeExportCSV(failingExportWriter{writeErr}, "tenant", "exam", "teacher", OverviewReport{}, test.classes, nil, GradingQualityReport{})
			if !errors.Is(err, writeErr) || result.RowCount != 0 {
				t.Fatalf("failed export row count=%d err=%v", result.RowCount, err)
			}
		})
	}
}

type failingExportWriter struct{ err error }

func (w failingExportWriter) Write([]byte) (int, error) { return 0, w.err }

// 通过公开报表和导出方法生成指标，区分人工考试的无样本与已有样本中的真实零值。
func TestMemoryExportQualityAvailabilityMatchesSourceMetrics(t *testing.T) {
	adopted, declined := true, false
	for _, tc := range []struct {
		name        string
		aiScore     *float64
		aiAdopted   *bool
		source      string
		ocrTasks    int
		ocrFailures int
		wantAI      string
		wantOCR     string
	}{
		{name: "manual-without-ai-or-ocr", source: "single_review"},
		{name: "measured-zero", aiScore: floatPointer(4), aiAdopted: &declined, source: "single_review", ocrTasks: 4, wantAI: "0.00", wantOCR: "0.00"},
		{name: "measured-nonzero", aiScore: floatPointer(4), aiAdopted: &adopted, source: "single_review", ocrTasks: 4, ocrFailures: 1, wantAI: "1.00", wantOCR: "0.25"},
		{name: "historic-suggestion-without-adoption-record", aiScore: floatPointer(4), source: "single_review"},
		{name: "rule-is-not-ai", aiScore: floatPointer(4), source: "rule_auto"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewMemoryStore()
			store.AddSubmission(SubmissionSeed{ID: "submission", ExamID: "exam", StudentID: "student", TotalScore: 4, MaxScore: 5})
			store.AddGrade(GradeSeed{SubmissionID: "submission", StudentID: "student", QuestionID: "question", Score: 4, MaxScore: 5, Source: tc.source, AIScore: tc.aiScore, AIAdopted: tc.aiAdopted})
			store.SetQuality(QualitySeed{OCRTaskCount: tc.ocrTasks, OCRFailedCount: tc.ocrFailures})
			quality, err := store.GradingQuality(context.Background(), "tenant", "exam")
			if err != nil {
				t.Fatal(err)
			}
			result, err := store.Export(context.Background(), "tenant", "exam", "actor")
			if err != nil {
				t.Fatal(err)
			}
			rows, err := csv.NewReader(strings.NewReader(string(result.Content))).ReadAll()
			if err != nil {
				t.Fatal(err)
			}
			values := map[string]string{}
			for _, row := range rows[1:] {
				if len(row) == 4 && row[0] == "grading_quality" {
					values[row[1]] = row[2]
				}
			}
			for _, metric := range []struct {
				key  string
				data Metric
				want string
			}{{"ai_adoption_rate", quality.AIAdoptionRate, tc.wantAI}, {"ocr_failure_rate", quality.OCRFailureRate, tc.wantOCR}} {
				if values[metric.key] != metric.want || values[metric.key+"_available"] != fmt.Sprintf("%t", metric.data.Available) || values[metric.key+"_numerator"] != fmt.Sprintf("%d", metric.data.Numerator) || values[metric.key+"_denominator"] != fmt.Sprintf("%d", metric.data.Denominator) || values[metric.key+"_reason"] != metric.data.Reason {
					t.Fatalf("CSV %s diverged from source metric %+v: %#v", metric.key, metric.data, values)
				}
			}
		})
	}
}

func floatPointer(value float64) *float64 { return &value }
