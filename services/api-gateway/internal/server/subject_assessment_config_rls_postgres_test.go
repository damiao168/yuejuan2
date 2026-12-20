package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestSubjectAssessmentConfigTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	e2eActivatePostgresUsers(t, admin, "platform", []string{"platform_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	demo := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	platform := e2eLoginWithTenant(t, router, "platform", "platform_admin", "ChangeMe123!")

	// 复用同一低权连接执行平台开户和两校请求，确认触发器只在新租户生成预设。
	const otherCode = "subject-profile-rls"
	created := e2ePostJSON(t, router, http.MethodPost, "/api/v1/tenants", platform,
		`{"name":"Synthetic assessment school","code":"subject-profile-rls","admin_username":"profile_admin",
		  "admin_display_name":"Synthetic assessment manager","admin_password":"SyntheticAdmin123!"}`, http.StatusCreated)
	otherTenant := e2eString(t, created["tenant"].(map[string]any), "id")
	other := e2eLoginWithTenant(t, router, otherCode, "profile_admin", "SyntheticAdmin123!")

	ctx := t.Context()
	var demoTenant string
	if err := admin.QueryRowContext(ctx, `SELECT id::text FROM tenant WHERE code='demo'`).Scan(&demoTenant); err != nil {
		t.Fatal(err)
	}
	var seeded int
	if err := runtime.QueryRowContext(db.WithTenant(ctx, otherTenant), `SELECT count(*) FROM subject_profile`).Scan(&seeded); err != nil || seeded != 18 {
		t.Fatalf("expected 18 visible profiles after tenant provisioning, got %d: %v", seeded, err)
	}
	profileID := func(token string) string {
		t.Helper()
		items := e2eGetJSON(t, router, "/api/v1/assessment/subject-profiles?stage=junior&subject=mathematics", token, http.StatusOK)["subject_profiles"].([]any)
		if len(items) != 1 {
			t.Fatalf("expected one junior mathematics profile: %#v", items)
		}
		return e2eString(t, items[0].(map[string]any), "id")
	}
	ownProfile, otherProfile := profileID(demo), profileID(other)
	if ownProfile == otherProfile {
		t.Fatalf("different tenant requests returned profile %s", ownProfile)
	}

	post := func(path, field string, body map[string]any) string {
		t.Helper()
		response := e2ePostJSON(t, router, http.MethodPost, path, demo, story056JSON(t, body), http.StatusCreated)
		return e2eString(t, response[field].(map[string]any), "id")
	}
	school := post("/api/v1/schools", "school", map[string]any{
		"name": "Synthetic profile demo school", "code": "subject-profile-demo",
	})
	grade := post("/api/v1/grades", "grade", map[string]any{
		"school_id": school, "name": "Synthetic grade eight", "level_no": 8,
	})
	class := post("/api/v1/classes", "class", map[string]any{
		"school_id": school, "grade_id": grade, "name": "Synthetic profile class", "code": "subject-profile-demo",
	})
	examID := post("/api/v1/exams", "exam", map[string]any{
		"school_id": school, "class_ids": []string{class}, "name": "Synthetic profile exam", "subject": "mathematics",
		"exam_type": "quiz", "total_score": 5, "grading_mode": "human_review_required", "publish_policy": "manual_after_confirmation",
	})
	examPath := "/api/v1/exams/" + examID
	question := post(examPath+"/questions", "question", map[string]any{
		"question_no": "1", "question_type": "short_answer", "score": 5, "stem": "Synthetic assessment question", "sort_order": 1,
	})
	path := examPath + "/questions/" + question + "/assessment-profile"
	input := func(profile string, revision int, risk string) string {
		return story056JSON(t, map[string]any{
			"subject_profile_id": profile, "archetype_code": "short_constructed", "allowed_evidence_types": []string{"text_span"},
			"risk_tier": risk, "scoring_policy": map[string]any{"mode": "HUMAN_PRIMARY", "require_evidence": true, "human_review_below_confidence": true},
			"expected_revision": revision,
		})
	}
	e2eExpectStatus(t, router, http.MethodPut, path, demo, input(otherProfile, 0, "R2"), http.StatusNotFound)
	e2ePostJSON(t, router, http.MethodPut, path, demo, input(ownProfile, 0, "R2"), http.StatusOK)
	e2eExpectStatus(t, router, http.MethodGet, path, other, "", http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPut, path, other, input(otherProfile, 1, "R3"), http.StatusNotFound)
	e2ePostJSON(t, router, http.MethodPut, path, demo, input(ownProfile, 1, "R3"), http.StatusOK)
	e2eExpectStatus(t, router, http.MethodPut, path, demo, input(ownProfile, 1, "R2"), http.StatusConflict)
	saved := e2eGetJSON(t, router, path, demo, http.StatusOK)["assessment_profile"].(map[string]any)
	if saved["subject_profile_id"] != ownProfile || saved["revision"] != float64(2) || saved["risk_tier"] != "R3" {
		t.Fatalf("assessment profile lost its tenant or revision after rejected writes: %#v", saved)
	}
	for _, scope := range []string{demoTenant, otherTenant, auth.PlatformTenantID, "", demoTenant} {
		var profiles, configs int
		err := runtime.QueryRowContext(db.WithTenant(ctx, scope), `
SELECT (SELECT count(*) FROM subject_profile WHERE id IN ($1::uuid,$2::uuid)),
       (SELECT count(*) FROM question_assessment_config WHERE question_id=$3::uuid)`,
			ownProfile, otherProfile, question).Scan(&profiles, &configs)
		wantProfiles, wantConfigs := 0, 0
		if scope == demoTenant || scope == otherTenant {
			wantProfiles = 1
		}
		if scope == demoTenant {
			wantConfigs = 1
		}
		if err != nil || profiles != wantProfiles || configs != wantConfigs {
			t.Fatalf("assessment query used the wrong scope %q: profiles=%d configs=%d, want %d/%d, err=%v",
				scope, profiles, configs, wantProfiles, wantConfigs, err)
		}
	}
}
