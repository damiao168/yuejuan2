// Package scoreunit 提供与成绩列 NUMERIC(8,2) 一致的百分位计算。
package scoreunit

import "math"

// Cent 是成绩的最小单位，1 表示 0.01 分。
type Cent int64

const maxStoredCent Cent = 99_999_999

// FromStored 将从成绩列读取的分数转换为百分位。拒绝非数值和超过该列精度的事实，不替评分者舍入。
func FromStored(value float64) (Cent, bool) {
	if !(value >= 0 && value <= maxStoredCent.Float64()) {
		return 0, false
	}
	amount := Cent(math.Round(value * 100))
	return amount, amount.Float64() == value
}

// Float64 返回现有 JSON 数字及 DTO 使用的分数。
func (c Cent) Float64() float64 { return float64(c) / 100 }

// CanStore 核对百分位累计值是否在成绩列的取值范围内。
func (c Cent) CanStore() bool { return c >= 0 && c <= maxStoredCent }
