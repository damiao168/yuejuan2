package paper

import (
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

func TestStandardReferenceClassification(t *testing.T) {
	for _, tc := range []struct {
		kind, role string
		want       bool
	}{
		{"import_image", "question_diagram", true},
		{"decoded_page", "reference_solution", true},
		{"question_bank", "question_diagram", true},
		{"", "question_diagram", false},
		{"gold", "reference_solution", false},
		{"import_image", "student_answer", false},
	} {
		item := ReferenceMaterialItem{Role: tc.role, Source: ReferenceMaterialSource{Kind: tc.kind}}
		if got := isStandardReferenceItem(item); got != tc.want {
			t.Errorf("source=%q role=%q: standard=%t, want %t", tc.kind, tc.role, got, tc.want)
		}
	}
	for _, tc := range []struct {
		asset files.FileAsset
		want  bool
	}{
		{files.FileAsset{OwnerType: "import"}, true},
		{files.FileAsset{OwnerType: "generic"}, true},
		{files.FileAsset{OwnerType: "exam"}, true},
		{files.FileAsset{OwnerType: "exam_paper"}, true},
		{files.FileAsset{OwnerType: "exam", SubmissionID: "submission"}, false},
		{files.FileAsset{OwnerType: "generic", StudentID: "student"}, false},
		{files.FileAsset{OwnerType: "answer_segment_crop"}, false},
		{files.FileAsset{OwnerType: "page_registration_correction_preview"}, false},
		{files.FileAsset{OwnerType: "unknown"}, false},
	} {
		if got := isStandardReferenceSourceAsset(tc.asset); got != tc.want {
			t.Errorf("owner=%q submission=%q student=%q: standard=%t, want %t",
				tc.asset.OwnerType, tc.asset.SubmissionID, tc.asset.StudentID, got, tc.want)
		}
	}
}
