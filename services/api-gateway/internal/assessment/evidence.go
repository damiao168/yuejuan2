package assessment

import (
	"encoding/json"
	"fmt"
	"math"
	"time"
)

type BoundingBox struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type CreateScoringEvidenceInput struct {
	SubmissionID           string         `json:"submission_id"`
	QuestionID             string         `json:"question_id"`
	ExamQuestionSnapshotID string         `json:"exam_question_snapshot_id"`
	EvidenceType           EvidenceType   `json:"evidence_type"`
	SourceArtifactID       string         `json:"source_artifact_id"`
	RubricCriterionKey     string         `json:"rubric_criterion_key,omitempty"`
	Payload                map[string]any `json:"payload"`
	BoundingBox            *BoundingBox   `json:"bbox,omitempty"`
	// Quality 取值为 0 到 1；nil 表示未提供质量数据，不应当作满质量。
	Quality *float64 `json:"quality,omitempty"`
}

type ScoringEvidence struct {
	ID                     string         `json:"id"`
	TenantID               string         `json:"tenant_id"`
	SubmissionID           string         `json:"submission_id"`
	QuestionID             string         `json:"question_id"`
	ExamQuestionSnapshotID string         `json:"exam_question_snapshot_id"`
	EvidenceType           EvidenceType   `json:"evidence_type"`
	SourceArtifactID       string         `json:"source_artifact_id"`
	RubricCriterionKey     string         `json:"rubric_criterion_key,omitempty"`
	Payload                map[string]any `json:"payload"`
	BoundingBox            *BoundingBox   `json:"bbox,omitempty"`
	Quality                *float64       `json:"quality,omitempty"`
	CreatedAt              time.Time      `json:"created_at"`
}

func ValidateScoringEvidence(input CreateScoringEvidenceInput) error {
	if input.SubmissionID == "" || input.QuestionID == "" || input.ExamQuestionSnapshotID == "" ||
		input.SourceArtifactID == "" || !input.EvidenceType.Valid() {
		return ErrInvalidInput
	}
	if input.Quality != nil && !(*input.Quality >= 0 && *input.Quality <= 1) {
		return ErrInvalidInput
	}
	// Go 调用方可传入非有限坐标。必须在写入前拒绝，数据库允许省略坐标。
	if box := input.BoundingBox; box != nil &&
		(!finiteEvidenceNumber(box.X) || !finiteEvidenceNumber(box.Y) || !finiteEvidenceNumber(box.Width) || !finiteEvidenceNumber(box.Height) ||
			box.X < 0 || box.Y < 0 || box.Width <= 0 || box.Height <= 0) {
		return ErrInvalidInput
	}
	return nil
}

func finiteEvidenceNumber(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func prepareScoringEvidencePayload(value map[string]any) ([]byte, map[string]any, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: encode scoring evidence payload: %w", ErrInvalidInput, err)
	}
	// JSON 可包含超出 float64 范围的数字。写入前按读取时的规则解码，避免落库后才发现无法回读。
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, fmt.Errorf("%w: decode scoring evidence payload: %w", ErrInvalidInput, err)
	}
	return raw, payload, nil
}
