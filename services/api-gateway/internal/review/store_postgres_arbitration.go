package review

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func (s *PostgresStore) CreateArbitrationTask(ctx context.Context, tenantID string, actorID string, input CreateArbitrationTaskInput) (ArbitrationTask, error) {
	input.DoubleMarkSessionID = stringsTrim(input.DoubleMarkSessionID)
	input.AssignedTo = stringsTrim(input.AssignedTo)
	input.DifferenceReason = stringsTrim(input.DifferenceReason)
	if input.DoubleMarkSessionID == "" {
		return ArbitrationTask{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ArbitrationTask{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockScoringRunForSessionTx(ctx, tx, tenantID, input.DoubleMarkSessionID); err != nil {
		return ArbitrationTask{}, err
	}
	session, err := s.getSessionTx(ctx, tx, tenantID, input.DoubleMarkSessionID, true)
	if err != nil {
		return ArbitrationTask{}, err
	}
	if session.ArbitrationTaskID != "" || session.Status == "cancelled" {
		return ArbitrationTask{}, ErrInvalidTransition
	}
	first, firstOK, err := s.latestGradeTx(ctx, tx, tenantID, session.FirstReviewTaskID)
	if err != nil {
		return ArbitrationTask{}, err
	}
	second, secondOK, err := s.latestGradeTx(ctx, tx, tenantID, session.SecondReviewTaskID)
	if err != nil {
		return ArbitrationTask{}, err
	}
	if !firstOK || !secondOK {
		return ArbitrationTask{}, ErrInvalidTransition
	}
	diff := doubleMarkScoreDifference(first.Score, second.Score)
	if diff <= session.Threshold {
		return ArbitrationTask{}, ErrInvalidTransition
	}
	allowSameArbitrator, err := s.arbitrationAllowsSameReviewerTx(ctx, tx, tenantID, session)
	if err != nil {
		return ArbitrationTask{}, err
	}
	task, err := s.createArbitrationTaskTx(ctx, tx, tenantID, actorID, session, ArbitrationTask{
		FirstScore: first.Score, SecondScore: second.Score, DifferenceReason: input.DifferenceReason,
		AssignedTo: input.AssignedTo, AllowSameArbitrator: allowSameArbitrator,
	})
	if err != nil {
		return ArbitrationTask{}, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE double_mark_session
SET status = 'needs_arbitration', score_difference = $3, arbitration_task_id = $4::uuid, updated_at = now()
WHERE tenant_id = $1 AND id = $2::uuid
`, tenantID, session.ID, diff, task.ID); err != nil {
		return ArbitrationTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return ArbitrationTask{}, err
	}
	return task, nil
}

func (s *PostgresStore) ListArbitrationTasks(ctx context.Context, tenantID string, filter ArbitrationFilter) ([]ArbitrationTask, error) {
	assignee, validAssignee := db.OptionalCanonicalUUIDFilter(filter.AssignedTo)
	exam, validExam := db.OptionalCanonicalUUIDFilter(filter.ExamID)
	if !validAssignee || !validExam {
		return []ArbitrationTask{}, nil
	}
	// 旧查询把空 actor 与未分派任务相匹配；非空无效 actor 不能走这条分支。
	matchUnassigned := filter.ScopeActorID == ""
	scopeActor, validScopeActor := db.OptionalCanonicalUUIDFilter(filter.ScopeActorID)
	if !validScopeActor {
		scopeActor = nil
	}
	cursor, validCursor := db.OptionalCanonicalUUIDFilter(filter.CursorID)
	cursorPredicate := `AND ($6::uuid IS NULL OR (created_at, id) < ($5, $6::uuid))`
	orderBy := `ORDER BY created_at DESC, id DESC`
	if !validCursor {
		// 旧游标可以携带任意非空文本；仅该兼容路径保留同时间记录的文本排序和比较。
		cursorPredicate = `AND (created_at < $5 OR (created_at = $5 AND id::text < $6))`
		orderBy = `ORDER BY created_at DESC, id::text DESC`
	}
	scopeMode := filter.ScopeMode
	if scopeMode == "" {
		scopeMode = "tenant"
	}
	rows, err := s.db.QueryContext(ctx, arbitrationSelect()+`
WHERE arbitration_task.tenant_id = $1 AND arbitration_task.deleted_at IS NULL
  AND ($2 = '' OR ($2 = 'active' AND status IN ('pending', 'assigned')) OR status = $2)
  AND ($3::uuid IS NULL OR assigned_to = $3::uuid)
  AND ($4::uuid IS NULL OR exam_id = $4::uuid)
  `+cursorPredicate+`
  AND (
    $8 IN ('platform', 'tenant')
    OR ($8 = 'school' AND EXISTS (SELECT 1 FROM exam e WHERE e.tenant_id = arbitration_task.tenant_id AND e.id = arbitration_task.exam_id AND e.school_id = ANY(string_to_array(NULLIF($9, ''), ',')::uuid[])))
    OR ($8 = 'class' AND exam_id = ANY(string_to_array(NULLIF($10, ''), ',')::uuid[]))
    OR ($8 = 'assigned' AND (assigned_to = $11::uuid OR ($13 AND assigned_to IS NULL) OR id = ANY(string_to_array(NULLIF($12, ''), ',')::uuid[])))
  )
`+orderBy+`
LIMIT NULLIF($7, 0)
`, tenantID, filter.Status, assignee, exam,
		filter.CursorCreatedAt, cursor, filter.Limit,
		scopeMode, strings.Join(db.CanonicalUUIDFilters(filter.ScopeSchoolIDs), ","), strings.Join(db.CanonicalUUIDFilters(filter.ScopeExamIDs), ","),
		scopeActor, strings.Join(db.CanonicalUUIDFilters(filter.ScopeTaskIDs), ","), matchUnassigned)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ArbitrationTask{}
	for rows.Next() {
		task, err := scanArbitration(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetArbitrationTask(ctx context.Context, tenantID string, id string) (ArbitrationTask, error) {
	if !db.IsCanonicalUUID(id) {
		return ArbitrationTask{}, ErrNotFound
	}
	task, err := scanArbitration(s.db.QueryRowContext(ctx, arbitrationSelect()+`
WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
`, tenantID, id))
	if err != nil {
		return ArbitrationTask{}, err
	}
	if task.Context.Question == nil || task.Context.Rubric == nil {
		// 历史记录仅保存作答摘要；补齐同租户、同片段的冻结标准，不读取最新可编辑题库。
		// Handler 继续按任务分配校验访问，补齐材料不会授予整场考试的管理权限。
		frozen, loadErr := s.loadContext(ctx, tenantID, task.AnswerSegmentID)
		if loadErr != nil {
			return ArbitrationTask{}, loadErr
		}
		materials := contextForArbitration(frozen)
		if task.Context.Question == nil {
			task.Context.Question = materials.Question
		}
		if task.Context.Rubric == nil {
			task.Context.Rubric = materials.Rubric
		}
	}
	return task, nil
}

func (s *PostgresStore) AssignArbitrationTask(ctx context.Context, tenantID string, id string, _ string, input AssignArbitrationTaskInput) (ArbitrationTask, error) {
	input.AssignedTo = stringsTrim(input.AssignedTo)
	if input.AssignedTo == "" || input.ExpectedRevision <= 0 {
		return ArbitrationTask{}, ErrInvalidInput
	}
	if !db.IsCanonicalUUID(id) {
		return ArbitrationTask{}, ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ArbitrationTask{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := lockScoringRunForArbitrationTx(ctx, tx, tenantID, id); err != nil {
		return ArbitrationTask{}, err
	}
	task, err := scanArbitration(tx.QueryRowContext(ctx, arbitrationSelect()+`
WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
FOR UPDATE
`, tenantID, id))
	if err != nil {
		return ArbitrationTask{}, err
	}
	if task.Status != "pending" && task.Status != "assigned" {
		return ArbitrationTask{}, ErrInvalidTransition
	}
	if task.Revision != input.ExpectedRevision {
		return ArbitrationTask{}, ErrRevisionConflict
	}
	if !arbitratorAllowed(task, input.AssignedTo) {
		return ArbitrationTask{}, ErrForbidden
	}
	if err := validateReviewAssigneeTx(ctx, tx, tenantID, task.ExamID, input.AssignedTo, "arbitration:work"); err != nil {
		return ArbitrationTask{}, err
	}
	task, err = scanArbitration(tx.QueryRowContext(ctx, `
UPDATE arbitration_task
SET assigned_to = $3::uuid, status = 'assigned', revision = revision + 1, updated_at = now()
WHERE tenant_id = $1 AND id = $2::uuid AND revision = $4
RETURNING id::text, tenant_id::text, double_mark_session_id::text, exam_id::text, question_id::text, question_no,
  answer_segment_id::text, submission_id::text, anonymous_code,
  first_reviewer_id::text, second_reviewer_id::text, first_score::float8, second_score::float8,
  score_difference::float8, difference_reason, status, COALESCE(assigned_to::text, ''),
  final_score::float8, reason, student_feedback, allow_same_arbitrator, context, revision, created_by::text, created_at, updated_at
`, tenantID, id, input.AssignedTo, input.ExpectedRevision))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ArbitrationTask{}, ErrRevisionConflict
		}
		return ArbitrationTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return ArbitrationTask{}, err
	}
	return task, nil
}

func (s *PostgresStore) SubmitArbitration(ctx context.Context, tenantID string, id string, arbitratorID string, input SubmitArbitrationInput) (ArbitrationTask, FinalGrade, error) {
	input.Reason = stringsTrim(input.Reason)
	input.StudentFeedback = stringsTrim(input.StudentFeedback)
	if input.Reason == "" || input.ExpectedRevision <= 0 {
		return ArbitrationTask{}, FinalGrade{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ArbitrationTask{}, FinalGrade{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var replay ArbitrationSubmitResult
	identity := commandreceipt.Identity{TenantID: tenantID, ActorID: arbitratorID, Operation: "review.arbitrate", TargetID: id}
	if found, err := commandreceipt.Load(ctx, tx, identity, input, &replay); err != nil || found {
		return replay.Task, replay.Grade, err
	}
	// 先按评分取消流程的锁序锁住父运行，再锁仲裁任务，避免取消与提交交叉写入。
	scoringRunID, task, session, err := s.prepareArbitrationSubmissionTx(ctx, tx, tenantID, id, arbitratorID, input)
	if err != nil {
		return ArbitrationTask{}, FinalGrade{}, err
	}
	finalGrade, err := s.insertFinalGradeTx(ctx, tx, tenantID, arbitratorID, session, FinalGrade{
		Score: input.FinalScore, Source: "arbitration", ArbitrationTaskID: task.ID, ResolutionStrategy: "arbitration",
	})
	if err != nil {
		return ArbitrationTask{}, FinalGrade{}, err
	}
	task, err = submitArbitrationTaskTx(ctx, tx, tenantID, id, arbitratorID, input)
	if err != nil {
		return ArbitrationTask{}, FinalGrade{}, err
	}
	if err := s.completeArbitrationSessionTx(ctx, tx, tenantID, arbitratorID, scoringRunID, session, &finalGrade); err != nil {
		return ArbitrationTask{}, FinalGrade{}, err
	}
	// 回执与终分、任务状态同一事务提交；响应丢失后可按命令 ID 找回本次结果。
	if err := commandreceipt.Save(ctx, tx, identity, input, ArbitrationSubmitResult{Task: task, Grade: finalGrade}); err != nil {
		return ArbitrationTask{}, FinalGrade{}, err
	}
	if err := tx.Commit(); err != nil {
		return ArbitrationTask{}, FinalGrade{}, err
	}
	return task, finalGrade, nil
}

func (s *PostgresStore) prepareArbitrationSubmissionTx(ctx context.Context, tx *sql.Tx, tenantID, id, arbitratorID string, input SubmitArbitrationInput) (sql.NullString, ArbitrationTask, DoubleMarkSession, error) {
	if !db.IsCanonicalUUID(id) {
		return sql.NullString{}, ArbitrationTask{}, DoubleMarkSession{}, ErrNotFound
	}
	scoringRunID, err := lockScoringRunForArbitrationTx(ctx, tx, tenantID, id)
	if err != nil {
		return scoringRunID, ArbitrationTask{}, DoubleMarkSession{}, err
	}
	task, err := scanArbitration(tx.QueryRowContext(ctx, arbitrationSelect()+`
WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
FOR UPDATE
`, tenantID, id))
	if err != nil {
		return scoringRunID, ArbitrationTask{}, DoubleMarkSession{}, err
	}
	if err := validateArbitrationSubmission(task, arbitratorID, input.ExpectedRevision); err != nil {
		return scoringRunID, ArbitrationTask{}, DoubleMarkSession{}, err
	}
	taskContext, err := s.loadContextTx(ctx, tx, tenantID, task.AnswerSegmentID)
	if err != nil {
		return scoringRunID, ArbitrationTask{}, DoubleMarkSession{}, err
	}
	if input.FinalScore < 0 || input.FinalScore > taskContext.Question.Score {
		return scoringRunID, ArbitrationTask{}, DoubleMarkSession{}, ErrInvalidInput
	}
	session, err := s.getSessionTx(ctx, tx, tenantID, task.DoubleMarkSessionID, true)
	return scoringRunID, task, session, err
}

func validateArbitrationSubmission(task ArbitrationTask, arbitratorID string, revision int64) error {
	if task.Status != "pending" && task.Status != "assigned" {
		return ErrInvalidTransition
	}
	if task.Revision != revision {
		return ErrRevisionConflict
	}
	// 必须先显式分配，再检查是否允许原阅卷人仲裁；有仲裁角色本身不等于拥有这项任务。
	if task.AssignedTo == "" || task.AssignedTo != arbitratorID {
		return ErrForbidden
	}
	if !arbitratorAllowed(task, arbitratorID) {
		return ErrForbidden
	}
	return nil
}

func submitArbitrationTaskTx(ctx context.Context, tx *sql.Tx, tenantID, id, arbitratorID string, input SubmitArbitrationInput) (ArbitrationTask, error) {
	task, err := scanArbitration(tx.QueryRowContext(ctx, `
UPDATE arbitration_task
SET assigned_to = $3::uuid, status = 'submitted', final_score = $4, reason = $5, student_feedback = $6,
    revision = revision + 1, updated_at = now()
WHERE tenant_id = $1 AND id = $2::uuid AND revision = $7
RETURNING id::text, tenant_id::text, double_mark_session_id::text, exam_id::text, question_id::text, question_no,
  answer_segment_id::text, submission_id::text, anonymous_code,
  first_reviewer_id::text, second_reviewer_id::text, first_score::float8, second_score::float8,
  score_difference::float8, difference_reason, status, COALESCE(assigned_to::text, ''),
  final_score::float8, reason, student_feedback, allow_same_arbitrator, context, revision, created_by::text, created_at, updated_at
`, tenantID, id, arbitratorID, input.FinalScore, input.Reason, input.StudentFeedback, input.ExpectedRevision))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ArbitrationTask{}, ErrRevisionConflict
		}
		return ArbitrationTask{}, err
	}
	return task, nil
}

// 终分写入成功后再完成会话和两名阅卷人的任务；评分运行统计也使用同一事务。
// 仲裁任务 ID 取自已插入终分的返回值，与本次提交时写入的任务关联一致。
func (s *PostgresStore) completeArbitrationSessionTx(ctx context.Context, tx *sql.Tx, tenantID, arbitratorID string, scoringRunID sql.NullString, session DoubleMarkSession, finalGrade *FinalGrade) error {
	if _, err := tx.ExecContext(ctx, `
UPDATE double_mark_session
SET status = 'arbitrated', final_grade_id = $3::uuid, arbitration_task_id = $4::uuid, updated_at = now()
WHERE tenant_id = $1 AND id = $2::uuid
`, tenantID, session.ID, finalGrade.ID, finalGrade.ArbitrationTaskID); err != nil {
		return err
	}
	if err := s.completeSessionReviewTasksTx(ctx, tx, tenantID, session); err != nil {
		return err
	}
	if scoringRunID.Valid {
		if _, err := s.recordScoringDoubleMarkGradeTx(ctx, tx, tenantID, scoringRunID.String, session.SecondReviewTaskID, arbitratorID, finalGrade); err != nil {
			return err
		}
		if err := s.syncScoringDoubleMarkRunTx(ctx, tx, tenantID, scoringRunID.String); err != nil {
			return err
		}
	}
	return nil
}
