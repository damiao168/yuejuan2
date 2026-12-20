package report

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/scorerelease"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// 仅在本轮自有 PostgreSQL 上创建唯一 schema，合成表覆盖真实报告查询，不能替代全迁移测试。
func reportVisibilityPG(t *testing.T) (*sql.DB, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("YUEJUAN_REVIEW_PG_DSN")
	if dsn == "" {
		t.Skip("set YUEJUAN_REVIEW_PG_DSN for the isolated review PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// 连接由调用者显式提供；报告和并发发布切换都只写下方唯一 schema，不触碰 public。
	admin := stdlib.OpenDB(*cfg)
	schema := "review_report_scope_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+quoted); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	db.SetMaxOpenConns(1)
	mutator := stdlib.OpenDB(*cfg)
	t.Cleanup(func() {
		db.Close()
		mutator.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Errorf("cleanup schema: %v", err)
		}
		admin.Close()
	})
	return db, mutator
}

func TestPostgresStudentReportVisibilityAndPinnedCurrentRelease(t *testing.T) {
	db, mutator := reportVisibilityPG(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	for _, ddl := range []string{
		`CREATE TABLE exam(tenant_id uuid,id uuid,exam_session_id uuid,name text,subject text,exam_type text,deleted_at timestamptz)`,
		`CREATE TABLE exam_candidate_snapshot(tenant_id uuid,exam_id uuid,student_id uuid)`,
		`CREATE TABLE score_release_current(tenant_id uuid,exam_id uuid,release_id uuid)`,
		`CREATE TABLE score_release(tenant_id uuid,id uuid,exam_id uuid,status text,visibility_policy jsonb,published_at timestamptz,version integer DEFAULT 1,source text DEFAULT 'initial',reason text DEFAULT 'fixture',idempotency_key text DEFAULT 'fixture',appeal_window jsonb DEFAULT '{}',gate_snapshot jsonb DEFAULT '{}',source_release_id uuid,supersedes_release_id uuid,created_by uuid,created_at timestamptz DEFAULT clock_timestamp(),published_by uuid)`,
		`CREATE TABLE score_release_item(tenant_id uuid,release_id uuid,student_id uuid,submission_id uuid,total_score numeric,max_score numeric,status text DEFAULT 'confirmed',snapshot_hash text DEFAULT 'fixture')`,
		`CREATE TABLE score_release_question(tenant_id uuid,id uuid,release_id uuid,submission_id uuid,question_id uuid,question_no text,final_grade_id uuid,score numeric,max_score numeric,source_type text,source_id uuid,student_explanation jsonb)`,
		`CREATE TABLE submission(tenant_id uuid,id uuid,candidate_no text,deleted_at timestamptz,exam_id uuid)`,
		`CREATE TABLE student(tenant_id uuid,id uuid,class_id uuid,deleted_at timestamptz)`,
		`CREATE TABLE school_class(tenant_id uuid,id uuid,name text,deleted_at timestamptz)`,
		`CREATE TABLE final_grade(tenant_id uuid,id uuid,answer_segment_id uuid,deleted_at timestamptz,submission_id uuid,question_id uuid,question_no text,score numeric,max_score numeric,source text,exam_id uuid,status text,created_at timestamptz)`,
		`CREATE TABLE question(tenant_id uuid,id uuid,question_type text,knowledge_points jsonb,deleted_at timestamptz)`,
		`CREATE TABLE answer_segment_answer(tenant_id uuid,answer_segment_id uuid,answer_payload jsonb,created_at timestamptz,deleted_at timestamptz)`,
		`CREATE TABLE ai_grade(tenant_id uuid,id uuid,answer_segment_id uuid,suggested_score numeric,status text,grader_type text,mock boolean,delivery_mode text,created_at timestamptz,deleted_at timestamptz)`,
		`CREATE TABLE human_grade(tenant_id uuid,id uuid,review_task_id uuid,score numeric,answer_segment_id uuid,created_at timestamptz,deleted_at timestamptz)`,
		`CREATE TABLE question_grade(tenant_id uuid,answer_segment_id uuid,review_task_id uuid,source text,evidence jsonb,version integer,deleted_at timestamptz)`,
		`CREATE TABLE submission_grade(tenant_id uuid,exam_id uuid,submission_id uuid,student_id uuid,anonymous_code text,total_score numeric,max_score numeric,status text,locked boolean,published_at timestamptz,deleted_at timestamptz)`,
		`CREATE TABLE answer_segment(tenant_id uuid,submission_id uuid,deleted_at timestamptz)`,
		`CREATE TABLE arbitration_task(tenant_id uuid,exam_id uuid,deleted_at timestamptz)`,
		`CREATE TABLE review_task(tenant_id uuid,exam_id uuid,source text,deleted_at timestamptz)`,
		`CREATE TABLE ocr_task(tenant_id uuid,submission_id uuid,status text,deleted_at timestamptz)`,
		`CREATE TABLE double_mark_session(tenant_id uuid,exam_id uuid,score_difference numeric,deleted_at timestamptz)`,
	} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	tenant, exam, student, submission, question, final, segment := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	first, second := uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO score_release_current VALUES($1,$2,$3)`, tenant, exam, first)
	exec(`INSERT INTO exam VALUES($1,$2,NULL,'fixture','mathematics','unit',NULL)`, tenant, exam)
	exec(`INSERT INTO submission VALUES($1,$2,'anon',NULL,$3)`, tenant, submission, exam)
	exec(`INSERT INTO student VALUES($1,$2,NULL,NULL)`, tenant, student)
	exec(`INSERT INTO question VALUES($1,$2,'short_answer','["private-knowledge"]',NULL)`, tenant, question)
	exec(`INSERT INTO final_grade(tenant_id,id,answer_segment_id,submission_id,question_id,question_no,score,max_score,source,exam_id,status,created_at) VALUES($1,$2,$3,$4,$5,'Q1',4,5,'single_review',$6,'published',clock_timestamp())`, tenant, final, segment, submission, question, exam)
	finalSequence, err := os.ReadFile(filepath.Join("..", "..", "migrations", "000245_final_grade_sequence.sql"))
	if err != nil {
		t.Fatal(err)
	}
	exec(string(finalSequence))
	// 发布引用实际的人工分。后来发布没有该人工分引用时，不继承同一答题片段上的旧采纳记录。
	const suggestion = "ab000000-0000-4000-8000-000000000001"
	human, task, otherSuggestion := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const insertSuggestion = `INSERT INTO ai_grade VALUES($1,$2,$3,4,'succeeded','llm_subjective',false,'teacher_suggestion',clock_timestamp()-interval '2 seconds',NULL)`
	exec(insertSuggestion, tenant, suggestion, segment)
	exec(insertSuggestion, tenant, otherSuggestion, uuid.NewString())
	exec(`INSERT INTO human_grade VALUES($1,$2,$3,4,$4,clock_timestamp()-interval '1 second',NULL)`, tenant, human, task, segment)
	exec(`INSERT INTO question_grade VALUES($1,$2,$3,'human',jsonb_build_object('human_grade_id',$4::text,'ai_adoption',jsonb_build_object('ai_grade_id',$5::text,'accepted',true)),1,NULL)`, tenant, segment, task, human, suggestion)
	for i, release := range []string{first, second} {
		visible := i == 1
		policy, _ := json.Marshal(map[string]bool{"show_question_scores": visible, "show_knowledge_analysis": visible, "show_feedback": visible})
		exec(`INSERT INTO score_release(tenant_id,id,exam_id,status,visibility_policy,published_at,created_by,published_by) VALUES($1,$2,$3,'published',$4,clock_timestamp(),$1,$1)`, tenant, release, exam, policy)
		exec(`INSERT INTO score_release_item(tenant_id,release_id,student_id,submission_id,total_score,max_score) VALUES($1,$2,$3,$4,$5,5)`, tenant, release, student, submission, 4-i)
		var source any
		if i == 0 {
			source = human
		}
		exec(`INSERT INTO score_release_question VALUES($1,$2,$3,$4,$5,'Q1',$6,$7,5,'single_review',$8,'{"feedback":"published feedback"}')`, tenant, uuid.NewString(), release, submission, question, final, 4-i, source)
	}
	store := NewPostgresStore(db)
	t.Run("invalid or unrelated suggestion references leave adoption unknown", func(t *testing.T) {
		// 只替换证据里的引用，保留本答题区可见的建议。缺少有效关联时，建议仍计数，采纳率没有样本。
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, ref := range []string{"", "not-a-uuid", strings.ToUpper(suggestion), "{" + suggestion + "}", otherSuggestion} {
			if _, err := tx.ExecContext(ctx, `UPDATE question_grade
SET evidence=jsonb_set(evidence,'{ai_adoption,ai_grade_id}',to_jsonb($1::text))
WHERE tenant_id=$2::uuid AND review_task_id=$3::uuid`, ref, tenant, task); err != nil {
				t.Fatal(err)
			}
			data, err := store.loadDataset(ctx, tx, tenant, exam)
			if err != nil || len(data.Grades) != 1 || data.Grades[0].AIAdopted != nil {
				t.Fatalf("suggestion reference %q: grades=%+v err=%v", ref, data.Grades, err)
			}
			var quality GradingQualityReport
			countGradeQuality(&quality, data.Grades)
			if quality.AIGradeCount != 1 || quality.AIAdoptionRate != (Metric{Reason: "no_ai_adoption_evidence"}) {
				t.Fatalf("suggestion reference %q: quality=%+v", ref, quality)
			}
		}
	})
	// 写入未提交的发布指针来验证接口确实使用同一事务。该连接池只有一个连接。
	t.Run("capture uses enqueue transaction", func(t *testing.T) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `UPDATE score_release_current SET release_id=$1 WHERE tenant_id=$2 AND exam_id=$3`, second, tenant, exam); err != nil {
			t.Fatal(err)
		}
		snapshot, err := store.CaptureExportSnapshotTx(ctx, tx, tenant, exam)
		if err != nil || snapshot.ReleaseID != second {
			t.Fatalf("transaction export snapshot=%+v error=%v", snapshot, err)
		}
	})
	exportSnapshot, err := store.CaptureExportSnapshot(ctx, tenant, exam)
	if err != nil || exportSnapshot.ReleaseID != first {
		t.Fatalf("initial export snapshot=%+v error=%v", exportSnapshot, err)
	}
	studentCtx := auth.WithUser(ctx, auth.User{ID: student, TenantID: tenant, Permissions: []string{"student:report:read"}, DataScope: map[string]any{"student_id": student}})
	request := func(callCtx context.Context) StudentReport {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/students/"+student+"/reports/"+exam, nil)
		r.SetPathValue("studentId", student)
		r.SetPathValue("examId", exam)
		w := httptest.NewRecorder()
		NewHandler(store, nil).StudentReport(w, r.WithContext(callCtx))
		var body struct {
			Report StudentReport `json:"report"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("report HTTP=%d %s", w.Code, w.Body.String())
		}
		return body.Report
	}
	hidden := request(studentCtx)
	newResult, err := scorerelease.NewPostgresStore(db, nil).StudentResult(studentCtx, tenant, exam, student)
	if err != nil || newResult.Questions != nil || newResult.TotalScore != hidden.TotalScore {
		t.Fatalf("new result and legacy report disagree on the hidden release: %+v %+v %v", newResult, hidden, err)
	}
	if hidden.TotalScore != 4 || len(hidden.Questions) != 0 || len(hidden.KnowledgeMastery) != 0 || len(hidden.TeacherFeedback) != 0 {
		t.Fatalf("hidden release leaked: %+v", hidden)
	}
	alternateExam := "{" + exam + "}"
	t.Run("legacy text predicates still match only canonical UUID", func(t *testing.T) {
		// 发布指针原本按 UUID 查找，明细原本按规范字符串筛选。不同写法必须仍能找到策略但没有明细。
		alternate, err := store.loadDataset(studentCtx, db, tenant, alternateExam)
		if err != nil || len(alternate.Submissions) != 0 || len(alternate.Grades) != 0 || alternate.ShowQuestionScores || alternate.ShowKnowledgeAnalysis || alternate.ShowFeedback {
			t.Fatalf("alternate exam spelling exposed published detail: %+v %v", alternate, err)
		}

		exec(`INSERT INTO answer_segment VALUES($1,$2,NULL)`, tenant, submission)
		exec(`INSERT INTO arbitration_task VALUES($1,$2,NULL)`, tenant, exam)
		exec(`INSERT INTO review_task VALUES($1,$2,'ai_low_confidence',NULL)`, tenant, exam)
		exec(`INSERT INTO ocr_task VALUES($1,$2,'failed',NULL)`, tenant, submission)
		exec(`INSERT INTO double_mark_session VALUES($1,$2,2,NULL),($1,$2,NULL,NULL)`, tenant, exam)
		q, err := store.GradingQuality(ctx, tenant, exam)
		if err != nil || q.TotalSegments != 1 || q.ArbitrationCount != 1 || q.LowConfidenceReviewCount != 1 || q.OCRTaskCount != 1 || q.OCRFailedCount != 1 || q.DoubleMarkSessionCount != 1 || q.AverageDoubleMarkDiff.Value != 2 || q.MaxDoubleMarkDiff.Value != 2 {
			t.Fatalf("canonical exam quality lost counts or included a null difference: %+v %v", q, err)
		}
		q, err = store.GradingQuality(ctx, tenant, alternateExam)
		if err != nil || q.TotalSegments != 0 || q.ArbitrationCount != 0 || q.LowConfidenceReviewCount != 0 || q.OCRTaskCount != 0 || q.OCRFailedCount != 0 || q.DoubleMarkSessionCount != 0 || q.AverageDoubleMarkDiff.Available || q.MaxDoubleMarkDiff.Available {
			t.Fatalf("alternate exam spelling matched quality rows: %+v %v", q, err)
		}
	})
	management := request(auth.WithUser(ctx, auth.User{ID: "admin", TenantID: tenant, Permissions: []string{"report:read"}}))
	if len(management.Questions) != 1 || len(management.KnowledgeMastery) != 1 || len(management.TeacherFeedback) != 1 {
		t.Fatalf("management lost authorized detail: %+v", management)
	}
	// 在首次解析 current 指针后提交另一个发布；真实后续 SQL 必须继续使用 first。
	queryer := &releaseSwitchQueryer{DB: db, switchCurrent: func() {
		if _, err := mutator.ExecContext(ctx, `UPDATE score_release_current SET release_id=$1 WHERE tenant_id=$2 AND exam_id=$3`, second, tenant, exam); err != nil {
			t.Fatal(err)
		}
	}}
	pinned, err := store.loadDataset(studentCtx, queryer, tenant, exam)
	if err != nil {
		t.Fatal(err)
	}
	oldReport := buildStudentReport(pinned, student)
	if !queryer.switched || oldReport.TotalScore != 4 || len(oldReport.Questions) != 0 || len(pinned.Grades) != 1 || pinned.Grades[0].Score != 4 {
		t.Fatalf("mixed two releases: %+v switched=%v", oldReport, queryer.switched)
	}
	var quality GradingQualityReport
	countGradeQuality(&quality, pinned.Grades)
	if quality.AIAdoptionRate != (Metric{Available: true, Value: 1, Numerator: 1, Denominator: 1}) {
		t.Fatalf("linked published adoption was lost: %+v", quality.AIAdoptionRate)
	}
	current, err := store.loadDataset(studentCtx, db, tenant, exam)
	if err != nil || len(current.Grades) != 1 || current.Grades[0].AIAdopted != nil {
		t.Fatalf("unrelated release reused prior adoption: %+v %v", current.Grades, err)
	}
	visible := request(studentCtx)
	if visible.TotalScore != 3 || len(visible.Questions) != 1 || visible.Questions[0].Score != 3 || len(visible.KnowledgeMastery) != 1 || len(visible.TeacherFeedback) != 1 {
		t.Fatalf("new release policy: %+v", visible)
	}
	// 生成任务时当前发布已经切换，导出仍使用排队时的题分。夹具省略旧报表和命令回执表，防止生成器依赖写入。
	var export bytes.Buffer
	actor := uuid.NewString()
	exportCount, err := store.WriteExportCSV(ctx, &export, tenant, exam, actor, exportSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&export).ReadAll()
	if err != nil || len(rows) < 3 || int64(len(rows)-1) != exportCount || rows[2][2] != "4.00" || !strings.Contains(rows[2][3], "actor="+actor) {
		t.Fatalf("pinned CSV rows=%v count=%d err=%v", rows, exportCount, err)
	}
	if count, err := store.WriteExportCSV(ctx, &export, tenant, uuid.NewString(), actor, exportSnapshot); !errors.Is(err, ErrNotFound) || count != 0 {
		t.Fatalf("cross-exam snapshot count=%d err=%v", count, err)
	}
	// 评分运行可能软删除来源终评。发布题分和反馈由快照保存，报告应继续展示这两项。
	exec(`UPDATE final_grade SET deleted_at=now() WHERE id=$1`, final)
	if out := request(studentCtx); out.TotalScore != 3 || len(out.Questions) != 1 || out.Questions[0].Score != 3 || len(out.TeacherFeedback) != 1 {
		t.Fatalf("published report lost frozen details after source deletion: %+v", out)
	}
	exec(`UPDATE final_grade SET deleted_at=NULL WHERE id=$1`, final)
	// 缺字段默认关闭；坏 current 指针必须拒绝，不能重用 legacy 分数或默认 true。
	exec(`UPDATE score_release SET visibility_policy='{}' WHERE id=$1`, second)
	if out := request(studentCtx); len(out.Questions) != 0 || len(out.KnowledgeMastery) != 0 || len(out.TeacherFeedback) != 0 {
		t.Fatalf("missing visibility keys opened details: %+v", out)
	}
	exec(`UPDATE score_release SET status='draft' WHERE id=$1`, second)
	if _, err := store.StudentReport(studentCtx, tenant, exam, student); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unpublished current pointer: %v", err)
	}
	exec(`DELETE FROM score_release WHERE id=$1`, second)
	if _, err := store.StudentReport(studentCtx, tenant, exam, student); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing current release: %v", err)
	}
	// 没有 current 指针的旧路径才兼容已发布且锁定的 submission_grade。
	exec(`DELETE FROM score_release_current`)
	exec(`INSERT INTO submission_grade VALUES($1,$2,$3,$4,'legacy',4,5,'published',true,clock_timestamp(),NULL)`, tenant, exam, submission, student)
	legacy := request(studentCtx)
	if legacy.TotalScore != 4 || len(legacy.Questions) != 1 || len(legacy.KnowledgeMastery) != 1 || len(legacy.TeacherFeedback) != 0 {
		t.Fatalf("legacy published compatibility: %+v", legacy)
	}
	alternateLegacy, err := store.StudentReport(studentCtx, tenant, alternateExam, student)
	if err != nil || alternateLegacy.TotalScore != 4 || len(alternateLegacy.Questions) != 1 {
		t.Fatalf("alternate exam spelling lost legacy native UUID behavior: %+v %v", alternateLegacy, err)
	}

	// 新旧公开题分同时存在时只选一条。相同创建时间和逆序 UUID 迫使报表采用写入序号。
	const firstFinal, latestFinal = "f0000000-0000-4000-8000-000000000001", "10000000-0000-4000-8000-000000000001"
	const insertFinal = `INSERT INTO final_grade (
  tenant_id,id,answer_segment_id,submission_id,question_id,question_no,score,max_score,source,exam_id,status,created_at,deleted_at
)
SELECT tenant_id,$2::uuid,answer_segment_id,submission_id,question_id,question_no,$3,max_score,source,exam_id,$4,created_at,$5
FROM final_grade WHERE id=$1::uuid`
	exec(insertFinal, final, firstFinal, 1, "published", nil)
	exec(insertFinal, final, latestFinal, 3, "locked", nil)
	exec(insertFinal, final, uuid.NewString(), 5, "pending_confirmation", nil)
	exec(insertFinal, final, uuid.NewString(), 0, "published", time.Now().UTC())
	assertLegacyQuestion := func(want float64) {
		t.Helper()
		out := request(studentCtx)
		if out.TotalScore != 4 || len(out.Questions) != 1 || out.Questions[0].Score != want {
			t.Fatalf("legacy report=%+v, want one question scored %v", out, want)
		}
		analysis, err := store.QuestionAnalysis(ctx, tenant, exam)
		if err != nil || len(analysis) != 1 || analysis[0].AverageScore != want {
			t.Fatalf("question analysis=%+v err=%v, want average %v", analysis, err, want)
		}
	}
	assertLegacyQuestion(3)
	exec(`UPDATE final_grade SET deleted_at=now() WHERE id=$1::uuid`, latestFinal)
	assertLegacyQuestion(1)

	// jsonb 保证语法正确，但数组不符合阅卷侧保存的答案对象结构。旧报告不能用它生成选项统计。
	exec(`INSERT INTO answer_segment_answer VALUES($1,$2,'[]',clock_timestamp(),NULL)`, tenant, segment)
	analysis, err := store.QuestionAnalysis(ctx, tenant, exam)
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) || analysis != nil {
		t.Fatalf("invalid answer payload was included in analysis: analysis=%v err=%v", analysis, err)
	}
	exec(`UPDATE answer_segment_answer SET answer_payload='null' WHERE answer_segment_id=$1`, segment)
	analysis, err = store.QuestionAnalysis(ctx, tenant, exam)
	if err != nil || len(analysis) != 1 || len(analysis[0].OptionDistribution) != 0 {
		t.Fatalf("legacy null answer payload should have no options: analysis=%v err=%v", analysis, err)
	}
	exec(`UPDATE answer_segment_answer SET answer_payload='{"selected_option":"A"}' WHERE answer_segment_id=$1`, segment)
	analysis, err = store.QuestionAnalysis(ctx, tenant, exam)
	if err != nil || len(analysis) != 1 || len(analysis[0].OptionDistribution) != 1 || analysis[0].OptionDistribution[0] != (OptionCount{Option: "A", Count: 1}) {
		t.Fatalf("repaired answer payload did not restore analysis: analysis=%v err=%v", analysis, err)
	}
	t.Log("pinned release visibility and legacy public final selection passed")
}

type releaseSwitchQueryer struct {
	*sql.DB
	switchCurrent func()
	switched      bool
}

func (q *releaseSwitchQueryer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	row := q.DB.QueryRowContext(ctx, query, args...)
	if !q.switched && strings.Contains(query, "FROM score_release_current") {
		q.switched = true
		q.switchCurrent()
	}
	return row
}

var _ reportQueryer = (*releaseSwitchQueryer)(nil)
