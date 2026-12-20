package report

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	database "edugrade-enterprise/services/api-gateway/internal/db"
)

type PostgresStore struct {
	db *sql.DB
}

func NewPostgresStore(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

func (s *PostgresStore) StudentReport(ctx context.Context, tenantID string, examID string, studentID string) (StudentReport, error) {
	data, err := s.loadDataset(ctx, s.db, tenantID, examID)
	if err != nil {
		return StudentReport{}, err
	}
	return buildStudentReport(data, studentID), nil
}

func (s *PostgresStore) Overview(ctx context.Context, tenantID string, examID string) (OverviewReport, error) {
	data, err := s.loadDataset(ctx, s.db, tenantID, examID)
	if err != nil {
		return OverviewReport{}, err
	}
	return buildOverview(data), nil
}

func (s *PostgresStore) ClassReports(ctx context.Context, tenantID string, examID string) ([]ClassReport, error) {
	data, err := s.loadDataset(ctx, s.db, tenantID, examID)
	if err != nil {
		return nil, err
	}
	return buildClassReports(data), nil
}

func (s *PostgresStore) QuestionAnalysis(ctx context.Context, tenantID string, examID string) ([]QuestionAnalysis, error) {
	data, err := s.loadDataset(ctx, s.db, tenantID, examID)
	if err != nil {
		return nil, err
	}
	return buildQuestionAnalysis(data), nil
}

func (s *PostgresStore) GradingQuality(ctx context.Context, tenantID string, examID string) (GradingQualityReport, error) {
	data, err := s.loadDataset(ctx, s.db, tenantID, examID)
	if err != nil {
		return GradingQualityReport{}, err
	}
	return s.loadQuality(ctx, s.db, tenantID, examID, data)
}

func (s *PostgresStore) Export(ctx context.Context, tenantID string, examID string, actorID string) (ExportResult, error) {
	result, err := s.exportOnce(ctx, tenantID, examID, actorID)
	if err != nil && commandreceipt.ID(ctx) != "" && isUniqueViolation(err) {
		// 可重复读事务可能先建立快照，再等待同一命令的 advisory lock；旧快照看不到胜者回执，
		// 但唯一索引会使插入失败。事务已回滚后重新取一次快照即可安全返回不可变回执。
		return s.exportOnce(ctx, tenantID, examID, actorID)
	}
	return result, err
}

// CaptureExportSnapshot 读取已授权考试的当前发布版本，供调用方写入首次导出任务。
func (s *PostgresStore) CaptureExportSnapshot(ctx context.Context, tenantID, examID string) (ExportSnapshot, error) {
	releaseID, _, err := reportRelease(ctx, s.db, tenantID, examID, nil)
	return ExportSnapshot{ReleaseID: releaseID}, err
}

// CaptureExportSnapshotTx 在首次导出入队事务中读取已授权考试的当前发布版本。
// 调用方负责租户作用域、命令锁以及事务的提交或回滚。
func (s *PostgresStore) CaptureExportSnapshotTx(ctx context.Context, tx *sql.Tx, tenantID, examID string) (ExportSnapshot, error) {
	if tx == nil {
		return ExportSnapshot{}, ErrInvalidInput
	}
	releaseID, _, err := reportRelease(ctx, tx, tenantID, examID, nil)
	return ExportSnapshot{ReleaseID: releaseID}, err
}

// WriteExportCSV 使用已授权的租户、考试和排队时的发布版本导出报表。
// 旧式成绩和运行质量指标在生成时读取。整个导出使用同一只读数据库快照。
// 返回的行数不含表头。调用方持有产物与命令回执，任一步失败时须丢弃输出。
func (s *PostgresStore) WriteExportCSV(ctx context.Context, out io.Writer, tenantID, examID, actorID string, snapshot ExportSnapshot) (int64, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	result, err := s.writeExportCSVTx(ctx, tx, out, tenantID, examID, actorID, &snapshot)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int64(result.RowCount), nil
}

func (s *PostgresStore) exportOnce(ctx context.Context, tenantID string, examID string, actorID string) (ExportResult, error) {
	// CSV 和持久回执必须描述同一数据库快照；下面所有读取都使用此事务，不能改用 s.db，
	// 否则单连接池可能死锁，也会把不同提交点的数据拼在一起。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return ExportResult{}, err
	}
	defer tx.Rollback()
	var replay ExportResult
	identity := commandreceipt.Identity{TenantID: tenantID, ActorID: actorID, Operation: "report.export", TargetID: examID}
	if found, err := commandreceipt.Load(ctx, tx, identity, nil, &replay); err != nil || found {
		return replay, err
	}
	var content bytes.Buffer
	result, err := s.writeExportCSVTx(ctx, tx, &content, tenantID, examID, actorID, nil)
	if err != nil {
		return ExportResult{}, err
	}
	result.Content = content.Bytes()
	reportData, err := json.Marshal(map[string]any{
		"row_count":    result.RowCount,
		"watermark":    result.Watermark,
		"content_type": result.ContentType,
	})
	if err != nil {
		return ExportResult{}, fmt.Errorf("encode report export metadata: %w", err)
	}
	err = tx.QueryRowContext(ctx, `
INSERT INTO report (tenant_id, exam_id, report_type, scope_type, status, data, generated_by, generated_at)
VALUES ($1, $2::uuid, 'export', 'exam', 'succeeded', $3, $4::uuid, now())
RETURNING id::text
`, tenantID, examID, reportData, actorID).Scan(&result.ReportID)
	if err != nil {
		return ExportResult{}, err
	}
	if err := commandreceipt.Save(ctx, tx, identity, nil, result); err != nil {
		return ExportResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ExportResult{}, err
	}
	return result, nil
}

