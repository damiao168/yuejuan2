package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/review"
)

func TestScoringDoubleMarkLifecycleWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("dedicated PostgreSQL required")
	}
	db := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, db)
	e2eActivatePostgresDemoUsers(t, db, []string{"tenant_admin", "grader", "arbitrator"})
	router := e2ePostgresRouter(db)
	token := e2eLoginWithTenant(t, router, "demo", "tenant_admin", "ChangeMe123!")
	suffix := time.Now().UTC().Format("20060102150405.000000000")
	f := e2eCreateStory056MutableTemplateFixture(t, db, router, token, suffix, nil, 2)
	if _, err := db.Exec(`UPDATE exam SET grading_mode='blind_double_mark' WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.TenantID, f.ExamID); err != nil {
		t.Fatal(err)
	}
	e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams/"+f.ExamID+"/readiness/confirm", token, `{}`, http.StatusOK)
	e2ePostJSON(t, router, http.MethodPost, "/api/v1/exams/"+f.ExamID+"/start-collection", token, `{}`, http.StatusOK)
	e2eSeedStory056AcceptanceAnswersWithQuestionTypes(t, db, f, suffix, 2, []string{"multiple_choice"})
	first := e2eLookupUserID(t, db, "demo", "grader")
	e2eBindStory056ReviewActor(t, db, f, first)
	readiness, err := grading.NewPostgresStore(db).GetScoringReadiness(context.Background(), f.TenantID, f.ExamID)
	if err != nil || readiness.Ready {
		t.Fatalf("one grader must block dual mark: %+v %v", readiness, err)
	}
	secondUsername := "dual_grader_" + strings.ReplaceAll(suffix, ".", "")
	var second string
	if err := db.QueryRow(`INSERT INTO app_user(tenant_id,school_id,username,display_name,password_hash,status) VALUES($1::uuid,$2::uuid,$3,'第二阅卷员',crypt('ChangeMe123!',gen_salt('bf')),'active') RETURNING id::text`, f.TenantID, f.SchoolID, secondUsername).Scan(&second); err != nil {
		t.Fatal(err)
	}
	// 通过网关登录时必须带上阅卷员的任务范围，不能用空范围或管理员权限代替。
	if _, err := db.Exec(`INSERT INTO user_role(tenant_id,user_id,role_id,data_scope)
SELECT tenant_id,$2::uuid,id,jsonb_build_object('scope',scope_type)
FROM role WHERE tenant_id=$1::uuid AND code='grader' AND scope_type='exam_task' AND deleted_at IS NULL`, f.TenantID, second); err != nil {
		t.Fatal(err)
	}
	e2eBindStory056ReviewActor(t, db, f, second)
	readiness, err = grading.NewPostgresStore(db).GetScoringReadiness(context.Background(), f.TenantID, f.ExamID)
	if err != nil || !readiness.Ready {
		t.Fatalf("two graders should be ready: %+v %v", readiness, err)
	}
	run, err := grading.NewPostgresStore(db).StartScoringRun(context.Background(), f.TenantID, f.ExamID, f.AdminID, grading.StartScoringRunInput{IdempotencyKey: "double-mark-" + suffix})
	if err != nil || run.TotalCount != 2 || run.ReviewCount != 2 {
		t.Fatalf("dual start: %+v %v", run, err)
	}
	tasks := e2eCollectBlindDoubleMarkTasks(t, db, f, run.ID)
	graderTokens := map[string]string{
		first:  e2eLoginWithTenant(t, router, "demo", "grader", "ChangeMe123!"),
		second: e2eLoginWithTenant(t, router, "demo", secondUsername, "ChangeMe123!"),
	}
	e2eSubmitBlindDoubleMarks(t, router, f.ExamID, graderTokens, tasks)
	reviews := review.NewPostgresStore(db)
	e2eResolveAndAssertDoubleMarkArbitration(t, db, router, reviews, f, run.ID, tasks)
	e2eCancelMixedDoubleMarkRun(t, db, router, token, f, reviews, suffix)
}

type scoringDoubleMarkTask struct {
	id, segment, reviewer, round string
	revision                     int64
}

// 原始四个任务按答案和轮次读取，核对双人分离与轮转分配后才允许评分。
func e2eCollectBlindDoubleMarkTasks(t *testing.T, db *sql.DB, f story056AcceptanceFixture, runID string) []scoringDoubleMarkTask {
	t.Helper()
	rows, err := db.Query(`SELECT id::text,answer_segment_id::text,assigned_to::text,grade_round,revision FROM review_task WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid ORDER BY answer_segment_id,grade_round`, f.TenantID, runID)
	if err != nil {
		t.Fatal(err)
	}
	var tasks []scoringDoubleMarkTask
	for rows.Next() {
		var item scoringDoubleMarkTask
		if err := rows.Scan(&item.id, &item.segment, &item.reviewer, &item.round, &item.revision); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, item)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(tasks) != 4 || tasks[0].segment != tasks[1].segment || tasks[2].segment != tasks[3].segment || tasks[0].segment == tasks[2].segment ||
		tasks[0].round != "first_mark" || tasks[1].round != "second_mark" || tasks[2].round != "first_mark" || tasks[3].round != "second_mark" ||
		tasks[0].reviewer == tasks[1].reviewer || tasks[0].reviewer != tasks[3].reviewer || tasks[1].reviewer != tasks[2].reviewer {
		t.Fatalf("round robin/blind assignment: %+v", tasks)
	}
	return tasks
}

// 同一对账号在两份答案交换首评人。每个账号都要在对方已有草稿和正式评分时读取自己的工作台。
func e2eSubmitBlindDoubleMarks(t *testing.T, router http.Handler, examID string, tokens map[string]string, tasks []scoringDoubleMarkTask) {
	t.Helper()
	for reviewer, token := range tokens {
		other := tasks[0].reviewer
		if other == reviewer {
			other = tasks[1].reviewer
		}
		response := e2eGetJSON(t, router, "/api/v1/review-tasks?exam_id="+examID+"&assigned_to="+other, token, http.StatusOK)
		visible, ok := response["tasks"].([]any)
		if !ok || len(visible) != 2 {
			t.Fatalf("reviewer %s should list exactly their two assigned tasks: %#v", reviewer, response)
		}
		for _, row := range visible {
			task, ok := row.(map[string]any)
			if !ok || task["assigned_to"] != reviewer {
				t.Fatalf("reviewer %s listed another reviewer’s task: %#v", reviewer, row)
			}
		}
	}
	for index := 0; index < len(tasks); index += 2 {
		first, second := tasks[index], tasks[index+1]
		firstToken, secondToken := tokens[first.reviewer], tokens[second.reviewer]
		firstScore, secondScore := 0.5, 0.5
		if index != 0 {
			firstScore, secondScore = 0.25, 1
		}
		firstMarker, secondMarker := "blind-score-"+first.id, "blind-score-"+second.id
		e2eSaveBlindMarkDraft(t, router, first, firstToken, firstScore, firstMarker)
		e2eSaveBlindMarkDraft(t, router, second, secondToken, secondScore, secondMarker)
		e2eAssertBlindMarkContext(t, router, first, firstToken, firstScore, firstMarker, secondMarker, false)
		e2eAssertBlindMarkContext(t, router, second, secondToken, secondScore, secondMarker, firstMarker, false)
		e2eAssertBlindPeerTaskForbidden(t, router, firstToken, second)
		e2eAssertBlindPeerTaskForbidden(t, router, secondToken, first)

		result := e2eSubmitBlindMark(t, router, first, firstToken, firstScore, firstMarker)
		session, ok := result["double_mark_session"].(map[string]any)
		if !ok || session["status"] != "first_submitted" || session["score_difference"] != nil ||
			result["final_grade"] != nil || result["arbitration_task"] != nil || result["question_grade_id"] != nil {
			t.Fatalf("first mark must keep the session open: %#v", result)
		}
		sessionID, ok := session["id"].(string)
		if !ok || sessionID == "" {
			t.Fatalf("first mark response missing session identity: %#v", session)
		}
		e2eExpectStatus(t, router, http.MethodGet, "/api/v1/double-mark-sessions/"+sessionID, secondToken, "", http.StatusForbidden)

		// 正对照确认第一份确已持久化；随后仍未提交的另一方读不到该分数。
		e2eAssertBlindMarkContext(t, router, first, firstToken, firstScore, firstMarker, secondMarker, true)
		e2eAssertBlindMarkContext(t, router, second, secondToken, secondScore, secondMarker, firstMarker, false)
		e2eAssertBlindPeerTaskForbidden(t, router, secondToken, first)

		result = e2eSubmitBlindMark(t, router, second, secondToken, secondScore, secondMarker)
		if index == 0 {
			if result["final_grade"] == nil || result["question_grade_id"] == nil || result["arbitration_task"] != nil {
				t.Fatalf("matching marks should finalize: %#v", result)
			}
		} else if result["arbitration_task"] == nil || result["final_grade"] != nil {
			t.Fatalf("disagreement should arbitrate: %#v", result)
		}
	}
}

func e2eSaveBlindMarkDraft(t *testing.T, router http.Handler, task scoringDoubleMarkTask, token string, score float64, marker string) {
	t.Helper()
	body := story056JSON(t, review.SaveDraftInput{Score: &score, RubricSelections: []review.RubricSelection{}, PrivateNote: marker})
	path := "/api/v1/review-tasks/" + task.id + "/draft"
	e2ePostJSON(t, router, http.MethodPut, path, token, body, http.StatusOK)
}

func e2eAssertBlindMarkContext(t *testing.T, router http.Handler, task scoringDoubleMarkTask, token string, score float64, marker, peerMarker string, submitted bool) {
	t.Helper()
	path := "/api/v1/review-tasks/" + task.id
	response := e2eExpectStatus(t, router, http.MethodGet, path+"/context", token, "", http.StatusOK)
	var payload struct {
		Context review.TaskContext `json:"context"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	current := payload.Context
	if current.Task.ID != task.id || current.Task.AssignedTo != task.reviewer || strings.Contains(response.Body.String(), peerMarker) {
		t.Fatalf("unexpected task or peer score details in own context: %s", response.Body.String())
	}
	if automation := current.AutomationResult; automation != nil && automation.GradeSource == "human" {
		t.Fatalf("the open double-mark session exposed a current human score: %#v", automation)
	}
	if submitted {
		grade := current.HumanGrade
		if grade == nil || grade.ReviewTaskID != task.id || grade.ReviewerID != task.reviewer || grade.Score != score || grade.PrivateNote != marker || current.Draft != nil {
			t.Fatalf("submitted context must contain only the owner’s persisted grade: %s", response.Body.String())
		}
		return
	}
	draft := current.Draft
	if current.HumanGrade != nil || draft == nil || draft.ReviewTaskID != task.id || draft.ReviewerID != task.reviewer ||
		draft.Score == nil || *draft.Score != score || draft.PrivateNote != marker {
		t.Fatalf("the open task may expose only the owner’s draft: %s", response.Body.String())
	}
}

