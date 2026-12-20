package capture

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/segment"
)

type registrationUploadSlot struct{ kind, key string }

var registeredPageSlot = registrationUploadSlot{kind: "registered_page", key: "page"}

type registrationUploadLayout struct {
	questionBoxes map[string]paper.TemplateRegionBBox
	memberGroups  map[string]string
	groups        map[string]paper.TemplateRegionBBox
}

func readRegistrationUploadLayout(payload map[string]any) (registrationUploadLayout, error) {
	var page paper.TemplatePage
	raw, err := json.Marshal(payload)
	if err != nil || json.Unmarshal(raw, &page) != nil {
		return registrationUploadLayout{}, ErrInvalidInput
	}
	groups, err := paper.ResolveTemplateGradingGroups(page)
	if err != nil {
		return registrationUploadLayout{}, ErrInvalidInput
	}
	layout := registrationUploadLayout{make(map[string]paper.TemplateRegionBBox), make(map[string]string), make(map[string]paper.TemplateRegionBBox)}
	for _, region := range page.QuestionRegions {
		if !db.IsCanonicalUUID(region.QuestionID) {
			return registrationUploadLayout{}, ErrInvalidInput
		}
		if _, exists := layout.questionBoxes[region.QuestionID]; exists {
			return registrationUploadLayout{}, ErrInvalidInput
		}
		layout.questionBoxes[region.QuestionID] = paper.TemplateRegionBBox{X: region.X, Y: region.Y, Width: region.Width, Height: region.Height}
	}
	for _, group := range groups {
		if group.GroupID == "" || strings.TrimSpace(group.GroupID) != group.GroupID || len(group.GroupID) > 128 || len(group.QuestionIDs) < 2 {
			return registrationUploadLayout{}, ErrInvalidInput
		}
		layout.groups[group.GroupID] = group.BBox
		for _, questionID := range group.QuestionIDs {
			if !db.IsCanonicalUUID(questionID) || layout.memberGroups[questionID] != "" {
				return registrationUploadLayout{}, ErrInvalidInput
			}
			layout.memberGroups[questionID] = group.GroupID
		}
	}
	return layout, nil
}

func (layout registrationUploadLayout) permits(slot registrationUploadSlot) bool {
	switch slot.kind {
	case "registered_page":
		return slot == registeredPageSlot
	case "question_crop":
		_, ok := layout.questionBoxes[slot.key]
		return ok
	case "grading_group_crop":
		_, ok := layout.groups[slot.key]
		return ok
	default:
		return false
	}
}

func registrationDirectResult(input RegistrationResultInput) (bool, error) {
	direct := input.RegisteredUploadIntentID != ""
	if direct && (input.RegisteredFileAssetID != "" || !db.IsCanonicalUUID(input.RegisteredUploadIntentID) || !validDecodeUploadDigest(input.RegisteredSHA256)) {
		return false, ErrInvalidInput
	}
	for _, crop := range input.Segments {
		if !direct {
			if registrationCropHasIntent(crop) {
				return false, ErrInvalidInput
			}
			continue
		}
		if crop.FileAssetID != "" || !db.IsCanonicalUUID(crop.UploadIntentID) || !validDecodeUploadDigest(crop.SHA256) {
			return false, ErrInvalidInput
		}
	}
	return direct, nil
}

func registrationCropHasIntent(crop SegmentCropInput) bool {
	group, _ := crop.NormalizedBBox["grading_group"].(map[string]any)
	_, groupIntent := group["upload_intent_id"]
	return crop.UploadIntentID != "" || groupIntent
}

type resolvedRegistrationUpload struct {
	intentID string
	asset    files.FileAsset
}

