package gradingevidence

import (
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/scoreunit"
)

// RubricIssue 记录量规违反的规则和相关评分点，按量规及分类数组的顺序报告。
type RubricIssue struct {
	Code      string
	PointCode string
}

// Message 为事后核验提供稳定的诊断说明。
func (i RubricIssue) Message() string {
	switch i.Code {
	case "rubric_missing":
		return "rubric points are required when grade references matched or missing points"
	case "rubric_point_not_found":
		return "point " + i.PointCode + " is not present in rubric"
	case "invalid_rubric_point":
		return "rubric contains an empty, duplicated, or invalid point: " + i.PointCode
	case "rubric_point_duplicate":
		return "point " + i.PointCode + " is classified more than once"
	case "invalid_rubric_point_score":
		return "point " + i.PointCode + " must have a non-negative score with at most two decimal places"
	case "rubric_point_score_exceeds_max":
		return "point " + i.PointCode + " exceeds its rubric score"
	case "rubric_coverage_incomplete":
		return "the result does not classify all rubric points"
	case "matched_score_mismatch":
		return "suggested_score does not equal matched_points score total"
	default:
		return "invalid rubric result"
	}
}

// CheckRubric 核对历史诊断和现行结算共享的计分规则。要求全覆盖的协议还必须恰好分类量规中的每个点。
// 未得分项可以记录该项可得的分值；它从不计入建议总分。
// 调用方另用 CheckTotalScore 报告建议总分越界及无效精度。
func CheckRubric(points []paper.RubricPoint, matched, missing []grading.PointResult, suggested float64, requireComplete bool) []RubricIssue {
	// 旧记录可以引用权重为零的评分点。现行协议要求非空量规的每个权重大于零。
	weights, issues := rubricWeights(points, requireComplete)
	hasReferences := len(matched)+len(missing) > 0
	if len(weights) == 0 && (hasReferences || requireComplete) {
		// 缺少可核对的量规时，逐项报告未知点不能提供额外诊断。
		issues = []RubricIssue{{Code: "rubric_missing"}}
	}

	total, validTotal, classificationIssues := checkClassifications(weights, matched, missing, requireComplete, false)
	issues = append(issues, classificationIssues...)
	reported, validReported := scoreunit.FromStored(suggested)
	if validReported && (!validTotal || total != reported) {
		issues = append(issues, RubricIssue{Code: "matched_score_mismatch"})
	}
	return issues
}

func checkClassifications(weights map[string]scoreunit.Cent, matched, missing []grading.PointResult, requireComplete, projectMatched bool) (scoreunit.Cent, bool, []RubricIssue) {
	classified := make(map[string]struct{}, len(weights))
	knownCount := 0
	var issues []RubricIssue
	var total scoreunit.Cent
	validTotal := true
	for groupIndex, group := range [][]grading.PointResult{matched, missing} {
		for _, point := range group {
			weight, known := weights[point.Code]
			if !known && len(weights) > 0 {
				issues = append(issues, RubricIssue{Code: "rubric_point_not_found", PointCode: point.Code})
			}
			if _, duplicate := classified[point.Code]; duplicate {
				issues = append(issues, RubricIssue{Code: "rubric_point_duplicate", PointCode: point.Code})
			} else {
				classified[point.Code] = struct{}{}
				if known {
					knownCount++
				}
			}
			// Panel 的采分权重来自冻结量规。分类通过后才按权重整项赋分。
			if projectMatched && groupIndex == 0 {
				total += weight
				continue
			}
			awarded, valid := scoreunit.FromStored(point.Score)
			if !valid {
				issues = append(issues, RubricIssue{Code: "invalid_rubric_point_score", PointCode: point.Code})
			} else if known && awarded > weight {
				issues = append(issues, RubricIssue{Code: "rubric_point_score_exceeds_max", PointCode: point.Code})
			}
			if groupIndex == 0 {
				total += awarded
				validTotal = validTotal && valid
			}
		}
	}
	if requireComplete && knownCount < len(weights) {
		issues = append(issues, RubricIssue{Code: "rubric_coverage_incomplete"})
	}
	return total, validTotal && total.CanStore(), issues
}

// SumMatchedScores 按数据库最小单位求和，拒绝非法精度或超出数据库可存范围的结果。
func SumMatchedScores(matched []grading.PointResult) (scoreunit.Cent, bool) {
	var total scoreunit.Cent
	for _, point := range matched {
		award, valid := scoreunit.FromStored(point.Score)
		if !valid {
			return 0, false
		}
		total += award
	}
	return total, total.CanStore()
}

// ProjectFullCredit 用冻结量规为已命中项赋分。先核对两组引用和未得分项的分值，再写回。
// 独立调用允许部分分类，正式结算还须通过 CheckRubric 的全覆盖规则。
func ProjectFullCredit(points []paper.RubricPoint, matched, missing []grading.PointResult) (scoreunit.Cent, bool) {
	weights, issues := rubricWeights(points, true)
	if len(weights) == 0 || len(issues) != 0 {
		return 0, false
	}
	total, valid, classificationIssues := checkClassifications(weights, matched, missing, false, true)
	if !valid || len(classificationIssues) != 0 {
		return 0, false
	}
	for index := range matched {
		matched[index].Score = weights[matched[index].Code].Float64()
	}
	return total, true
}

// RubricPointsTotal 计算现行冻结量规的满配分值。空量规及零权重点不能用来评分。
func RubricPointsTotal(points []paper.RubricPoint) (scoreunit.Cent, bool) {
	weights, issues := rubricWeights(points, true)
	if len(weights) == 0 || len(issues) != 0 {
		return 0, false
	}
	var total scoreunit.Cent
	for _, weight := range weights {
		total += weight
	}
	return total, total.CanStore()
}

func rubricWeights(points []paper.RubricPoint, positiveWeights bool) (map[string]scoreunit.Cent, []RubricIssue) {
	weights := make(map[string]scoreunit.Cent, len(points))
	var issues []RubricIssue
	for _, point := range points {
		weight, valid := scoreunit.FromStored(point.Score)
		if _, duplicate := weights[point.ID]; duplicate || strings.TrimSpace(point.ID) == "" || !valid || (positiveWeights && weight == 0) {
			issues = append(issues, RubricIssue{Code: "invalid_rubric_point", PointCode: point.ID})
			continue
		}
		weights[point.ID] = weight
	}
	return weights, issues
}
