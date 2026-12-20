package subjective

import "testing"

func TestPostgresGlobalGradingAPIFactAndReplay(t *testing.T) {
	_, db, tenantID := imageSettlementPostgresDB(t)
	store, runtime, actor, prepared, input := seedRemediationCompletion(t, db, tenantID)
	output := input.Output
	output.Mock, output.SchemaVersion, output.CapabilityProfile = false, gradingAgentSchemaVersion, "text-suggestion"
	output.DeliveryMode, output.StudentFeedback, output.TeacherNote = "teacher_suggestion", "合成反馈", "合成说明"
	output.Telemetry = AdapterTelemetry{Adapter: "openai_compatible", Provider: "openai_compatible", Deployment: "api-deployment", Region: "external", Attempts: 1, Usage: ModelTokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}}
	input.Output = output
	service := NewWorkerCompletionService(store, runtime)
	settled, err := service.Complete(t.Context(), tenantID, actor, prepared, input, output)
	if err != nil || settled.Run.Status != RunSucceeded || settled.Grade.ID == "" {
		t.Fatalf("global settlement: status=%s err=%v", settled.Run.Status, err)
	}
	reply, replayed, err := service.Replay(t.Context(), tenantID, actor, prepared.Run.ID, input)
	if err != nil || !replayed || reply.Grade.ID != settled.Grade.ID {
		t.Fatalf("replay: %v %v", replayed, err)
	}
	var n int
	if err := db.QueryRowContext(t.Context(), `
SELECT count(*) FROM model_call_fact f JOIN model_usage_event u ON u.tenant_id=f.tenant_id AND u.request_id=f.request_id
WHERE f.tenant_id=$1::uuid AND f.request_id=$2 AND f.adapter_type='openai_compatible' AND f.deployment_key='api-deployment'
 AND f.route_mode='cloud_suggestion' AND f.managed_model_api_config_id IS NULL
 AND f.status='succeeded' AND u.feature='subjective_grading' AND u.total_tokens=15`, tenantID, prepared.Run.RequestID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("global settlement fact and usage: count=%d err=%v", n, err)
	}
}