func e2eAssertBlindPeerTaskForbidden(t *testing.T, router http.Handler, token string, peer scoringDoubleMarkTask) {
	t.Helper()
	path := "/api/v1/review-tasks/" + peer.id
	for _, suffix := range []string{"", "/context", "/workspace", "/draft"} {
		e2eExpectStatus(t, router, http.MethodGet, path+suffix, token, "", http.StatusForbidden)
	}
}

func e2eSubmitBlindMark(t *testing.T, router http.Handler, task scoringDoubleMarkTask, token string, score float64, marker string) map[string]any {
	t.Helper()
	body := story056JSON(t, review.SubmitGradeInput{Score: score, ScoreOnly: true, ExpectedRevision: task.revision, PrivateNote: marker, Reason: "dual mark regression"})
	path := "/api/v1/review-tasks/" + task.id + "/submit"
	result := e2ePostJSON(t, router, http.MethodPost, path, token, body, http.StatusCreated, map[string]string{"Idempotency-Key": task.id})
	grade, ok := result["human_grade"].(map[string]any)
	if !ok || grade["score"] != score || grade["reviewer_id"] != task.reviewer || grade["review_task_id"] != task.id || grade["private_note"] != marker {
		t.Fatalf("returned mark must belong to the signed-in reviewer and task: %#v", result)
	}
	return result
}

