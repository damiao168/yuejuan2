package exam

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

// ExamSessionCommandRoute 是 ServeMux 写入传输回执的场次创建模式。
const ExamSessionCommandRoute = "POST /api/v1/exam-sessions"

// LegacyExamSessionCommandRoute 兼容仅保存路径的场次回执。
const LegacyExamSessionCommandRoute = "/api/v1/exam-sessions"

func (s *PostgresStore) CreateExamSession(ctx context.Context, scope auth.AccessScope, createdBy string, input CreateSessionInput) (ExamSession, error) {
	if !canCreateSession(scope, input) {
		return ExamSession{}, ErrScopeForbidden
	}
	// 场次、各科考试、名册和题目蓝图同事务创建，任何科目失败都不能留下半场考试。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ExamSession{}, err
	}
	defer tx.Rollback()
	requestHash, err := examSessionCommandHash(input)
	if err != nil {
		return ExamSession{}, ErrInvalidInput
	}
	if input.CommandID != "" {
		existing, existingErr := loadMatchingExamSessionCommandTx(ctx, tx, scope, createdBy, input.CommandID, requestHash)
		if existingErr == nil {
			return existing, tx.Commit()
		}
		if !errors.Is(existingErr, ErrNotFound) {
			return ExamSession{}, existingErr
		}
	}

	appealEnabled := examSessionAppealEnabled(input.AppealEnabled)
	// 哈希保留原请求的 nil 表示；后续子科使用这里解析的同一个申诉开关值。
	input.AppealEnabled = &appealEnabled
	session, created, err := insertExamSessionTx(ctx, tx, scope, createdBy, input, requestHash)
	if err != nil {
		return ExamSession{}, err
	}
	if !created {
		return session, tx.Commit()
	}
	for _, subject := range input.Subjects {
		child, err := s.createExamSessionSubjectTx(ctx, tx, scope, createdBy, input, session, subject)
		if err != nil {
			return ExamSession{}, err
		}
		session.Exams = append(session.Exams, child)
	}
	if err := tx.Commit(); err != nil {
		return ExamSession{}, err
	}
	return session, nil
}

func examSessionAppealEnabled(option *bool) bool {
	if option == nil {
		return true
	}
	return *option
}

// 首次查找和唯一冲突后的恢复都要核对原请求正文；提交仍由外层创建事务负责。
func loadMatchingExamSessionCommandTx(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, createdBy, commandID, requestHash string) (ExamSession, error) {
	existing, err := loadExamSessionByCommandTx(ctx, tx, scope.TenantID, createdBy, commandID)
	if err != nil {
		return ExamSession{}, err
	}
	if !canRecoverSession(scope, existing) {
		return ExamSession{}, ErrScopeForbidden
	}
	if err := requireExamSessionCommandHash(ctx, tx, scope.TenantID, createdBy, commandID, requestHash); err != nil {
		return ExamSession{}, err
	}
	return existing, nil
}

