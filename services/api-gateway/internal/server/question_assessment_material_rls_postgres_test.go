package server

import (
	"database/sql"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/questionbank"
)

func TestQuestionAssessmentMaterialTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin", "teacher"})
	runtime := panelRoleRLSPostgresDB(t, admin, dsn)
	router := e2ePostgresRouter(runtime)
	manager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	var tenant string
	actor := e2eLookupUserID(t, admin, "demo", "tenant_admin")
	if err := admin.QueryRowContext(t.Context(), `SELECT tenant_id::text FROM app_user WHERE id=$1`, actor).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	post := func(path, body, key string) map[string]any {
		t.Helper()
		return qbRequest(t, router, questionBankRequest{Method: http.MethodPost, Path: path, Token: manager, Key: key, Body: body, Want: http.StatusCreated})
	}
	school := e2eString(t, post("/api/v1/schools", `{"name":"Synthetic materials school","code":"question-material-rls"}`, "")["school"].(map[string]any), "id")
	grade := e2eString(t, post("/api/v1/grades", story056JSON(t, map[string]any{
		"school_id": school, "name": "Synthetic grade eight", "level_no": 8,
	}), "")["grade"].(map[string]any), "id")
	class := e2eString(t, post("/api/v1/classes", story056JSON(t, map[string]any{
		"school_id": school, "grade_id": grade, "name": "Synthetic class", "code": "question-material-rls",
	}), "")["class"].(map[string]any), "id")
	examID := e2eString(t, post("/api/v1/exams", story056JSON(t, map[string]any{
		"school_id": school, "name": "Synthetic question materials exam", "subject": "mathematics", "exam_type": "quiz", "total_score": 10,
		"grading_mode": "human_review_required", "publish_policy": "manual_after_confirmation", "class_ids": []string{class},
	}), "")["exam"].(map[string]any), "id")

	// 题库物化一次写入四张表。手工建题和追加量规则走各自正式写入入口。
	version := preparePublishedQuestionAssessmentMaterial(t, admin, runtime, router, tenant, actor, school, manager)
	questionsPath := "/api/v1/exams/" + examID + "/questions"
	input := questionbank.MaterializeInput{ExpectedRevision: 1, Selections: []questionbank.MaterializeSelection{{
		VersionID: version.ID, QuestionNo: "1", SortOrder: 1,
	}}}
	copied := post(questionsPath+"/materialize-from-bank", story056JSON(t, input), "question-material-bank-copy")
	question := copied["questions"].([]any)[0].(map[string]any)
	questionID := e2eString(t, question, "id")
	replay := post(questionsPath+"/materialize-from-bank", story056JSON(t, input), "question-material-bank-copy")
	if replay["questions"].([]any)[0].(map[string]any)["id"] != questionID {
		t.Fatalf("materialization replay changed the target question: %#v", replay)
	}
	direct := post(questionsPath, story056JSON(t, paper.CreateQuestionInput{
		QuestionNo: "2", QuestionType: "short_answer", Score: 5, Stem: "Synthetic direct question", SortOrder: 2,
		AnswerKey: &paper.AnswerKeyInput{StandardAnswer: "Direct answer"},
	}), "")["question"].(map[string]any)
	directID := e2eString(t, direct, "id")
	for _, wantVersion := range []string{"v1", "v2"} {
		written := post("/api/v1/questions/"+directID+"/rubric", story056JSON(t, paper.RubricInput{
			Status: "approved", MaxScore: 5, Points: []paper.RubricPoint{{ID: "direct", Description: "Direct scoring", Score: 5, Required: true}},
		}), "")["rubric"].(map[string]any)
		if written["version"] != wantVersion {
			t.Fatalf("direct rubric append lost its current version: %#v", written)
		}
	}
	visible := e2eGetJSON(t, router, questionsPath, manager, http.StatusOK)["questions"].([]any)
	if len(visible) != 2 {
		t.Fatalf("expected both copied and direct material: %#v", visible)
	}
	frozen := visible[0].(map[string]any)
	if frozen["id"] != questionID || frozen["answer_key"].(map[string]any)["standard_answer"] != "Synthetic published answer" ||
		frozen["solution"].(map[string]any)["raw_text"] != "Synthetic published explanation" ||
		frozen["rubric"].(map[string]any)["version"] != "v1" ||
		visible[1].(map[string]any)["rubric"].(map[string]any)["version"] != "v2" {
		t.Fatalf("question route lost answer, explanation or rubric versions: %#v", visible)
	}

	ctx := db.WithTenant(t.Context(), tenant)
	var snapshotID string
	if err := runtime.QueryRowContext(ctx, `SELECT assessment_freeze_question_snapshot($1::uuid,$2::uuid,$3::uuid)::text`,
		tenant, examID, questionID).Scan(&snapshotID); err != nil {
		t.Fatal(err)
	}
	var rubricVersion string
	if err := runtime.QueryRowContext(ctx, `
SELECT rubric_snapshot_json->>'version' FROM exam_question_snapshot WHERE tenant_id=$1::uuid AND id=$2::uuid`,
		tenant, snapshotID).Scan(&rubricVersion); err != nil || rubricVersion != "v1" {
		t.Fatalf("scoped assessment snapshot lost material: version=%q err=%v", rubricVersion, err)
	}
	for _, scope := range []string{auth.PlatformTenantID, "", tenant, ""} {
		var count int
		err := runtime.QueryRowContext(db.WithTenant(t.Context(), scope), `
SELECT (SELECT count(*) FROM question_answer_key WHERE question_id=$1)+
       (SELECT count(*) FROM question_solution WHERE question_id=$1)+
       (SELECT count(*) FROM question_rubric WHERE question_id=$1)+
       (SELECT count(*) FROM rubric_version WHERE question_id=$1)`, questionID).Scan(&count)
		want := 0
		if scope == tenant {
			want = 4
		}
		if err != nil || count != want {
			t.Fatalf("material read inherited the wrong single-connection tenant: scope=%q count=%d want=%d err=%v", scope, count, want, err)
		}
	}
}

