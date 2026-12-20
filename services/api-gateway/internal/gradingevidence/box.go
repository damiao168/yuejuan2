package gradingevidence

import "math"

// BoxWithin 检查 [x,y,width,height] 表示的两个同坐标系矩形。
// 正宽高和有限的端点是将矩形用作定位证据的前提。
func BoxWithin(inner, outer []float64) bool {
	if !validBox(inner) || !validBox(outer) {
		return false
	}
	return inner[0] >= outer[0] && inner[1] >= outer[1] &&
		inner[0]+inner[2] <= outer[0]+outer[2] && inner[1]+inner[3] <= outer[1]+outer[3]
}

// ValidNormalizedCropBox 检查相对裁剪区域归一化的图像证据框。
// 边缘容差仅覆盖识别坐标分别舍入到六位小数时的误差。
func ValidNormalizedCropBox(box []float64) bool {
	if !validBox(box) || box[0] < 0 || box[1] < 0 || box[0] >= 1 || box[1] >= 1 {
		return false
	}
	const roundedEdgeLimit = 1.000001
	return box[0]+box[2] <= roundedEdgeLimit && box[1]+box[3] <= roundedEdgeLimit
}

func validBox(box []float64) bool {
	if len(box) != 4 || !(box[2] > 0 && box[3] > 0) {
		return false
	}
	for _, value := range box {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return !math.IsInf(box[0]+box[2], 0) && !math.IsInf(box[1]+box[3], 0)
}
