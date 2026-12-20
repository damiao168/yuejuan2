package submission

import (
	"strings"
	"testing"
)

type qualityJSONScanner map[int]string

func (r qualityJSONScanner) Scan(dest ...any) error {
	for column, value := range r {
		*dest[column].(*[]byte) = []byte(value)
	}
	return nil
}

func TestSubmissionPostgresRejectsInvalidQualityJSON(t *testing.T) {
	if err := scanSubmission(qualityJSONScanner{10: `{"code":"missing_page"}`}, &Submission{}); err == nil ||
		!strings.Contains(err.Error(), "submission quality issues") {
		t.Fatalf("invalid quality issues returned as a clean submission: %v", err)
	}
	if err := scanSubmissionSummary(qualityJSONScanner{10: `[]`, 14: `[]`}, &Submission{}); err == nil ||
		!strings.Contains(err.Error(), "submission summary") {
		t.Fatalf("invalid summary returned as a valid submission: %v", err)
	}
	var item Submission
	if err := scanSubmissionSummary(qualityJSONScanner{10: `null`, 14: `{"segment_count":2}`}, &item); err != nil ||
		item.QualityIssues != nil || item.Summary["segment_count"] != float64(2) {
		t.Fatalf("legacy null quality issues or valid summary changed: %+v %v", item, err)
	}
}

func TestSubmissionPagePostgresRejectsInvalidQualityJSON(t *testing.T) {
	for _, tt := range []struct {
		raw   qualityJSONScanner
		field string
	}{
		{qualityJSONScanner{9: `[]`, 10: `[]`}, "page quality override"},
		{qualityJSONScanner{9: `{}`, 10: `[{"code":42}]`}, "page quality issues"},
	} {
		if err := scanPage(tt.raw, &SubmissionPage{}); err == nil || !strings.Contains(err.Error(), tt.field) {
			t.Errorf("%s was ignored: %v", tt.field, err)
		}
	}
	var page SubmissionPage
	if err := scanPage(qualityJSONScanner{9: `null`, 10: `null`}, &page); err != nil ||
		page.QualityOverride == nil || len(page.QualityOverride) != 0 || page.QualityIssues != nil {
		t.Fatalf("legacy empty quality data changed: %+v %v", page, err)
	}
}