// 申诉开关已由调用方解析为非 nil；created 区分新建和冲突后的复用，复用不能再次创建子科。
func insertExamSessionTx(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, createdBy string, input CreateSessionInput, requestHash string) (ExamSession, bool, error) {
	templateVersion, err := requireExamTemplate(ctx, tx, scope, input.TemplateID)
	if err != nil {
		return ExamSession{}, false, err
	}
	row := tx.QueryRowContext(ctx, `
INSERT INTO exam_session (tenant_id, school_id, grade_id, exam_template_id, exam_template_version, name, exam_type, grading_mode, appeal_enabled, publish_policy, created_by, command_id, command_request_hash, command_status, command_completed_at)
SELECT $1, s.id, g.id, NULLIF($4,'')::uuid, NULLIF($5,0), $6, $7, $8, $9, $10, $11, NULLIF($12,''), CASE WHEN $12='' THEN NULL ELSE $13 END, 'completed', CASE WHEN $12='' THEN NULL ELSE now() END
FROM school s
JOIN grade g ON g.tenant_id = s.tenant_id AND g.school_id = s.id
WHERE s.tenant_id = $1 AND s.id = $2::uuid AND g.id = $3::uuid
  AND s.deleted_at IS NULL AND g.deleted_at IS NULL AND g.status = 'active'
ON CONFLICT (tenant_id, created_by, command_id) WHERE command_id IS NOT NULL DO NOTHING
RETURNING id::text, tenant_id::text, school_id::text, grade_id::text, COALESCE(exam_template_id::text,''), COALESCE(exam_template_version,0), name, exam_type,
          status, grading_mode, appeal_enabled, publish_policy, created_by::text,
          COALESCE(command_id,''), revision, created_at, updated_at
`, scope.TenantID, uuidEqualityArg(input.SchoolID), uuidEqualityArg(input.GradeID), input.TemplateID, templateVersion, input.Name, input.ExamType, input.GradingMode, *input.AppealEnabled, input.PublishPolicy, createdBy, input.CommandID, requestHash)
	var session ExamSession
	if err := row.Scan(&session.ID, &session.TenantID, &session.SchoolID, &session.GradeID, &session.TemplateID, &session.TemplateVersion, &session.Name, &session.ExamType, &session.Status, &session.GradingMode, &session.AppealEnabled, &session.PublishPolicy, &session.CreatedBy, &session.CommandID, &session.Revision, &session.CreatedAt, &session.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if input.CommandID != "" {
				existing, existingErr := loadMatchingExamSessionCommandTx(ctx, tx, scope, createdBy, input.CommandID, requestHash)
				return existing, false, existingErr
			}
			return ExamSession{}, false, ErrInvalidInput
		}
		return ExamSession{}, false, err
	}
	return session, true, nil
}

// 子科班级为空时继承考次班级；每科在写入前仍按服务器作用域检查，并使用外层事务创建名册和蓝图。
func (s *PostgresStore) createExamSessionSubjectTx(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, createdBy string, input CreateSessionInput, session ExamSession, subject SessionSubjectInput) (Exam, error) {
	classIDs := subject.ClassIDs
	if len(classIDs) == 0 {
		classIDs = input.ClassIDs
	}
	if !managementScopeAllowsRequestedClasses(scope, input.SchoolID, classIDs) {
		return Exam{}, ErrScopeForbidden
	}
	if err := requireSessionClasses(ctx, tx, scope.TenantID, input.SchoolID, input.GradeID, classIDs); err != nil {
		return Exam{}, err
	}
	candidateRule := subject.CandidateRule
	if candidateRule == "" {
		candidateRule = "all_selected_classes"
	}
	examName := fmt.Sprintf("%s · %s", input.Name, subjectDisplayName(subject.Subject))
	examRow := tx.QueryRowContext(ctx, `
INSERT INTO exam (tenant_id, school_id, exam_session_id, name, subject, exam_type, total_score, status,
                  grading_mode, appeal_enabled, publish_policy, created_by, duration_minutes, candidate_rule)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'draft', $8, $9, $10, $11, $12, $13)
RETURNING id::text, tenant_id::text, school_id::text, name, subject, exam_type, total_score::float8,
          status, grading_mode, appeal_enabled, publish_policy, created_by::text, revision, created_at, updated_at
`, scope.TenantID, input.SchoolID, session.ID, examName, subject.Subject, input.ExamType, subject.TotalScore, input.GradingMode, *input.AppealEnabled, input.PublishPolicy, createdBy, subject.DurationMinutes, candidateRule)
	var child Exam
	if err := scanExam(examRow, &child); err != nil {
		return Exam{}, err
	}
	if err := s.replaceClasses(ctx, tx, scope, child.ID, classIDs); err != nil {
		return Exam{}, err
	}
	if err := s.refreshExamCandidateSnapshot(ctx, tx, scope.TenantID, child.ID); err != nil {
		return Exam{}, err
	}
	child.ClassIDs = cloneStrings(classIDs)
	session.bindChild(&child)
	if err := insertExamSessionBlueprintTx(ctx, tx, scope.TenantID, child.ID, subject.Sections); err != nil {
		return Exam{}, err
	}
	return child, nil
}