func (s *PostgresStore) writeExportCSVTx(ctx context.Context, tx *sql.Tx, out io.Writer, tenantID, examID, actorID string, snapshot *ExportSnapshot) (ExportResult, error) {
	data, err := s.loadDatasetForExportSnapshot(ctx, tx, tenantID, examID, snapshot)
	if err != nil {
		return ExportResult{}, err
	}
	quality, err := s.loadQuality(ctx, tx, tenantID, examID, data)
	if err != nil {
		return ExportResult{}, err
	}
	return writeExportCSV(out, tenantID, examID, actorID, buildOverview(data), buildClassReports(data), buildQuestionAnalysis(data), quality)
}

type sqlStateError interface {
	SQLState() string
}

func isUniqueViolation(err error) bool {
	var state sqlStateError
	return errors.As(err, &state) && state.SQLState() == "23505"
}

type reportQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func reportRelease(ctx context.Context, q reportQueryer, tenantID, examID string, snapshot *ExportSnapshot) (string, []byte, error) {
	var releaseID string
	var releaseStatus sql.NullString
	var visibility []byte
	var err error
	if snapshot != nil {
		if snapshot.ReleaseID == "" {
			return "", nil, nil
		}
		// 新版本可能已发布。固定的旧发布必须仍在同一租户和考试，查不到时拒绝回退。
		err = q.QueryRowContext(ctx, `
SELECT id::text,status,visibility_policy FROM score_release
WHERE tenant_id=$1::uuid AND exam_id=$2::uuid AND id=$3::uuid
`, tenantID, examID, snapshot.ReleaseID).Scan(&releaseID, &releaseStatus, &visibility)
	} else {
		err = q.QueryRowContext(ctx, `
SELECT current_release.release_id::text, release.status, release.visibility_policy
FROM score_release_current current_release
LEFT JOIN score_release release ON release.tenant_id=current_release.tenant_id
  AND release.id=current_release.release_id AND release.exam_id=current_release.exam_id
WHERE current_release.tenant_id=$1::uuid AND current_release.exam_id=$2::uuid
`, tenantID, examID).Scan(&releaseID, &releaseStatus, &visibility)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if snapshot != nil {
			return "", nil, ErrNotFound
		}
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	// 当前指针存在但快照不可用时拒绝读取，不能回退旧发布或恢复默认可见性。
	if !releaseStatus.Valid || releaseStatus.String != "published" {
		return "", nil, ErrNotFound
	}
	return releaseID, visibility, nil
}

func (s *PostgresStore) loadDataset(ctx context.Context, q reportQueryer, tenantID string, examID string) (dataset, error) {
	return s.loadDatasetForExportSnapshot(ctx, q, tenantID, examID, nil)
}

func (s *PostgresStore) loadDatasetForExportSnapshot(ctx context.Context, q reportQueryer, tenantID, examID string, snapshot *ExportSnapshot) (dataset, error) {
	// 汇总、题分和策略使用同一个不可变 release ID，读取过程中更改 current 指针不会混入新分数。
	data := dataset{ExamID: examID, ShowQuestionScores: true, ShowKnowledgeAnalysis: true, ShowFeedback: true}
	releaseID, visibility, err := reportRelease(ctx, q, tenantID, examID, snapshot)
	if err != nil {
		return dataset{}, err
	}
	hasRelease := releaseID != ""
	if hasRelease {
		var policy struct {
			ShowQuestionScores    bool `json:"show_question_scores"`
			ShowKnowledgeAnalysis bool `json:"show_knowledge_analysis"`
			ShowFeedback          bool `json:"show_feedback"`
		}
		if err := json.Unmarshal(visibility, &policy); err != nil {
			return dataset{}, err
		}
		data.ShowQuestionScores, data.ShowKnowledgeAnalysis, data.ShowFeedback = policy.ShowQuestionScores, policy.ShowKnowledgeAnalysis, policy.ShowFeedback
	}
	data = studentReportAudience(ctx, data)
	subArgs := []any{tenantID, examID}
	gradeArgs := []any{tenantID, examID}
	if hasRelease {
		examFilter := reportExamFilter(examID)
		subArgs = []any{tenantID, examFilter, releaseID}
		gradeArgs = []any{tenantID, examFilter, releaseID, data.ShowFeedback}
	}
	subQuery := `
SELECT item.submission_id::text, COALESCE(item.student_id::text, ''), COALESCE(st.class_id::text, ''),
  COALESCE(sc.name, ''), COALESCE(NULLIF(sub.candidate_no,''),sub.id::text), item.total_score::float8, item.max_score::float8
FROM score_release release
JOIN score_release_item item ON item.tenant_id=release.tenant_id AND item.release_id=release.id
JOIN submission sub ON sub.tenant_id=item.tenant_id AND sub.id=item.submission_id AND sub.deleted_at IS NULL
LEFT JOIN student st ON st.tenant_id = item.tenant_id AND st.id = item.student_id AND st.deleted_at IS NULL
LEFT JOIN school_class sc ON sc.tenant_id = st.tenant_id AND sc.id = st.class_id AND sc.deleted_at IS NULL
WHERE release.tenant_id = $1 AND release.exam_id = $2::uuid AND release.id=$3::uuid AND release.status='published'
ORDER BY sub.candidate_no, sub.id
`
	if !hasRelease {
		// 旧考试通过 submission_grade 发布，没有 score_release 快照；保留已发布分数，
		// 但不能把之后新增的 AI 或人工评语挂到这些已发布事实。
		subQuery = `
SELECT sg.submission_id::text, COALESCE(sg.student_id::text, ''), COALESCE(st.class_id::text, ''),
  COALESCE(sc.name, ''), sg.anonymous_code, sg.total_score::float8, sg.max_score::float8
FROM submission_grade sg
LEFT JOIN student st ON st.tenant_id=sg.tenant_id AND st.id=sg.student_id AND st.deleted_at IS NULL
LEFT JOIN school_class sc ON sc.tenant_id=st.tenant_id AND sc.id=st.class_id AND sc.deleted_at IS NULL
WHERE sg.tenant_id=$1::uuid AND sg.exam_id=$2::uuid AND sg.status='published' AND sg.locked AND sg.deleted_at IS NULL
ORDER BY sg.anonymous_code`
	}
	subRows, err := q.QueryContext(ctx, subQuery, subArgs...)
	if err != nil {
		return dataset{}, err
	}
	defer subRows.Close()
	for subRows.Next() {
		var sub submissionRecord
		if err := subRows.Scan(&sub.ID, &sub.StudentID, &sub.ClassID, &sub.ClassName, &sub.AnonymousCode, &sub.TotalScore, &sub.MaxScore); err != nil {
			return dataset{}, err
		}
		data.Submissions = append(data.Submissions, sub)
	}
	if err := subRows.Err(); err != nil {
		return dataset{}, err
	}
	if err := subRows.Close(); err != nil {
		return dataset{}, err
	}
	// 题分和反馈来自绑定的发布快照，学生仍受该快照的 show_feedback 控制。
	// 来源终评软删除后，报告继续展示快照。依赖来源答题区的附加数据只在终评仍可用时查询。
	// 采纳证据只把规范小写的建议 ID 转为 UUID 去查主键。历史坏值或其他写法仍视为缺少证据，不计入采纳率。
	gradeQuery := `
SELECT released_question.submission_id::text, COALESCE(item.student_id::text, ''), COALESCE(st.class_id::text, ''),
  COALESCE(sc.name, ''), released_question.question_id::text, released_question.question_no, q.question_type, COALESCE(fg.answer_segment_id::text, ''),
  released_question.score::float8, released_question.max_score::float8, released_question.source_type, q.knowledge_points,
  COALESCE(ans.answer_payload, '{}'::jsonb),
  ag.suggested_score::float8, hg.score::float8, adoption.accepted,
  CASE WHEN $4::boolean
    THEN NULLIF(BTRIM(released_question.student_explanation->>'feedback'), '') ELSE NULL END
FROM score_release release
JOIN score_release_item item ON item.tenant_id=release.tenant_id AND item.release_id=release.id
JOIN score_release_question released_question ON released_question.tenant_id=item.tenant_id AND released_question.release_id=item.release_id AND released_question.submission_id=item.submission_id
LEFT JOIN final_grade fg ON fg.tenant_id=released_question.tenant_id AND fg.id=released_question.final_grade_id AND fg.deleted_at IS NULL
LEFT JOIN student st ON st.tenant_id = item.tenant_id AND st.id = item.student_id AND st.deleted_at IS NULL
LEFT JOIN school_class sc ON sc.tenant_id = st.tenant_id AND sc.id = st.class_id AND sc.deleted_at IS NULL
JOIN question q ON q.tenant_id = released_question.tenant_id AND q.id = released_question.question_id AND q.deleted_at IS NULL
LEFT JOIN LATERAL (
  SELECT answer_payload
  FROM answer_segment_answer
  WHERE tenant_id = fg.tenant_id AND answer_segment_id = fg.answer_segment_id AND deleted_at IS NULL
  ORDER BY created_at DESC
  LIMIT 1
) ans ON true
LEFT JOIN LATERAL (
  SELECT suggested_score
  FROM ai_grade
  WHERE tenant_id = fg.tenant_id AND answer_segment_id = fg.answer_segment_id AND deleted_at IS NULL AND status = 'succeeded'
    AND grader_type = 'llm_subjective' AND NOT mock AND delivery_mode IN ('teacher_review','teacher_suggestion')
    AND created_at <= release.published_at
  ORDER BY created_at DESC, id DESC
  LIMIT 1
) ag ON true
LEFT JOIN LATERAL (
  SELECT id, review_task_id, created_at, score
  FROM human_grade
  WHERE tenant_id = released_question.tenant_id AND id = released_question.source_id
    AND released_question.source_type = 'single_review' AND deleted_at IS NULL
  LIMIT 1
) hg ON true
LEFT JOIN LATERAL (
  SELECT (fact.evidence->'ai_adoption'->'accepted') = 'true'::jsonb AS accepted
  FROM question_grade fact
  JOIN ai_grade suggestion ON suggestion.tenant_id = fact.tenant_id AND suggestion.answer_segment_id = fact.answer_segment_id
    AND suggestion.id = CASE
      WHEN (fact.evidence->'ai_adoption'->>'ai_grade_id') COLLATE "C" ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
      THEN (fact.evidence->'ai_adoption'->>'ai_grade_id')::uuid END
    AND suggestion.deleted_at IS NULL AND suggestion.status = 'succeeded'
    AND suggestion.grader_type = 'llm_subjective' AND NOT suggestion.mock
    AND suggestion.delivery_mode IN ('teacher_review','teacher_suggestion') AND suggestion.created_at <= hg.created_at
  WHERE fact.tenant_id = fg.tenant_id AND fact.answer_segment_id = fg.answer_segment_id AND fact.review_task_id = hg.review_task_id
    AND fact.source = 'human' AND fact.deleted_at IS NULL AND fact.evidence->>'human_grade_id' = hg.id::text
    AND jsonb_typeof(fact.evidence->'ai_adoption'->'accepted') = 'boolean'
  ORDER BY fact.version DESC LIMIT 1
) adoption ON true
WHERE release.tenant_id = $1 AND release.exam_id = $2::uuid AND release.id=$3::uuid AND release.status='published'
ORDER BY released_question.question_no, released_question.id
`
	if !hasRelease {
		// 兼容路径只在历史公开成绩中按答题区取最新一条，待确认的版本不能覆盖已公开内容。
		gradeQuery = `WITH latest_final AS (
  SELECT DISTINCT ON (answer_segment_id) * FROM final_grade
  WHERE tenant_id=$1::uuid AND exam_id=$2::uuid AND deleted_at IS NULL AND status IN ('published','locked')
  ORDER BY answer_segment_id, grade_sequence DESC, created_at DESC, id DESC
)
SELECT fg.submission_id::text, COALESCE(sg.student_id::text,''), COALESCE(st.class_id::text,''),
  COALESCE(sc.name,''), fg.question_id::text, fg.question_no, question.question_type, fg.answer_segment_id::text,
  fg.score::float8, fg.max_score::float8, fg.source, question.knowledge_points,
  COALESCE(ans.answer_payload,'{}'::jsonb), ag.suggested_score::float8, hg.score::float8, NULL::boolean, NULL::text
FROM latest_final fg
JOIN submission_grade sg ON sg.tenant_id=fg.tenant_id AND sg.submission_id=fg.submission_id AND sg.deleted_at IS NULL
LEFT JOIN student st ON st.tenant_id=sg.tenant_id AND st.id=sg.student_id AND st.deleted_at IS NULL
LEFT JOIN school_class sc ON sc.tenant_id=st.tenant_id AND sc.id=st.class_id AND sc.deleted_at IS NULL
JOIN question ON question.tenant_id=fg.tenant_id AND question.id=fg.question_id AND question.deleted_at IS NULL
LEFT JOIN LATERAL (
  SELECT answer_payload FROM answer_segment_answer WHERE tenant_id=fg.tenant_id AND answer_segment_id=fg.answer_segment_id AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1
) ans ON true
LEFT JOIN LATERAL (
  SELECT suggested_score FROM ai_grade WHERE tenant_id=fg.tenant_id AND answer_segment_id=fg.answer_segment_id AND deleted_at IS NULL AND status='succeeded'
    AND grader_type='llm_subjective' AND NOT mock AND delivery_mode IN ('teacher_review','teacher_suggestion') AND created_at<=sg.published_at
  ORDER BY created_at DESC,id DESC LIMIT 1
) ag ON true
LEFT JOIN LATERAL (
  SELECT score FROM human_grade WHERE tenant_id=fg.tenant_id AND answer_segment_id=fg.answer_segment_id AND deleted_at IS NULL AND created_at<=sg.published_at ORDER BY created_at DESC,id DESC LIMIT 1
) hg ON true
WHERE sg.status='published' AND sg.locked
ORDER BY fg.question_no, fg.grade_sequence DESC, fg.created_at DESC, fg.id DESC`
	}
	rows, err := q.QueryContext(ctx, gradeQuery, gradeArgs...)
	if err != nil {
		return dataset{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var record gradeRecord
		var knowledgeRaw []byte
		var payloadRaw []byte
		var aiScore sql.NullFloat64
		var aiAdopted sql.NullBool
		var humanScore sql.NullFloat64
		var publishedFeedback sql.NullString
		if err := rows.Scan(
			&record.SubmissionID,
			&record.StudentID,
			&record.ClassID,
			&record.ClassName,
			&record.QuestionID,
			&record.QuestionNo,
			&record.QuestionType,
			&record.AnswerSegmentID,
			&record.Score,
			&record.MaxScore,
			&record.Source,
			&knowledgeRaw,
			&payloadRaw,
			&aiScore,
			&humanScore,
			&aiAdopted,
			&publishedFeedback,
		); err != nil {
			return dataset{}, err
		}
		record.KnowledgePoints = parseStringList(knowledgeRaw)
		// 阅卷侧保存 JSON 对象；解析异常时没有完整答案，不能用部分字段计算选项分布。
		if len(payloadRaw) > 0 {
			if err := json.Unmarshal(payloadRaw, &record.AnswerPayload); err != nil {
				return dataset{}, fmt.Errorf("decode report answer payload: %w", err)
			}
		}
		if aiScore.Valid {
			value := aiScore.Float64
			record.AIScore = &value
		}
		if aiAdopted.Valid {
			value := aiAdopted.Bool
			record.AIAdopted = &value
		}
		if humanScore.Valid {
			value := humanScore.Float64
			record.HumanScore = &value
		}
		if publishedFeedback.Valid {
			record.TeacherFeedback = append(record.TeacherFeedback, FeedbackItem{QuestionID: record.QuestionID, QuestionNo: record.QuestionNo, Source: "published_release", Text: strings.TrimSpace(publishedFeedback.String)})
		}
		data.Grades = append(data.Grades, record)
	}
	return data, rows.Err()
}

// 仅用于原先按 UUID 文本匹配的必填条件。非规范写法传 NULL，等值比较仍查不到行。
func reportExamFilter(examID string) any {
	if !database.IsCanonicalUUID(examID) {
		return nil
	}
	return examID
}

func (s *PostgresStore) loadQuality(ctx context.Context, q reportQueryer, tenantID string, examID string, data dataset) (GradingQualityReport, error) {
	out := GradingQualityReport{ExamID: examID}
	examFilter := reportExamFilter(examID)
	var err error
	out.TotalSegments, err = scalarCount(ctx, q, `SELECT COUNT(*) FROM answer_segment seg
JOIN submission sub ON sub.tenant_id = seg.tenant_id AND sub.id = seg.submission_id AND sub.deleted_at IS NULL
WHERE seg.tenant_id = $1 AND sub.exam_id = $2::uuid AND seg.deleted_at IS NULL`, tenantID, examFilter)
	if err != nil {
		return GradingQualityReport{}, err
	}
	countGradeQuality(&out, data.Grades)
	out.ArbitrationCount, err = scalarCount(ctx, q, `SELECT COUNT(*) FROM arbitration_task WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL`, tenantID, examFilter)
	if err != nil {
		return GradingQualityReport{}, err
	}
	out.LowConfidenceReviewCount, err = scalarCount(ctx, q, `SELECT COUNT(*) FROM review_task WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL AND source IN ('ai_low_confidence', 'ocr_low_confidence')`, tenantID, examFilter)
	if err != nil {
		return GradingQualityReport{}, err
	}
	out.OCRTaskCount, err = scalarCount(ctx, q, `SELECT COUNT(*) FROM ocr_task ot
JOIN submission sub ON sub.tenant_id = ot.tenant_id AND sub.id = ot.submission_id AND sub.deleted_at IS NULL
WHERE ot.tenant_id = $1 AND sub.exam_id = $2::uuid AND ot.deleted_at IS NULL`, tenantID, examFilter)
	if err != nil {
		return GradingQualityReport{}, err
	}
	out.OCRFailedCount, err = scalarCount(ctx, q, `SELECT COUNT(*) FROM ocr_task ot
JOIN submission sub ON sub.tenant_id = ot.tenant_id AND sub.id = ot.submission_id AND sub.deleted_at IS NULL
WHERE ot.tenant_id = $1 AND sub.exam_id = $2::uuid AND ot.deleted_at IS NULL AND ot.status = 'failed'`, tenantID, examFilter)
	if err != nil {
		return GradingQualityReport{}, err
	}
	out.OCRFailureRate = metric(out.OCRFailedCount, out.OCRTaskCount, "no_ocr_tasks")
	var avgDiff sql.NullFloat64
	var maxDiff sql.NullFloat64
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*), AVG(score_difference)::float8, MAX(score_difference)::float8 FROM double_mark_session WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL AND score_difference IS NOT NULL`, tenantID, examFilter).Scan(&out.DoubleMarkSessionCount, &avgDiff, &maxDiff); err != nil {
		return GradingQualityReport{}, err
	}
	if out.DoubleMarkSessionCount == 0 {
		out.AverageDoubleMarkDiff = Metric{Available: false, Reason: "no_double_mark_sessions"}
		out.MaxDoubleMarkDiff = Metric{Available: false, Reason: "no_double_mark_sessions"}
	} else {
		out.AverageDoubleMarkDiff = Metric{Available: true, Value: round2(avgDiff.Float64), Denominator: out.DoubleMarkSessionCount}
		out.MaxDoubleMarkDiff = Metric{Available: true, Value: round2(maxDiff.Float64), Denominator: out.DoubleMarkSessionCount}
	}
	return out, nil
}

type countQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func scalarCount(ctx context.Context, q countQueryer, query string, args ...any) (int, error) {
	var count int
	if err := q.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return count, nil
}