// resolveRegistrationUploadResult 检查原始意图的槽位后才替换为去重资产。
// 像素框和被冻结的组信息归业务证据所有。持久化副本不得把 upload_intent_id 写入阅卷读取形状。
func resolveRegistrationUploadResult(ctx context.Context, tenantID, examID, runID string, payload map[string]any,
	layout registrationUploadLayout, input RegistrationResultInput, uploads map[registrationUploadSlot]resolvedRegistrationUpload) (RegistrationResultInput, error) {
	if len(uploads) != 1+len(layout.questionBoxes)+len(layout.groups) {
		return RegistrationResultInput{}, ErrConflict
	}
	for slot := range uploads {
		if !layout.permits(slot) {
			return RegistrationResultInput{}, ErrConflict
		}
	}
	registered, err := matchRegistrationReference(uploads, registeredPageSlot, input.RegisteredUploadIntentID, input.RegisteredSHA256)
	if err != nil {
		return RegistrationResultInput{}, err
	}
	resolved := input
	resolved.RegisteredFileAssetID, resolved.RegisteredUploadIntentID = registered.ID, ""
	resolved.Segments = make([]SegmentCropInput, 0, len(input.Segments))
	seen := make(map[string]bool, len(input.Segments))
	for _, crop := range input.Segments {
		if seen[crop.QuestionID] {
			return RegistrationResultInput{}, ErrInvalidInput
		}
		seen[crop.QuestionID] = true
		materialized, err := resolveRegistrationCrop(layout, uploads, crop)
		if err != nil {
			return RegistrationResultInput{}, err
		}
		resolved.Segments = append(resolved.Segments, materialized)
	}
	for questionID := range layout.questionBoxes {
		if !seen[questionID] {
			return RegistrationResultInput{}, ErrInvalidInput
		}
	}
	assets := make(map[string]files.FileAsset, len(uploads))
	for _, upload := range uploads {
		assets[upload.asset.ID] = upload.asset
	}
	getAsset := func(_ context.Context, tenant, id string) (files.FileAsset, error) {
		if asset, ok := assets[id]; ok && tenant == tenantID {
			return asset, nil
		}
		return files.FileAsset{}, ErrNotFound
	}
	if err := validateGradingGroupAssets(ctx, getAsset, tenantID, examID, "answer_segment_crop", runID, payload, resolved.Segments); err != nil {
		return RegistrationResultInput{}, err
	}
	return resolved, nil
}

func resolveRegistrationCrop(layout registrationUploadLayout, uploads map[registrationUploadSlot]resolvedRegistrationUpload, crop SegmentCropInput) (SegmentCropInput, error) {
	box, individual := layout.questionBoxes[crop.QuestionID]
	groupID := layout.memberGroups[crop.QuestionID]
	section := registrationUploadSlot{kind: "question_crop", key: crop.QuestionID}
	if !individual {
		if groupID == "" {
			return SegmentCropInput{}, ErrInvalidInput
		}
		box, section = layout.groups[groupID], registrationUploadSlot{kind: "grading_group_crop", key: groupID}
	}
	if !registrationCropMatchesBox(crop.NormalizedBBox, box) {
		return SegmentCropInput{}, ErrInvalidInput
	}
	asset, err := matchRegistrationReference(uploads, section, crop.UploadIntentID, crop.SHA256)
	if err != nil {
		return SegmentCropInput{}, err
	}
	if groupID != "" {
		group, ok := crop.NormalizedBBox["grading_group"].(map[string]any)
		_, hasLegacyID := group["file_asset_id"]
		if !ok || group["id"] != groupID || hasLegacyID {
			return SegmentCropInput{}, ErrInvalidInput
		}
		groupIntent, _ := group["upload_intent_id"].(string)
		groupDigest, _ := group["sha256"].(string)
		groupAsset, err := matchRegistrationReference(uploads, registrationUploadSlot{kind: "grading_group_crop", key: groupID}, groupIntent, groupDigest)
		if err != nil || (!individual && (crop.UploadIntentID != groupIntent || crop.SHA256 != groupDigest)) {
			return SegmentCropInput{}, ErrConflict
		}
		crop.NormalizedBBox = maps.Clone(crop.NormalizedBBox)
		group = maps.Clone(group)
		delete(group, "upload_intent_id")
		group["file_asset_id"] = groupAsset.ID
		crop.NormalizedBBox["grading_group"] = group
	} else if _, present := crop.NormalizedBBox["grading_group"]; present || segment.AnswerScope(crop.NormalizedBBox) != "question" {
		return SegmentCropInput{}, ErrInvalidInput
	}
	crop.FileAssetID, crop.UploadIntentID = asset.ID, ""
	return crop, nil
}

func registrationCropMatchesBox(bbox map[string]any, box paper.TemplateRegionBBox) bool {
	for key, expected := range map[string]float64{"x": box.X, "y": box.Y, "width": box.Width, "height": box.Height} {
		value, ok := bbox[key].(float64)
		if !ok || math.IsNaN(value) || math.Abs(value-expected) > 1e-6 {
			return false
		}
	}
	return true
}

func matchRegistrationReference(uploads map[registrationUploadSlot]resolvedRegistrationUpload, slot registrationUploadSlot, intentID, digest string) (files.FileAsset, error) {
	upload, exists := uploads[slot]
	if !exists || upload.intentID != intentID || upload.asset.HashSHA256 != digest {
		return files.FileAsset{}, ErrConflict
	}
	return upload.asset, nil
}
