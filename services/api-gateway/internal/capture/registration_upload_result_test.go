package capture

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/segment"
)

func TestResolveRegistrationDirectUploadReferences(t *testing.T) {
	const ordinary = "10000000-0000-4000-8000-000000000001"
	const child = "10000000-0000-4000-8000-000000000002"
	const shared = "10000000-0000-4000-8000-000000000003"
	const registeredID = "20000000-0000-4000-8000-000000000001"
	const ordinaryID = "20000000-0000-4000-8000-000000000002"
	const childID = "20000000-0000-4000-8000-000000000003"
	const groupIntentID = "20000000-0000-4000-8000-000000000004"
	groupBox := paper.TemplateRegionBBox{X: .4, Y: .4, Width: .5, Height: .4}
	regions := []paper.LayoutRegion{{QuestionID: ordinary, X: .1, Y: .1, Width: .2, Height: .2},
		{QuestionID: child, X: .5, Y: .6, Width: .2, Height: .1}}
	groups := []paper.TemplateGradingGroup{{GroupID: "shared", QuestionIDs: []string{child, shared}, BBox: groupBox}}
	payload := map[string]any{"question_regions": regions, "grading_groups": groups}
	layout, err := readRegistrationUploadLayout(payload)
	if err != nil {
		t.Fatal(err)
	}
	if layout.permits(registrationUploadSlot{kind: "question_crop", key: shared}) || !layout.permits(registrationUploadSlot{kind: "grading_group_crop", key: "shared"}) {
		t.Fatal("a group-only member has no individual output slot")
	}
	registeredHash, otherHash := strings.Repeat("a", 64), strings.Repeat("b", 64)
	newAsset := func(intent, asset, owner, sha string) resolvedRegistrationUpload {
		return resolvedRegistrationUpload{intentID: intent, asset: files.FileAsset{ID: asset, ExamID: "exam", OwnerType: owner, OwnerID: "run", ContentType: "image/png", SizeBytes: 10, HashSHA256: sha}}
	}
	uploads := map[registrationUploadSlot]resolvedRegistrationUpload{
		registeredPageSlot:                          newAsset(registeredID, "registered-asset", "page_registration_output", registeredHash),
		{kind: "question_crop", key: ordinary}:      newAsset(ordinaryID, "deduplicated-asset", "answer_segment_crop", otherHash),
		{kind: "question_crop", key: child}:         newAsset(childID, "child-asset", "answer_segment_crop", otherHash),
		{kind: "grading_group_crop", key: "shared"}: newAsset(groupIntentID, "deduplicated-asset", "answer_segment_crop", otherHash),
	}
	makeResult := func() RegistrationResultInput {
		group := map[string]any{"id": "shared", "question_ids": []string{child, shared}, "sha256": otherHash,
			"upload_intent_id": groupIntentID, "normalized_bbox": map[string]float64{"x": .4, "y": .4, "width": .5, "height": .4},
			"pixel_bbox": map[string]float64{"x": 40, "y": 40, "width": 50, "height": 40}}
		return RegistrationResultInput{RegisteredUploadIntentID: registeredID, RegisteredSHA256: registeredHash, Segments: []SegmentCropInput{
			{QuestionID: ordinary, UploadIntentID: ordinaryID, SHA256: otherHash, NormalizedBBox: map[string]any{"x": .1, "y": .1, "width": .2, "height": .2}},
			{QuestionID: child, UploadIntentID: childID, SHA256: otherHash, NormalizedBBox: map[string]any{"x": .5, "y": .6, "width": .2, "height": .1, "grading_group": maps.Clone(group)}},
			{QuestionID: shared, UploadIntentID: groupIntentID, SHA256: otherHash, NormalizedBBox: map[string]any{"x": .4, "y": .4, "width": .5, "height": .4, "grading_group": maps.Clone(group), "answer_scope": "grading_group"}},
		}}
	}
	input := makeResult()
	if direct, err := registrationDirectResult(input); err != nil || !direct {
		t.Fatalf("valid direct request: %v %v", direct, err)
	}
	fingerprintBefore, err := json.Marshal(registrationCompleteInput(input).Result)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := resolveRegistrationUploadResult(t.Context(), "tenant", "exam", "run", payload, layout, input, uploads)
	if err != nil || resolved.RegisteredFileAssetID != "registered-asset" || resolved.RegisteredUploadIntentID != "" || len(resolved.Segments) != 3 {
		t.Fatalf("resolve direct result: %+v %v", resolved, err)
	}
	if resolved.Segments[0].FileAssetID != "deduplicated-asset" || resolved.Segments[1].FileAssetID != "child-asset" || resolved.Segments[2].FileAssetID != "deduplicated-asset" {
		t.Fatalf("incorrect slot projection: %+v", resolved.Segments)
	}
	for _, crop := range resolved.Segments[1:] {
		group, err := segment.ParseGradingGroupCrop(crop.NormalizedBBox, crop.QuestionID)
		if err != nil || group == nil || group.FileAssetID != "deduplicated-asset" || crop.NormalizedBBox["grading_group"].(map[string]any)["upload_intent_id"] != nil {
			t.Fatalf("crop %s does not retain a readable shared group: %+v %v", crop.QuestionID, group, err)
		}
	}
	fingerprintAfter, err := json.Marshal(registrationCompleteInput(input).Result)
	if err != nil || string(fingerprintBefore) != string(fingerprintAfter) {
		t.Fatal("asset rewrite changed the original result receipt")
	}
	for _, scenario := range []struct {
		name   string
		change func(*RegistrationResultInput)
	}{
		{"same digest cannot cross slots", func(in *RegistrationResultInput) { in.Segments[0].UploadIntentID = groupIntentID }},
		{"nested group must use its own slot", func(in *RegistrationResultInput) {
			in.Segments[1].NormalizedBBox["grading_group"].(map[string]any)["upload_intent_id"] = ordinaryID
		}},
		{"group member required", func(in *RegistrationResultInput) { in.Segments = in.Segments[:2] }},
		{"frozen geometry required", func(in *RegistrationResultInput) { in.Segments[0].NormalizedBBox["width"] = .4 }},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			changed := makeResult()
			scenario.change(&changed)
			if _, err := resolveRegistrationUploadResult(t.Context(), "tenant", "exam", "run", payload, layout, changed, uploads); err == nil {
				t.Fatal("invalid output reference was accepted")
			}
		})
	}
}

func TestRegistrationUploadModeKeepsLegacyReceiptFields(t *testing.T) {
	legacy := RegistrationResultInput{RegisteredFileAssetID: "legacy-page", Segments: []SegmentCropInput{{FileAssetID: "legacy-crop"}}}
	if direct, err := registrationDirectResult(legacy); direct || err != nil {
		t.Fatalf("legacy result changed modes: %v %v", direct, err)
	}
	serialized, err := json.Marshal(registrationCompleteInput(legacy).Result)
	if err != nil || strings.Contains(string(serialized), "upload_intent_id") || !strings.Contains(string(serialized), `"registered_file_asset_id":"legacy-page"`) ||
		!strings.Contains(string(serialized), `"file_asset_id":"legacy-crop"`) {
		t.Fatalf("legacy result fingerprint shape changed: %s %v", serialized, err)
	}
	legacy.Segments[0].UploadIntentID = "20000000-0000-4000-8000-000000000003"
	if _, err := registrationDirectResult(legacy); err == nil {
		t.Fatal("legacy result may not contain a direct crop reference")
	}
}
