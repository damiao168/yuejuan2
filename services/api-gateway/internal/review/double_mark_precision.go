package review

import (
	"math"

	"edugrade-enterprise/services/api-gateway/internal/scoreunit"
)

func doubleMarkScoreDifference(first, second float64) float64 {
	firstCent, firstOK := scoreunit.FromStored(first)
	secondCent, secondOK := scoreunit.FromStored(second)
	if !firstOK || !secondOK {
		// 内存提交可以接受超过两位小数的分数，沿用原有计算，保留其精度。
		return math.Abs(first - second)
	}
	// 正式分数和阈值都按 NUMERIC(8,2) 保存。以百分位求差，避免相等时误判为超出阈值。
	return (max(firstCent, secondCent) - min(firstCent, secondCent)).Float64()
}
