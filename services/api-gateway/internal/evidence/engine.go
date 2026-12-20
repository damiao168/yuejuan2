package evidence

import (
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/gradingevidence"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
)

type Engine struct {
	MinOCRConfidence float64
}

func NewEngine() *Engine {
	return &Engine{MinOCRConfidence: 0.8}
}

// Verify 验证 AI 结果是否能被来源事实支持，不直接改成绩。
// 按分数、OCR、评分点和答卷证据的顺序收集诊断；失败或低置信度只要求人工复核。
func (e *Engine) Verify(ctx Context) VerificationResult {
	result := VerificationResult{
		Passed:         true,
		Failed:         []Issue{},
		Warnings:       []Issue{},
		CorrectedFlags: []string{},
	}
	if issue := gradingevidence.CheckTotalScore(ctx.Grade.SuggestedScore, ctx.Grade.MaxScore); issue != "" {
		result.fail(string(issue), issue.Message())
	}
	imageGrade := isImageGrade(ctx)
	missingTextSource := ctx.textGradeV1 && !ctx.textBound
	if !imageGrade && !missingTextSource && len(ctx.Grade.Evidence) == 0 &&
		(!ctx.textGradeV1 || len(ctx.Grade.MatchedPoints) > 0 || ctx.Grade.SuggestedScore != 0) {
		result.fail("empty_evidence", "ai_grade evidence is empty")
	}
	if !imageGrade && !missingTextSource && ctx.OCRConfidence != nil && *ctx.OCRConfidence < e.MinOCRConfidence {
		result.warn("low_ocr_confidence", "answer OCR confidence is below evidence verification threshold")
		result.CorrectedFlags = appendFlag(result.CorrectedFlags, "low_ocr_confidence")
		result.NeedsHumanReview = true
	}
	if imageGrade {
		verifyFrozenImage(ctx, &result)
	} else if missingTextSource {
		result.fail("text_evidence_source_unavailable", "the original answer and rubric for this text grade could not be verified")
	} else {
		verifyRubricReferences(ctx, &result)
		previousFailures := len(result.Failed)
		verifyAnswerEvidence(ctx, &result)
		if ctx.textGradeV1 && len(result.Failed) == previousFailures &&
			subjective.ValidateTextEvidence(ctx.Grade.MatchedPoints, ctx.Grade.Evidence, ctx.AnswerText) != nil {
			result.fail("text_evidence_links_invalid", "graded points do not link to their original text evidence")
		}
	}
	if len(result.Failed) > 0 {
		result.Passed = false
		result.NeedsHumanReview = true
		result.CorrectedFlags = appendFlag(result.CorrectedFlags, "evidence_verification_failed")
	}
	if ctx.Grade.NeedsHumanReview {
		result.NeedsHumanReview = true
	}
	return result
}

func isImageGrade(ctx Context) bool {
	if ctx.imageGrade {
		return true
	}
	for _, item := range ctx.Grade.Evidence {
		if strings.HasPrefix(item.Location, "student_image:") {
			return true
		}
	}
	return false
}

func verifyFrozenImage(ctx Context, result *VerificationResult) {
	for _, item := range ctx.Grade.Evidence {
		if !gradingevidence.ValidNormalizedCropBox(item.BBox) {
			result.fail("image_evidence_bbox_invalid", "image evidence must have a positive box within the original crop")
		}
	}
	if ctx.frozenImage == nil {
		result.fail("image_evidence_source_unavailable", "the frozen image source could not be verified")
		return
	}
	if err := subjective.VerifyHistoricalImageGrade(ctx.frozenImage.context, ctx.frozenImage.grade); err != nil {
		result.fail("image_evidence_replay_mismatch", "the stored image grade does not reproduce from the frozen evidence")
	}
}

func verifyRubricReferences(ctx Context, result *VerificationResult) {
	// 只有已知的文本协议要求全覆盖，旧客观题及没有协议标记的记录保留原适用范围。
	for _, issue := range gradingevidence.CheckRubric(ctx.Rubric.Points, ctx.Grade.MatchedPoints, ctx.Grade.MissingPoints, ctx.Grade.SuggestedScore, ctx.textGradeV1) {
		result.fail(issue.Code, issue.Message())
	}
}

func verifyAnswerEvidence(ctx Context, result *VerificationResult) {
	// 诊断与入库前校验使用同一引文规则，尤其不能因一个字碰巧命中就把证据标为可靠。
	answerText := gradingevidence.NormalizeText(ctx.AnswerText)
	for _, evidence := range ctx.Grade.Evidence {
		if strings.TrimSpace(evidence.AnswerText) == "" {
			result.fail("empty_evidence_text", "evidence answer_text is empty")
		} else {
			switch gradingevidence.CheckTextQuote(answerText, gradingevidence.NormalizeText(evidence.AnswerText)) {
			case gradingevidence.TextNotFound:
				result.fail(string(gradingevidence.TextNotFound), "evidence answer_text is not found in answer segment text")
			case gradingevidence.TextTooShort:
				result.fail(string(gradingevidence.TextTooShort), "evidence answer_text is too short to identify support in the answer")
			}
		}
		if !ctx.textGradeV1 && len(evidence.BBox) > 0 && !gradingevidence.BoxWithin(evidence.BBox, ctx.AnswerSegmentBBox) {
			result.fail("evidence_bbox_out_of_segment", "evidence bbox is outside answer segment bbox")
		}
	}
}

func (r *VerificationResult) fail(code string, message string) {
	r.Failed = append(r.Failed, Issue{Code: code, Message: message})
}

func (r *VerificationResult) warn(code string, message string) {
	r.Warnings = append(r.Warnings, Issue{Code: code, Message: message})
}

func appendFlag(flags []string, flag string) []string {
	for _, existing := range flags {
		if existing == flag {
			return flags
		}
	}
	return append(flags, flag)
}
