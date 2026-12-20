package review

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/segment"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// 用单连接和真实 SQL 计数，避免只验证返回内容而漏过逐题查任务、标签或裁图。
func TestPostgresGradingGroupNavigationQueryCountAndIdentity(t *testing.T) {
	f := newSubjectAssignmentFixture(t)
	f.exec(`CREATE TABLE page_registration_run AS TABLE public.page_registration_run WITH NO DATA;
        CREATE TABLE page_registration_correction AS TABLE public.page_registration_correction WITH NO DATA`)
	cfg, err := pgx.ParseConfig(os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	var schema string
	if err := f.db.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["search_path"] = schema
	var trace batchAssignmentStatementCount
	cfg.Tracer = &trace
	database := stdlib.OpenDB(*cfg)
	defer database.Close()
	database.SetMaxOpenConns(1)
	store := NewPostgresStore(database)
	imageReader := segment.NewImageService(segment.NewPostgresStore(database), nil, nil, nil)
	handler := NewHandler(store, nil, imageReader, nil)
	exam, submissionID, page, registration, reviewer := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.insert("exam", map[string]any{"id": exam, "tenant_id": f.tenant, "school_id": f.school, "subject": "math", "name": "queue"})
	f.insert("submission", map[string]any{"id": submissionID, "tenant_id": f.tenant, "exam_id": exam})
	const total = 20
	questions := make([]string, total)
	for i := range questions {
		questions[i] = uuid.NewString()
	}
	group := &segment.GradingGroupCrop{ID: "group", QuestionIDs: questions, FileAssetID: uuid.NewString(), SHA256: strings.Repeat("a", 64),
		NormalizedBBox: map[string]float64{"x": 0, "y": 0, "width": 1, "height": 1}, PixelBBox: map[string]float64{"x": 0, "y": 0, "width": 800, "height": 600}}
	var anchor ReviewTask
	taskIDs, segmentIDs := make([]string, total), make([]string, total)
	add := func(i int) {
		taskID, segmentID := uuid.NewString(), uuid.NewString()
		taskIDs[i], segmentIDs[i] = taskID, segmentID
		no := fmt.Sprint(i + 1)
		f.insert("answer_segment", map[string]any{"id": segmentID, "tenant_id": f.tenant, "submission_id": submissionID, "submission_page_id": page, "question_id": questions[i], "question_no": no,
			"registration_run_id": registration, "processing_status": "completed", "normalized_bbox": map[string]any{"x": 0.1, "y": 0.2, "width": 0.2, "height": 0.3, "grading_group": group}})
		now := time.Date(2026, 10, 2, 6, 25, 0, 0, time.UTC)
		f.insert("review_task", map[string]any{"id": taskID, "tenant_id": f.tenant, "exam_id": exam, "question_id": questions[i], "question_no": no, "answer_segment_id": segmentID, "submission_id": submissionID,
			"anonymous_code": "fixture", "source": "manual", "assigned_to": reviewer, "priority": 1, "created_at": now, "updated_at": now, "status": "assigned", "reason_code": "", "return_reason": "", "revision": i + 1, "grade_round": "first_mark", "created_by": f.manager})
		if i == 0 {
			var err error
			anchor, err = store.GetTask(t.Context(), f.tenant, taskID)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(want []string) int {
		t.Helper()
		trace.statements = 0
		got := handler.gradingGroupTaskRefs(t.Context(), f.tenant, reviewer, anchor, group)
		if len(got) != len(want) {
			t.Fatalf("expected %d tasks, got %+v", len(want), got)
		}
		for i, id := range want {
			if got[i].ID != id || got[i].QuestionID != questions[i] || got[i].Revision != int64(i+1) || got[i].QuestionNo != fmt.Sprint(i+1) {
				t.Fatalf("task %d: %+v", i, got[i])
			}
		}
		t.Logf("visible=%d queries=%d", len(want), trace.statements)
		return trace.statements
	}
	add(0)
	add(1)
	small := read(taskIDs[:2])
	for i := 2; i < total; i++ {
		add(i)
	}
	large := read(taskIDs)
	// 同名整区仍须核对配准、教师、轮次、资产和完整裁剪框。坏行不应让其他合法子题消失。
	f.exec("UPDATE answer_segment SET registration_run_id=$2 WHERE id=$1", segmentIDs[19], uuid.NewString())
	f.exec("UPDATE review_task SET assigned_to=$2 WHERE id=$1", taskIDs[18], uuid.NewString())
	f.exec("UPDATE review_task SET grade_round='second_mark' WHERE id=$1", taskIDs[17])
	f.exec(`UPDATE answer_segment SET normalized_bbox=jsonb_set(normalized_bbox,'{grading_group,sha256}',to_jsonb($2::text)) WHERE id=$1`, segmentIDs[16], strings.Repeat("b", 64))
	f.exec(`UPDATE answer_segment SET normalized_bbox=normalized_bbox-'x' WHERE id=$1`, segmentIDs[15])
	read(taskIDs[:15])
	f.exec("UPDATE review_task SET assigned_to=$2 WHERE id=$1", anchor.ID, uuid.NewString())
	read(nil)
	if large != small || large > 3 {
		t.Fatalf("navigation SQL grew with group size: 2 tasks=%d, 20 tasks=%d", small, large)
	}
}
