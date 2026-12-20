package subjective

import (
	"encoding/json"
	"reflect"
	"slices"

	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/gradingevidence"
)

// VerifyHistoricalImageGrade 用原运行冻结的观察、量规和模型计划核对已存建议分。
// 不调用模型、不读取当前裁图；多评的展示采分点来自某一角色，汇总分按冻结计划独立复算。
func VerifyHistoricalImageGrade(value Context, stored Grade) error {
	if stored.Status != "succeeded" || stored.AdapterRequestID == "" ||
		stored.AnswerSegmentID != value.SegmentID || stored.QuestionID != value.Question.ID ||
		stored.RubricVersion != value.Rubric.Version || stored.MaxScore != value.Question.Score ||
		value.Observation == nil || value.Observation.ModelBinding == "" {
		return ErrInvalidModelOutput
	}
	raw, err := json.Marshal(stored.RawOutput)
	if err != nil {
		return err
	}
	var saved struct {
		SchemaVersion        string                   `json:"schema_version"`
		InputVersionID       string                   `json:"input_version_id"`
		AssessmentSnapshotID string                   `json:"assessment_snapshot_id"`
		Observation          *StudentObservation      `json:"observation"`
		Judgments            []ImageCriterionJudgment `json:"judgments"`
		Panel                *ImagePanelExecution     `json:"panel_execution"`
	}
	if json.Unmarshal(raw, &saved) != nil || saved.SchemaVersion != ImageProtocolVersion ||
		value.InputVersionID == "" || saved.InputVersionID != value.InputVersionID ||
		value.AssessmentSnapshot.ID == "" || saved.AssessmentSnapshotID != value.AssessmentSnapshot.ID ||
		!reflect.DeepEqual(saved.Observation, value.Observation) {
		return ErrInvalidModelOutput
	}
	if err := ValidateStudentObservation(*value.Observation, value.InputVersionID, value.CropSHA256,
		[]ObservationMember{{QuestionID: value.Question.ID}}); err != nil {
		return err
	}
	replayed := AdapterOutput{
		SchemaVersion: ImageProtocolVersion, RequestID: stored.AdapterRequestID,
		ModelVersion: stored.ModelVersion, PromptVersion: stored.PromptVersion,
		Observation: value.Observation, ImageJudgments: saved.Judgments, PanelExecution: saved.Panel,
	}
	if saved.Panel != nil {
		policy := ModelPolicy{ModelVersion: stored.ModelVersion, PromptVersion: stored.PromptVersion}
		if err := replayHistoricalPanel(value, policy, &replayed); err != nil {
			return err
		}
	} else {
		if value.AIPlan != nil || !supportedImageComparisonPrompt(stored.PromptVersion) {
			return ErrInvalidModelOutput
		}
		if err := projectImageJudgments(&replayed, AdapterInput{SegmentID: value.SegmentID, Question: value.Question,
			Rubric: value.Rubric, CropSHA256: value.CropSHA256, Observation: value.Observation}); err != nil {
			return err
		}
	}
	want := imageGradeFacts{stored.SuggestedScore, stored.MatchedPoints, stored.MissingPoints, stored.Evidence}
	if !want.matches(replayed) || !equalImageGradeList(saved.Judgments, replayed.ImageJudgments) ||
		gradingevidence.CheckTotalScore(stored.SuggestedScore, stored.MaxScore) != "" {
		return ErrInvalidModelOutput
	}
	return nil
}

type imageGradeFacts struct {
	score            float64
	matched, missing []grading.PointResult
	evidence         []grading.Evidence
}

func (f imageGradeFacts) matches(output AdapterOutput) bool {
	return f.score == output.SuggestedScore && equalImageGradeList(f.matched, output.MatchedPoints) &&
		equalImageGradeList(f.missing, output.MissingPoints) && equalImageGradeList(f.evidence, output.Evidence)
}

func equalImageGradeList[T any](stored, replayed []T) bool {
	// 数据库默认 [] 与 Go 生成的 nil 都表示没有评分点或证据。
	return slices.EqualFunc(stored, replayed, func(a, b T) bool { return reflect.DeepEqual(a, b) })
}

func replayHistoricalPanel(value Context, policy ModelPolicy, output *AdapterOutput) error {
	panel := output.PanelExecution
	decision, raw, final := panel.Decision, panel.RawScore, panel.FinalScore
	roleFacts := make(map[string]imageGradeFacts, len(panel.RoleResults))
	for _, role := range panel.RoleResults {
		if role.Status != "succeeded" {
			continue
		}
		// 复算会重建角色采分；先核对已保存的角色证据，避免复算覆盖篡改。
		if role.Output == nil || !reflect.DeepEqual(role.Output.Observation, value.Observation) ||
			ValidateOutput(*role.Output, value) != nil {
			return ErrInvalidModelOutput
		}
		detail := role.Output
		roleFacts[role.Role] = imageGradeFacts{detail.SuggestedScore, detail.MatchedPoints, detail.MissingPoints, detail.Evidence}
	}
	if err := settleImagePanelOutput(value, policy, output); err != nil {
		return err
	}
	for _, role := range panel.RoleResults {
		if facts, ok := roleFacts[role.Role]; ok && !facts.matches(*role.Output) {
			return ErrInvalidModelOutput
		}
	}
	if panel.Decision != decision || !reflect.DeepEqual(panel.RawScore, raw) || !reflect.DeepEqual(panel.FinalScore, final) {
		return ErrInvalidModelOutput
	}
	return nil
}