func preparePublishedQuestionAssessmentMaterial(t *testing.T, admin, runtime *sql.DB, router http.Handler, tenant, actor, school, manager string) questionbank.Version {
	t.Helper()
	reviewer := e2eLookupUserID(t, admin, "demo", "teacher")
	if _, err := admin.ExecContext(t.Context(), `UPDATE app_user SET school_id=$1,teaching_subjects=ARRAY['mathematics']::text[] WHERE tenant_id=$2 AND id=$3`,
		school, tenant, reviewer); err != nil {
		t.Fatal(err)
	}
	reviewerToken := e2eLoginWithTenant(t, router, "demo", "teacher", "ChangeMe123!")
	ctx := db.WithTenant(t.Context(), tenant)
	scope := auth.AccessScope{TenantID: tenant, ActorID: actor, TenantWide: true}
	store := questionbank.NewPostgresStore(runtime)
	bank, err := store.CreateBank(commandreceipt.WithID(ctx, "material-rls-bank"), scope, questionbank.CreateBankInput{SchoolID: school, Name: "Synthetic material bank"})
	if err != nil {
		t.Fatal(err)
	}
	for _, binding := range []struct {
		user    string
		publish bool
	}{{actor, true}, {reviewer, false}} {
		bank, err = store.BindReviewers(commandreceipt.WithID(ctx, "material-rls-bind-"+binding.user), scope, bank.ID,
			questionbank.ReviewerBinding{ExpectedRevision: bank.Revision, UserID: binding.user, Read: true, Review: true, Publish: binding.publish})
		if err != nil {
			t.Fatal(err)
		}
	}
	item, err := store.CreateItem(commandreceipt.WithID(ctx, "material-rls-item"), scope, bank.ID, questionbank.CreateItemInput{
		ItemCode: "materials-1", Kind: "question", Content: questionbank.Content{
			QuestionType: "short_answer", AssessmentArchetype: "short_constructed", Stem: "Synthetic published question", DefaultScore: 5,
			Metadata: questionbank.Metadata{SubjectCode: "mathematics", EducationStage: "junior", GradeScope: "grade_8", Copyright: "owned"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	version, err := store.UpdateScoring(commandreceipt.WithID(ctx, "material-rls-score"), scope, item.Version.ID, questionbank.UpdateScoringInput{
		ExpectedRevision: item.Version.Revision, Scoring: questionbank.Scoring{
			Answer:   &paper.AnswerKeyInput{StandardAnswer: "Synthetic published answer", EquivalentAnswers: []any{}, Tolerance: map[string]any{}},
			Solution: &paper.SolutionInput{RawText: "Synthetic published explanation", Steps: []paper.SolutionStep{{StepNo: 1, Content: "Synthetic step"}}},
			Rubric: &paper.RubricInput{MaxScore: 5, Points: []paper.RubricPoint{{ID: "P1", Description: "Synthetic scoring", Score: 5, Required: true,
				EvidenceRequirements: []paper.EvidenceRequirement{{Type: "concept", Target: "synthetic"}}}}},
			UsePolicy: "exam_allowed",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ action, token string }{{"submit-review", manager}, {"approve", reviewerToken}, {"publish", manager}} {
		result := qbRequest(t, router, questionBankRequest{
			Method: http.MethodPost, Path: "/api/v1/question-bank/versions/" + version.ID + "/" + step.action,
			Token: step.token, Key: "material-rls-" + step.action, Want: http.StatusOK,
			Body: story056JSON(t, questionbank.ReviewInput{ExpectedRevision: version.Revision, BundleHash: version.BundleHash, Comment: "Synthetic decision"}),
		})
		version = decodeQuestionBankPublicationVersion(t, result)
	}
	return version
}
