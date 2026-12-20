package subjective

import "testing"

// 全局 API 与受管图像调用共用结算入口，但只有前者没有学校配置主键。
func TestGlobalGradingAPIRequiresTextContext(t *testing.T) {
	output := AdapterOutput{Telemetry: AdapterTelemetry{Adapter: "openai_compatible", Region: "external"}}
	for _, version := range []string{"", gradingAgentSchemaVersion, gradingAgentV2BuilderSchemaVersion} {
		output.SchemaVersion = version
		if !isGlobalGradingAPI(Context{}, output) {
			t.Fatalf("rejected global API protocol %q", version)
		}
		for _, value := range []Context{{InputVersionID: "image"}, {modelConfigID: "managed"}, {Observation: &StudentObservation{}}} {
			if isGlobalGradingAPI(value, output) {
				t.Fatal("managed identity must not be recovered as global")
			}
		}
	}
	output.SchemaVersion = ImageProtocolVersion
	if isGlobalGradingAPI(Context{}, output) {
		t.Fatal("unbound image output must not become global")
	}
	output.SchemaVersion = gradingAgentSchemaVersion
	output.Telemetry.Region = "managed"
	if isGlobalGradingAPI(Context{}, output) {
		t.Fatal("managed region must not become global")
	}
}
