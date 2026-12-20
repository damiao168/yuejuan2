package gradingevidence

import (
	"math"

	"edugrade-enterprise/services/api-gateway/internal/scoreunit"
)

// ScoreIssue 表示总分边界核验失败，空值表示分数在有效范围内。
type ScoreIssue string

const (
	InvalidMaxScore ScoreIssue = "invalid_max_score"
	InvalidScore    ScoreIssue = "invalid_suggested_score"
	NegativeScore   ScoreIssue = "negative_suggested_score"
	ScoreExceedsMax ScoreIssue = "score_exceeds_max"
)

// CheckTotalScore 核对可按百分位存储的题目满分和建议总分，并要求总分在闭区间内。
// 先排除非有限值，避免 NaN 让上下界比较同时返回假。
func CheckTotalScore(score, maxScore float64) ScoreIssue {
	maximum, validMax := scoreunit.FromStored(maxScore)
	awarded, validScore := scoreunit.FromStored(score)
	switch {
	case !validMax:
		return InvalidMaxScore
	case math.IsNaN(score) || math.IsInf(score, 0):
		return InvalidScore
	case score < 0:
		return NegativeScore
	case !validScore:
		// 兼容诊断优先报告越界，避免把同时超出精度的超分分值改报为单纯精度问题。
		if score > maxScore {
			return ScoreExceedsMax
		}
		return InvalidScore
	case awarded > maximum:
		return ScoreExceedsMax
	default:
		return ""
	}
}

// SameStoredScore 核对协议声明的两个分数是否都能按百分位存储且精确相等。
func SameStoredScore(left, right float64) bool {
	leftCent, validLeft := scoreunit.FromStored(left)
	rightCent, validRight := scoreunit.FromStored(right)
	return validLeft && validRight && leftCent == rightCent
}

// Message 提供证据诊断使用的总分错误说明。
func (i ScoreIssue) Message() string {
	switch i {
	case InvalidMaxScore:
		return "max_score must be a non-negative score with at most two decimal places"
	case InvalidScore:
		return "suggested_score must be a finite score with at most two decimal places"
	case NegativeScore:
		return "suggested_score must be non-negative"
	case ScoreExceedsMax:
		return "suggested_score exceeds max_score"
	default:
		return ""
	}
}