// 每科题号从 1 开始，在分区间连续递增；分区和题目失败都交由外层考次事务回滚。
func insertExamSessionBlueprintTx(ctx context.Context, tx *sql.Tx, tenantID, examID string, sections []BlueprintSectionInput) error {
	questionOrder := 1
	for sectionOrder, section := range sections {
		var sectionID string
		if err := tx.QueryRowContext(ctx, `
INSERT INTO exam_blueprint_section (tenant_id, exam_id, title, question_type, question_count, score_per_question, sort_order)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id::text
`, tenantID, examID, section.Title, section.QuestionType, section.QuestionCount, section.ScorePerQuestion, sectionOrder+1).Scan(&sectionID); err != nil {
			return err
		}
		for index := 0; index < section.QuestionCount; index++ {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO question (tenant_id, exam_id, question_no, question_type, score, stem, knowledge_points, sort_order, status,score_source)
VALUES ($1, $2, $3, $4, $5, '', '[]', $6, 'draft','preset')
`, tenantID, examID, fmt.Sprintf("%d", questionOrder), section.QuestionType, section.ScorePerQuestion, questionOrder); err != nil {
				return err
			}
			questionOrder++
		}
	}
	return nil
}

func loadExamSessionByCommandTx(ctx context.Context, tx *sql.Tx, tenantID, createdBy, commandID string) (ExamSession, error) {
	row := tx.QueryRowContext(ctx, `SELECT id::text,tenant_id::text,school_id::text,grade_id::text,
COALESCE(exam_template_id::text,''),COALESCE(exam_template_version,0),name,exam_type,status,
grading_mode,appeal_enabled,publish_policy,created_by::text,COALESCE(command_id,''),revision,created_at,updated_at,command_status
FROM exam_session
WHERE tenant_id=$1 AND created_by=$2::uuid AND command_id=$3`, tenantID, createdBy, commandID)
	var session ExamSession
	var commandStatus string
	if err := row.Scan(&session.ID, &session.TenantID, &session.SchoolID, &session.GradeID, &session.TemplateID, &session.TemplateVersion, &session.Name, &session.ExamType, &session.Status, &session.GradingMode, &session.AppealEnabled, &session.PublishPolicy, &session.CreatedBy, &session.CommandID, &session.Revision, &session.CreatedAt, &session.UpdatedAt, &commandStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ExamSession{}, ErrNotFound
		}
		return ExamSession{}, err
	}
	// 待复核命令已有业务记录，不能按未创建处理，也不能补发成功回执。
	if commandStatus != "completed" {
		return ExamSession{}, ErrCommandConflict
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.id::text,e.tenant_id::text,e.school_id::text,e.name,e.subject,e.exam_type,
e.total_score::float8,e.status,e.grading_mode,e.appeal_enabled,e.publish_policy,e.created_by::text,
e.revision,e.created_at,e.updated_at,
COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER (WHERE ec.class_id IS NOT NULL),'{}')
FROM exam e
LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL
WHERE e.tenant_id=$1 AND e.exam_session_id=$2::uuid AND e.deleted_at IS NULL
GROUP BY e.id ORDER BY e.created_at,e.id`, tenantID, session.ID)
	if err != nil {
		return ExamSession{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var child Exam
		if err = scanExamWithClasses(rows, &child); err != nil {
			return ExamSession{}, err
		}
		session.bindChild(&child)
		session.Exams = append(session.Exams, child)
	}
	return session, rows.Err()
}

func examSessionCommandHash(input CreateSessionInput) (string, error) {
	// 命令键标识操作，哈希只比较业务正文；同键重试不得更换正文。
	input.CommandID = ""
	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func requireExamSessionCommandHash(ctx context.Context, tx *sql.Tx, tenantID, createdBy, commandID, expected string) error {
	var actual string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(command_request_hash,'') FROM exam_session WHERE tenant_id=$1 AND created_by=$2::uuid AND command_id=$3`, tenantID, createdBy, commandID).Scan(&actual); err != nil {
		return err
	}
	if actual != expected {
		return ErrCommandConflict
	}
	return nil
}

func (s *PostgresStore) RecoverExamSessionCommand(ctx context.Context, scope auth.AccessScope, createdBy, commandID string) (ExamSessionCommandResult, error) {
	if scope.TenantID == "" || createdBy == "" || len(commandID) < 8 {
		return ExamSessionCommandResult{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ExamSessionCommandResult{}, err
	}
	defer tx.Rollback()
	session, err := loadExamSessionByCommandTx(ctx, tx, scope.TenantID, createdBy, commandID)
	if errors.Is(err, ErrCommandConflict) {
		return ExamSessionCommandResult{CommandID: commandID, Status: "unknown", ErrorCode: "exam_session_needs_review"}, tx.Commit()
	}
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return ExamSessionCommandResult{}, err
		}
		result := ExamSessionCommandResult{CommandID: commandID, Status: "not_accepted"}
		var state string
		var matches, responseStatus int
		var responseBody []byte
		// 同一身份若有两种路由记录，传输状态不能代表确定的业务结果。
		receiptErr := tx.QueryRowContext(ctx, `SELECT count(*) OVER (),state,COALESCE(response_status,0),COALESCE(response_body,''::bytea)
FROM idempotency_record
WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND method='POST'
  AND route IN ($4,$5) AND idempotency_key=$3
LIMIT 1`, scope.TenantID, createdBy, commandID, ExamSessionCommandRoute, LegacyExamSessionCommandRoute).Scan(&matches, &state, &responseStatus, &responseBody)
		if receiptErr != nil && !errors.Is(receiptErr, sql.ErrNoRows) {
			return ExamSessionCommandResult{}, receiptErr
		}
		if matches > 1 {
			result.Status, result.ErrorCode = "unknown", "ambiguous_command_identity"
		} else if receiptErr == nil {
			result.HTTPStatus = responseStatus
			switch {
			case state == "processing":
				result.Status = "processing"
			case responseStatus >= 400:
				result.Status = "rejected"
				var envelope struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				if json.Unmarshal(responseBody, &envelope) == nil {
					result.ErrorCode = envelope.Error.Code
				}
			default:
				// 成功完成的回执缺少事务性业务事实，属于完整性异常，不能视为允许重新创建。
				result.Status = "unknown"
			}
		}
		if err = tx.Commit(); err != nil {
			return ExamSessionCommandResult{}, err
		}
		return result, nil
	}
	if !canRecoverSession(scope, session) {
		return ExamSessionCommandResult{}, ErrScopeForbidden
	}
	if err = tx.Commit(); err != nil {
		return ExamSessionCommandResult{}, err
	}
	return ExamSessionCommandResult{CommandID: commandID, Status: "succeeded", Session: &session}, nil
}

func scopeAllowsRequestedGrade(scope auth.AccessScope, gradeID string) bool {
	return scope.TenantWide || len(scope.GradeIDs) == 0 || scope.AllowsGrade(gradeID)
}

func requireSessionClasses(ctx context.Context, tx *sql.Tx, tenantID, schoolID, gradeID string, classIDs []string) error {
	for _, classID := range classIDs {
		var exists int
		err := tx.QueryRowContext(ctx, `
SELECT 1 FROM school_class
WHERE tenant_id = $1 AND id = $2::uuid AND school_id = $3::uuid AND grade_id = $4::uuid
  AND status = 'active' AND deleted_at IS NULL
`, tenantID, uuidEqualityArg(classID), uuidEqualityArg(schoolID), uuidEqualityArg(gradeID)).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidInput
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func subjectDisplayName(subject string) string {
	labels := map[string]string{"chinese": "语文", "math": "数学", "mathematics": "数学", "english": "英语", "physics": "物理", "chemistry": "化学", "biology": "生物", "history": "历史", "geography": "地理", "politics": "政治", "ethics_politics": "政治"}
	if label := labels[subject]; label != "" {
		return label
	}
	return subject
}
