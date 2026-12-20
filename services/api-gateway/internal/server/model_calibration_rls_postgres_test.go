package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/gradingevaluation"
	"edugrade-enterprise/services/api-gateway/internal/modelcalibration"
)

func TestModelCalibrationTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "grader"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	demo := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")
	grader := e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!")

	const calibrations = "/api/v1/model-calibrations"
	const candidates = "/api/v1/model-score-candidates"
	axis := modelcalibration.Axis{ModelReference: "synthetic-model", PromptVersion: "p1", RubricVersion: "r1",
		Subject: "mathematics", Archetype: "short_constructed", SliceKey: "all"}
	type fixture struct{ tenantID, calibrationID, evidenceID string }
	// 两个租户用相同版本轴和键写入。通过实际受限路由创建评测运行与对齐观察，避免跳过来源触发器。
	create := func(token string) fixture {
		t.Helper()
		run := gradingevaluation.CreateRunInput{Key: "synthetic-run", DisplayName: "Synthetic calibration source",
			ModelReference: axis.ModelReference, PromptVersion: axis.PromptVersion, RubricVersion: axis.RubricVersion,
			DatasetReference: "synthetic-fixture", DatasetSHA256: strings.Repeat("a", 64)}
		created := e2ePostJSON(t, router, http.MethodPost, "/api/v1/grading-evaluations", token, story056JSON(t, run), http.StatusCreated)
		runID := e2eString(t, created["evaluation_run"].(map[string]any), "id")
		runPath := "/api/v1/grading-evaluations/" + runID
		observation := gradingevaluation.AddObservationInput{ResponseKey: "aligned-answer",
			ResponseFingerprint: strings.Repeat("b", 64), ReferenceKind: gradingevaluation.ReferenceGold,
			Subject: axis.Subject, Archetype: axis.Archetype, OCRQuality: "high", AnswerLength: "short", RubricComplexity: "low",
			ReferenceScore: 2, ModelScore: 2, MaxScore: 4}
		e2eExpectStatus(t, router, http.MethodPost, runPath+"/observations", token, story056JSON(t, observation), http.StatusCreated)
		e2eExpectStatus(t, router, http.MethodPost, runPath+"/complete", token, "", http.StatusOK)
		input := modelcalibration.CreateInput{Key: "synthetic-calibration", EvaluationRunID: runID, Axis: axis, Method: modelcalibration.MethodIsotonic}
		calibration := e2ePostJSON(t, router, http.MethodPost, calibrations, token, story056JSON(t, input), http.StatusCreated)["calibration"].(map[string]any)
		id := e2eString(t, calibration, "id")
		evidence := e2ePostJSON(t, router, http.MethodPost, calibrations+"/"+id+"/evidence", token,
			`{"response_key":"aligned-answer","raw_confidence":0.75}`, http.StatusCreated)["evidence"].(map[string]any)
		if evidence["correct"] != true || evidence["severe_error"] != false || evidence["evaluation_run_id"] != runID {
			t.Fatalf("calibration did not derive the aligned observation: %#v", evidence)
		}
		return fixture{tenantID: e2eString(t, calibration, "tenant_id"), calibrationID: id, evidenceID: e2eString(t, evidence, "id")}
	}
	own, other := create(demo), create(platform)
	path := calibrations + "/" + own.calibrationID
	e2eExpectStatus(t, router, http.MethodGet, path, grader, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, path, platform, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodGet, path+"/evidence", platform, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPost, path+"/approve", platform, "", http.StatusNotFound)
	// 平台管理员显式选择学校时，中间件把授权后的目标租户写入连接上下文。
	switched := e2eGetJSON(t, router, path+"?tenant_id="+own.tenantID, platform, http.StatusOK)["calibration"].(map[string]any)
	if switched["id"] != own.calibrationID || switched["tenant_id"] != own.tenantID {
		t.Fatalf("explicit platform scope did not select the target calibration: %#v", switched)
	}
	e2eExpectStatus(t, router, http.MethodGet, path+"?tenant_id="+other.tenantID, demo, "", http.StatusForbidden)
	e2eExpectStatus(t, router, http.MethodGet, path, platform, "", http.StatusNotFound)
	evidence := e2eGetJSON(t, router, path+"/evidence", demo, http.StatusOK)["evidence"].([]any)
	if len(evidence) != 1 || evidence[0].(map[string]any)["id"] != own.evidenceID {
		t.Fatalf("same-tenant evidence was not retained: %#v", evidence)
	}
	e2eExpectStatus(t, router, http.MethodPost, path+"/complete", demo, "", http.StatusOK)
	approved := e2ePostJSON(t, router, http.MethodPost, path+"/approve", demo, "", http.StatusOK)["calibration"].(map[string]any)
	if approved["status"] != string(modelcalibration.StatusApproved) || approved["calibration_n"] != float64(1) ||
		len(e2eString(t, approved, "artifact_sha256")) != 64 {
		t.Fatalf("approval did not retain the frozen calibration artifact: %#v", approved)
	}

	body := story056JSON(t, modelcalibration.RecordCandidateInput{CandidateKey: "synthetic-candidate", Axis: axis, RawConfidence: .75})
	candidate := e2ePostJSON(t, router, http.MethodPost, candidates, demo, body, http.StatusCreated)["candidate"].(map[string]any)
	foreignCandidate := e2ePostJSON(t, router, http.MethodPost, candidates, platform, body, http.StatusCreated)["candidate"].(map[string]any)
	replayed := e2ePostJSON(t, router, http.MethodPost, candidates, demo, body, http.StatusCreated)["candidate"].(map[string]any)
	candidateID := e2eString(t, candidate, "id")
	foreignCandidateID := e2eString(t, foreignCandidate, "id")
	if candidate["calibration_id"] != own.calibrationID || candidate["calibrated_confidence"] == nil ||
		foreignCandidate["abstain_reason"] != "approved_calibration_not_found" || candidateID == foreignCandidateID ||
		replayed["id"] != candidateID {
		t.Fatalf("candidate scope or replay changed: local=%#v foreign=%#v replay=%#v", candidate, foreignCandidate, replayed)
	}

	ctx := t.Context()
	// 阅卷消费端按任务租户读取同一资格投影；另一租户只有草稿，不能借到已批准校准。
	reader := modelcalibration.NewService(modelcalibration.NewPostgresStore(runtime),
		modelcalibration.NewEvaluationReader(gradingevaluation.NewService(gradingevaluation.NewPostgresStore(runtime))))
	for _, f := range []fixture{own, other, own} {
		value, err := reader.Approved(db.WithTenant(ctx, f.tenantID), f.tenantID, axis)
		if err != nil || value.Available != (f == own) || value.Available && value.CalibrationID != own.calibrationID {
			t.Fatalf("unexpected scoring eligibility evidence: value=%#v err=%v", value, err)
		}
	}

	maintenance := maintenanceRLSFixturePool(t, admin, dsn)
	const visible = `
SELECT (SELECT count(*) FROM model_calibration WHERE id IN ($1,$2))
     + (SELECT count(*) FROM model_calibration_evidence WHERE id IN ($3,$4))
     + (SELECT count(*) FROM model_score_candidate WHERE id IN ($5,$6))`
	args := []any{own.calibrationID, other.calibrationID, own.evidenceID, other.evidenceID, candidateID, foreignCandidateID}
	for _, tenantID := range []string{own.tenantID, other.tenantID, ""} {
		want := 3
		if tenantID == "" {
			want = 0
		}
		var count int
		if err := runtime.QueryRowContext(db.WithTenant(ctx, tenantID), visible, args...).Scan(&count); err != nil || count != want {
			t.Fatalf("unexpected visibility for tenant %q: count=%d want=%d err=%v", tenantID, count, want, err)
		}
	}
	var count int
	// 维护连接也需要显式授权跨租户读取；下一次无作用域查询须清除该设置。
	if err := maintenance.QueryRowContext(db.WithTenantMaintenance(ctx), visible, args...).Scan(&count); err != nil || count != 6 {
		t.Fatalf("explicit maintenance pool lost retained calibration rows: count=%d err=%v", count, err)
	}
	if err := maintenance.QueryRowContext(ctx, visible, args...).Scan(&count); err != nil || count != 0 {
		t.Fatalf("maintenance scope leaked into the next query: count=%d err=%v", count, err)
	}
}
