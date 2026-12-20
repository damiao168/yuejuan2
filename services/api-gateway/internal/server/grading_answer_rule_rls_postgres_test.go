package server

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/org"
)

func TestGradingAnswerRuleTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	fixture := e2eCreateStory056AcceptanceFixture(t, admin, router, token, "grading-answer-rule-rls")
	ctx := db.WithTenant(t.Context(), fixture.TenantID)
	questionID := fixture.QuestionIDs["multiple_choice"]
	rulesPath := "/api/v1/questions/" + questionID + "/scoring-rules"
	list := e2eGetJSON(t, router, rulesPath, token, http.StatusOK)["scoring_rules"].([]any)
	if len(list) != 1 {
		t.Fatalf("expected one rule published by the school: %#v", list)
	}
	rule := list[0].(map[string]any)
	ruleID := e2eString(t, rule, "id")
	if rule["status"] != "published" || rule["tenant_id"] != fixture.TenantID || rule["published_by"] != fixture.AdminID {
		t.Fatalf("rule did not preserve its published status and attribution: %#v", rule)
	}
	var auditCount int
	err := runtime.QueryRowContext(ctx, `
SELECT count(*) FROM audit_log a JOIN audit_log_scope s ON s.audit_id=a.id AND s.tenant_id=a.tenant_id
WHERE a.tenant_id=$1 AND s.school_id=$2 AND s.exam_id=$3 AND a.target_id=$4
  AND a.action='grading.scoring_rule_published'`, fixture.TenantID, fixture.SchoolID, fixture.ExamID, ruleID).Scan(&auditCount)
	if err != nil || auditCount != 1 {
		t.Fatalf("publication audit lost its school and exam scope: rows=%d err=%v", auditCount, err)
	}

	e2eSeedStory056AcceptanceAnswersWithQuestionTypes(t, admin, fixture, "grading-answer-rule-rls", 1, []string{"multiple_choice"})
	var segmentID string
	if err := runtime.QueryRowContext(ctx, `
SELECT id::text FROM answer_segment WHERE tenant_id=$1 AND question_id=$2`, fixture.TenantID, questionID).Scan(&segmentID); err != nil {
		t.Fatal(err)
	}
	answerPath := "/api/v1/answer-segments/" + segmentID
	answer := e2ePostJSON(t, router, http.MethodPut, answerPath+"/answer", token, `{"answer_text":"A","answer_payload":{"answers":["A"]}}`,
		http.StatusOK)["answer"].(map[string]any)
	if answer["source"] != "manual_entry" || answer["tenant_id"] != fixture.TenantID || answer["recorded_by"] != fixture.AdminID {
		t.Fatalf("recorded answer lost its source or attribution: %#v", answer)
	}

	// 只答 A 是漏选。答案键未设置部分分，0.5 分必须来自本租户已发布规则。
	grade := e2ePostJSON(t, router, http.MethodPost, answerPath+"/rule-grade", token, "", http.StatusCreated)["grade"].(map[string]any)
	evidence := grade["evidence"].([]any)
	if grade["suggested_score"] != 0.5 || len(evidence) != 1 || evidence[0].(map[string]any)["answer_text"] != "A" {
		t.Fatalf("grade did not use the recorded answer and published rule: %#v", grade)
	}

	const otherCode, otherUser, otherPassword = "grading-rls-second-school", "grading_admin", "SyntheticGradingAdmin123!"
	passwordHash, err := auth.HashPassword(otherPassword)
	if err != nil {
		t.Fatal(err)
	}
	other, err := org.NewPostgresStore(admin).CreateTenant(t.Context(), org.TenantProvision{
		Name: "合成评分测试学校", Code: otherCode, Status: "active", AdminUsername: otherUser,
		AdminDisplayName: "合成评分管理员", PasswordHash: passwordHash,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherToken := e2eLoginWithTenant(t, router, otherCode, otherUser, otherPassword)
	answerID := e2eString(t, answer, "id")

	// 同一受限连接轮换作用域，只按 ID 查询，确认连接复用不会带入上一请求的租户。
	for _, scope := range []string{fixture.TenantID, other.ID, "", fixture.TenantID} {
		want := 0
		if scope == fixture.TenantID {
			want = 2
		}
		var count int
		err := runtime.QueryRowContext(db.WithTenant(t.Context(), scope), `
SELECT (SELECT count(*) FROM answer_segment_answer WHERE id=$1)
     + (SELECT count(*) FROM scoring_rule WHERE id=$2)`, answerID, ruleID).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("unexpected grading visibility for %q: rows=%d want=%d err=%v", scope, count, want, err)
		}
	}

	// 用仍可发布的草稿测试跨租户请求，排除已发布规则自身的状态限制。
	draft := e2ePostJSON(t, router, http.MethodPost, rulesPath, token, `{"rule_type":"multiple_choice","config":{}}`,
		http.StatusCreated)["scoring_rule"].(map[string]any)
	draftID := e2eString(t, draft, "id")
	e2eExpectStatus(t, router, http.MethodPut, answerPath+"/answer", otherToken, `{"answer_text":"C"}`, http.StatusNotFound)
	e2eExpectStatus(t, router, http.MethodPost, "/api/v1/scoring-rules/"+draftID+"/publish", otherToken, `{}`, http.StatusNotFound)

	var answerCount, keptAnswer, keptRules int
	err = runtime.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM answer_segment_answer WHERE answer_segment_id=$1),
       (SELECT count(*) FROM answer_segment_answer WHERE id=$2 AND answer_text='A' AND deleted_at IS NULL),
       (SELECT count(*) FROM scoring_rule
        WHERE (id=$3 AND status='published' AND revision=$5)
           OR (id=$4 AND status='draft' AND revision=$6))`,
		segmentID, answerID, ruleID, draftID, int(e2eFloat(t, rule, "revision")), int(e2eFloat(t, draft, "revision")),
	).Scan(&answerCount, &keptAnswer, &keptRules)
	if err != nil || answerCount != 1 || keptAnswer != 1 || keptRules != 2 {
		t.Fatalf("cross-tenant requests changed grading facts: answers=%d keptAnswer=%d keptRules=%d err=%v",
			answerCount, keptAnswer, keptRules, err)
	}
}
