package subjective

import "context"

// ReferenceMaterialCapability 拒绝把原本仅允许在本地处理的参考图发送到外部模型。
// 历史许可与结果仍可查询，新请求在分发前返回人工处理提示。
func (*HTTPAdapterV2) ReferenceMaterialCapability(context.Context) (string, error) {
	return "", &GradingAgentError{Code: "reference_material_capability_unavailable"}
}