// 先拒绝未分配仲裁，再由指定负责人提交；运行汇总与两个正式成绩同时核对。
func e2eResolveAndAssertDoubleMarkArbitration(t *testing.T, db *sql.DB, router http.Handler, reviews *review.PostgresStore, f story056AcceptanceFixture, runID string, tasks []scoringDoubleMarkTask) {
	t.Helper()
	detail, err := grading.NewPostgresStore(db).GetScoringRunDetail(context.Background(), f.TenantID, runID)
	if err != nil {
		t.Fatal(err)
	}
	markedForArbitration := false
	confirmedBeforeArbitration := 0
	for _, item := range detail.Items {
		if item.State == "confirmed" && item.DecisionStatus == "human_confirmed" {
			confirmedBeforeArbitration++
		}
		if item.AnswerSegmentID == tasks[3].segment && item.State == "review" && item.ReviewStatus == "needs_arbitration" {
			markedForArbitration = true
		}
	}
	if !markedForArbitration || confirmedBeforeArbitration != 1 {
		t.Fatalf("run detail should expose pending arbitration: %+v", detail.Items)
	}
	var arbID string
	var arbRevision int64
	if err := db.QueryRow(`SELECT id::text,revision FROM arbitration_task WHERE tenant_id=$1::uuid AND exam_id=$2::uuid AND status='pending'`, f.TenantID, f.ExamID).Scan(&arbID, &arbRevision); err != nil {
		t.Fatal(err)
	}
	arbitratorID := e2eLookupUserID(t, db, "demo", "arbitrator")
	e2eBindStory056ReviewActor(t, db, f, arbitratorID)
	if _, _, err := reviews.SubmitArbitration(context.Background(), f.TenantID, arbID, arbitratorID, review.SubmitArbitrationInput{FinalScore: 1, ExpectedRevision: arbRevision, Reason: "resolve discrepancy"}); err == nil {
		t.Fatal("unassigned arbitration submitted")
	}
	assigned, err := reviews.AssignArbitrationTask(context.Background(), f.TenantID, arbID, f.AdminID, review.AssignArbitrationTaskInput{AssignedTo: arbitratorID, ExpectedRevision: arbRevision})
	if err != nil {
		t.Fatal(err)
	}
	// 首次提交使该任务退出数据库派生的活动分派。本人仍能从同一路由拿到原回执。
	arbToken := e2eLoginWithTenant(t, router, "demo", "arbitrator", "ChangeMe123!")
	path := "/api/v1/arbitration-tasks/" + arbID + "/submit"
	body := story056JSON(t, review.SubmitArbitrationInput{FinalScore: 1, ExpectedRevision: assigned.Revision, Reason: "resolve discrepancy"})
	header := map[string]string{"Idempotency-Key": arbID}
	original := e2eExpectStatus(t, router, http.MethodPost, path, arbToken, body, http.StatusCreated, header)
	replay := e2eExpectStatus(t, router, http.MethodPost, path, arbToken, body, http.StatusCreated, header)
	if replay.Header().Get("Idempotency-Replayed") != "true" || replay.Body.String() != original.Body.String() {
		t.Fatal("arbitrator did not recover the original receipt")
	}
	e2eExpectStatus(t, router, http.MethodPost, path, arbToken, body, http.StatusForbidden, map[string]string{"Idempotency-Key": "other-" + arbID})
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/arbitration-tasks/"+arbID, arbToken, "", http.StatusForbidden)
	var status string
	var reviewCount, confirmed int
	if err := db.QueryRow(`SELECT status,review_count,human_confirmed_count FROM scoring_run WHERE id=$1::uuid`, runID).Scan(&status, &reviewCount, &confirmed); err != nil {
		t.Fatal(err)
	}
	if status != "completed" || reviewCount != 0 || confirmed != 2 {
		t.Fatalf("run after arbitration: %s review=%d confirmed=%d", status, reviewCount, confirmed)
	}
	var grades int
	if err := db.QueryRow(`SELECT count(*) FROM question_grade WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND source='human' AND status='confirmed' AND is_current`, f.TenantID, runID).Scan(&grades); err != nil {
		t.Fatal(err)
	}
	if grades != 2 {
		t.Fatalf("finalized question grades=%d", grades)
	}
	// 仲裁完成后，页面读取的逐题状态也必须已确认，不能只验证批次汇总数字。
	completed, err := grading.NewPostgresStore(db).GetScoringRunDetail(context.Background(), f.TenantID, runID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range completed.Items {
		if item.State != "confirmed" || item.DecisionStatus != "human_confirmed" || item.NextAction != "none" {
			t.Fatalf("finalized item still requests teacher work: %+v", item)
		}
	}
}

// 新运行重复原四次提交后才取消，保留已确认组和待仲裁组同时存在的触发条件。
func e2eCancelMixedDoubleMarkRun(t *testing.T, db *sql.DB, router http.Handler, token string, f story056AcceptanceFixture, reviews *review.PostgresStore, suffix string) {
	t.Helper()
	// 后续运行可能在一对评分已最终确认、另一对已进入仲裁后取消。
	// 两组事实都不能保持可发布状态。
	secondRun, err := grading.NewPostgresStore(db).StartScoringRun(context.Background(), f.TenantID, f.ExamID, f.AdminID, grading.StartScoringRunInput{IdempotencyKey: "double-mark-cancel-" + suffix})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT id::text,answer_segment_id::text,assigned_to::text,grade_round,revision FROM review_task WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid ORDER BY answer_segment_id,grade_round`, f.TenantID, secondRun.ID)
	if err != nil {
		t.Fatal(err)
	}
	var tasks []scoringDoubleMarkTask
	for rows.Next() {
		var item scoringDoubleMarkTask
		if err := rows.Scan(&item.id, &item.segment, &item.reviewer, &item.round, &item.revision); err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, item)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	for i, item := range tasks {
		score := 0.0
		if i == 3 {
			score = 1
		}
		if _, err := reviews.SubmitGrade(context.Background(), f.TenantID, item.id, item.reviewer, review.SubmitGradeInput{Score: score, ExpectedRevision: item.revision, Reason: "cancel regression"}); err != nil {
			t.Fatal(err)
		}
	}
	e2ePostJSON(t, router, http.MethodPost, "/api/v1/scoring-runs/"+secondRun.ID+"/cancel", token, `{}`, http.StatusOK)
	e2eAssertCancelledDoubleMarkFacts(t, db, f, secondRun.ID, tasks[3].segment)
}

// 取消必须同时取消仲裁、撤销当前题目成绩并移除可发布的最终成绩。
func e2eAssertCancelledDoubleMarkFacts(t *testing.T, db *sql.DB, f story056AcceptanceFixture, runID, segmentID string) {
	t.Helper()
	var status string
	var grades int
	if err := db.QueryRow(`SELECT status FROM arbitration_task WHERE tenant_id=$1::uuid AND answer_segment_id=$2::uuid ORDER BY created_at DESC LIMIT 1`, f.TenantID, segmentID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" {
		t.Fatalf("arbitration after cancellation=%s", status)
	}
	if err := db.QueryRow(`SELECT count(*) FROM question_grade WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND is_current`, f.TenantID, runID).Scan(&grades); err != nil {
		t.Fatal(err)
	}
	if grades != 0 {
		t.Fatalf("cancelled run has %d current grades", grades)
	}
	if err := db.QueryRow(`SELECT count(*) FROM final_grade fg JOIN double_mark_session dm ON dm.tenant_id=fg.tenant_id AND dm.id=fg.double_mark_session_id JOIN review_task rt ON rt.tenant_id=dm.tenant_id AND rt.id=dm.first_review_task_id WHERE fg.tenant_id=$1::uuid AND rt.scoring_run_id=$2::uuid AND fg.deleted_at IS NULL`, f.TenantID, runID).Scan(&grades); err != nil {
		t.Fatal(err)
	}
	if grades != 0 {
		t.Fatalf("cancelled run has %d publishable final grades", grades)
	}

}
