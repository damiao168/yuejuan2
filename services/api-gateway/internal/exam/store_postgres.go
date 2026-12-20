package exam

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

type PostgresStore struct {
	db *sql.DB
}

func NewPostgresStore(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db}
}

// 仅用于已确定要执行的 UUID 等值条件。旧文本比较不会命中空值、大写或无连字符的 ID。
// 这些值绑定为 NULL，让等值查询仍无结果。不能配合 IS NULL 跳过筛选，否则会扩大范围。
func uuidEqualityArg(value string) any {
	if !db.IsCanonicalUUID(value) {
		return nil
	}
	return value
}

func (s *PostgresStore) CreateExam(ctx context.Context, scope auth.AccessScope, createdBy string, input CreateInput) (Exam, error) {
	if !scopeAllowsRequestedClasses(scope, input.SchoolID, input.ClassIDs) {
		return Exam{}, ErrScopeForbidden
	}
	tenantID := scope.TenantID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Exam{}, err
	}
	defer tx.Rollback()

	appealEnabled := true
	if input.AppealEnabled != nil {
		appealEnabled = *input.AppealEnabled
	}
	row := tx.QueryRowContext(ctx, `
INSERT INTO exam (tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, appeal_enabled, publish_policy, created_by)
SELECT $1, school.id, $3, $4, $5, $6, 'draft', $7, $8, $9, $10
FROM school
WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
RETURNING id::text, tenant_id::text, school_id::text, name, subject, exam_type, total_score::float8, status, grading_mode, appeal_enabled, publish_policy, created_by::text, revision, created_at, updated_at
`, tenantID, uuidEqualityArg(input.SchoolID), input.Name, input.Subject, input.ExamType, input.TotalScore, input.GradingMode, appealEnabled, input.PublishPolicy, createdBy)
	var out Exam
	if err := scanExam(row, &out); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Exam{}, ErrInvalidInput
		}
		return Exam{}, err
	}
	if err := s.replaceClasses(ctx, tx, scope, out.ID, input.ClassIDs); err != nil {
		return Exam{}, err
	}
	if err := s.refreshExamCandidateSnapshot(ctx, tx, tenantID, out.ID); err != nil {
		return Exam{}, err
	}
	out.ClassIDs = cloneStrings(input.ClassIDs)
	if err := tx.Commit(); err != nil {
		return Exam{}, err
	}
	return out, nil
}

func (s *PostgresStore) ListExams(ctx context.Context, scope auth.AccessScope, filter ListFilter) ([]Exam, error) {
	query := `
SELECT e.id::text, e.tenant_id::text, e.school_id::text, e.name, e.subject, e.exam_type,
       e.total_score::float8, e.status, e.grading_mode, e.appeal_enabled, e.publish_policy,
       e.created_by::text, e.revision, e.created_at, e.updated_at,
       COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER (WHERE ec.class_id IS NOT NULL), '{}'),
       COALESCE(es.id::text, ''), COALESCE(es.name, ''), COALESCE(es.grade_id::text, '')
FROM exam e
LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL
LEFT JOIN exam_session es ON es.tenant_id=e.tenant_id AND es.id=e.exam_session_id AND es.deleted_at IS NULL
WHERE e.tenant_id = $1 AND e.deleted_at IS NULL
  AND (` + examJoinedScopeSQL + `)`
	args := scopeQueryArgs(scope)
	if filter.Status != "" {
		query += fmt.Sprintf(` AND e.status = $%d`, len(args)+1)
		args = append(args, filter.Status)
	}
	if filter.SchoolID != "" {
		query += fmt.Sprintf(` AND e.school_id = $%d::uuid`, len(args)+1)
		args = append(args, uuidEqualityArg(filter.SchoolID))
	}
	if !filter.CursorAt.IsZero() && filter.CursorID != "" {
		query += fmt.Sprintf(` AND (e.created_at, e.id) < ($%d, $%d::uuid)`, len(args)+1, len(args)+2)
		args = append(args, filter.CursorAt, filter.CursorID)
	}
	query += ` GROUP BY e.id, es.id ORDER BY e.created_at DESC, e.id DESC`
	if filter.Limit > 0 {
		query += fmt.Sprintf(` LIMIT $%d`, len(args)+1)
		args = append(args, filter.Limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Exam{}
	for rows.Next() {
		var item Exam
		if err := scanExamWithSession(rows, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetExam(ctx context.Context, scope auth.AccessScope, id string) (Exam, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT e.id::text, e.tenant_id::text, e.school_id::text, e.name, e.subject, e.exam_type,
       e.total_score::float8, e.status, e.grading_mode, e.appeal_enabled, e.publish_policy,
       e.created_by::text, e.revision, e.created_at, e.updated_at,
       COALESCE(array_agg(DISTINCT ec.class_id::text) FILTER (WHERE ec.class_id IS NOT NULL), '{}'),
       COALESCE(es.id::text, ''), COALESCE(es.name, ''), COALESCE(es.grade_id::text, '')
FROM exam e
LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL
LEFT JOIN exam_session es ON es.tenant_id=e.tenant_id AND es.id=e.exam_session_id AND es.deleted_at IS NULL
WHERE e.tenant_id = $1 AND e.id = $6::uuid AND e.deleted_at IS NULL
  AND (`+examJoinedScopeSQL+`)
GROUP BY e.id, es.id
`, append(scopeQueryArgs(scope), uuidEqualityArg(id))...)
	var out Exam
	if err := scanExamWithSession(row, &out); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Exam{}, ErrNotFound
		}
		return Exam{}, err
	}
	return out, nil
}

// ListSessionExams 仅返回当前场次中可访问的学科考试，避免每次工作区导航都查询整个租户的考试列表。
func (s *PostgresStore) ListSessionExams(ctx context.Context, scope auth.AccessScope, sessionID string) ([]Exam, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT e.id::text, e.subject, e.total_score::float8
FROM exam e
LEFT JOIN exam_class ec ON ec.tenant_id=e.tenant_id AND ec.exam_id=e.id AND ec.deleted_at IS NULL
WHERE e.tenant_id=$1 AND e.exam_session_id=$6::uuid AND e.deleted_at IS NULL
  AND (`+examJoinedScopeSQL+`)
ORDER BY e.subject, e.id::text
`, append(scopeQueryArgs(scope), uuidEqualityArg(sessionID))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Exam{}
	for rows.Next() {
		var item Exam
		if err := rows.Scan(&item.ID, &item.Subject, &item.TotalScore); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateExam(ctx context.Context, scope auth.AccessScope, id string, input UpdateInput) (Exam, error) {
	if input.ExpectedRevision <= 0 {
		return Exam{}, ErrRevisionConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Exam{}, err
	}
	defer tx.Rollback()

	current, err := s.getExamForUpdate(ctx, tx, scope, id)
	if err != nil {
		return Exam{}, err
	}
	if current.Revision != input.ExpectedRevision {
		return Exam{}, ErrRevisionConflict
	}
	if IsCoreLocked(current.Status) {
		return Exam{}, ErrLocked
	}
	classIDsChanged := input.ClassIDs != nil && !classIDSetsEqual(current.ClassIDs, *input.ClassIDs)
	if classIDsChanged && !CanChangeCandidateRoster(current.Status) {
		return Exam{}, ErrCandidatesFrozen
	}
	// 可选字段先合并到局部副本；作用域检查使用合并后的学校与班级。
	merged := applyMemoryExamUpdate(current, input)
	if !scopeAllowsRequestedClasses(scope, merged.SchoolID, merged.ClassIDs) {
		return Exam{}, ErrScopeForbidden
	}
	if err := s.requireSchoolInTenant(ctx, tx, scope.TenantID, merged.SchoolID); err != nil {
		return Exam{}, err
	}
	setClauses, args := examUpdateFields(current, merged, scope.TenantID, id, input.ExpectedRevision)
	query := fmt.Sprintf(`
UPDATE exam
SET %s
WHERE tenant_id = $1 AND id = $2::uuid AND revision = $%d AND deleted_at IS NULL
RETURNING id::text, tenant_id::text, school_id::text, name, subject, exam_type,
          total_score::float8, status, grading_mode, appeal_enabled, publish_policy,
          created_by::text, revision, created_at, updated_at
`, strings.Join(setClauses, ", "), len(args))
	row := tx.QueryRowContext(ctx, query, args...)
	var out Exam
	if err := scanExam(row, &out); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Exam{}, ErrRevisionConflict
		}
		return Exam{}, err
	}
	if input.ClassIDs != nil {
		if classIDsChanged {
			if err := s.replaceClasses(ctx, tx, scope, id, *input.ClassIDs); err != nil {
				return Exam{}, err
			}
			if err := s.refreshExamCandidateSnapshot(ctx, tx, scope.TenantID, id); err != nil {
				return Exam{}, err
			}
		}
		out.ClassIDs = cloneStrings(*input.ClassIDs)
	} else {
		out.ClassIDs = current.ClassIDs
	}
	if err := tx.Commit(); err != nil {
		return Exam{}, err
	}
	return out, nil
}

// 只写入真正变化的基本字段，避免 name 等无关修改触发 readiness 失效触发器。
// 参数按固定字段顺序追加，修订号始终占最后一个占位符。
func examUpdateFields(current, merged Exam, tenantID, id string, expectedRevision int64) ([]string, []any) {
	setClauses := []string{}
	args := []any{tenantID, id}
	addChangedField := func(column string, value any) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if merged.SchoolID != current.SchoolID {
		addChangedField("school_id", merged.SchoolID)
	}
	if merged.Name != current.Name {
		addChangedField("name", merged.Name)
	}
	if merged.Subject != current.Subject {
		addChangedField("subject", merged.Subject)
	}
	if merged.ExamType != current.ExamType {
		addChangedField("exam_type", merged.ExamType)
	}
	if merged.TotalScore != current.TotalScore {
		addChangedField("total_score", merged.TotalScore)
	}
	if merged.GradingMode != current.GradingMode {
		addChangedField("grading_mode", merged.GradingMode)
	}
	if merged.AppealEnabled != current.AppealEnabled {
		addChangedField("appeal_enabled", merged.AppealEnabled)
	}
	if merged.PublishPolicy != current.PublishPolicy {
		addChangedField("publish_policy", merged.PublishPolicy)
	}
	setClauses = append(setClauses, "revision = revision + 1", "updated_at = now()")
	args = append(args, expectedRevision)
	return setClauses, args
}

func (s *PostgresStore) UpdateStatus(ctx context.Context, scope auth.AccessScope, id string, status string, expectedRevision int64) (Exam, error) {
	// 服务内调用也不能绕过整场资格检查，将业务阶段覆盖成旧式单科 archived。
	if status == "archived" {
		return Exam{}, ErrManagementArchiveRequired
	}
	if expectedRevision <= 0 {
		return Exam{}, ErrRevisionConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Exam{}, err
	}
	defer tx.Rollback()
	current, err := s.getExamForUpdate(ctx, tx, scope, id)
	if err != nil {
		return Exam{}, err
	}
	if current.Revision != expectedRevision {
		return Exam{}, ErrRevisionConflict
	}
	if !CanTransition(current.Status, status) {
		return Exam{}, ErrInvalidTransition
	}
	row := tx.QueryRowContext(ctx, `
UPDATE exam
SET status = $3, revision = revision + 1, updated_at = now()
WHERE tenant_id = $1 AND id = $2::uuid AND revision = $4 AND deleted_at IS NULL
RETURNING id::text, tenant_id::text, school_id::text, name, subject, exam_type,
          total_score::float8, status, grading_mode, appeal_enabled, publish_policy,
          created_by::text, revision, created_at, updated_at
`, scope.TenantID, id, status, expectedRevision)
	var out Exam
	if err := scanExam(row, &out); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Exam{}, ErrRevisionConflict
		}
		return Exam{}, err
	}
	out.ClassIDs = current.ClassIDs
	if err := tx.Commit(); err != nil {
		return Exam{}, err
	}
	return out, nil
}

func (s *PostgresStore) replaceClasses(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, examID string, classIDs []string) error {
	tenantID := scope.TenantID
	if _, err := tx.ExecContext(ctx, `DELETE FROM exam_class WHERE tenant_id = $1 AND exam_id = $2`, tenantID, examID); err != nil {
		return err
	}
	for _, classID := range classIDs {
		if err := s.requireClassInScope(ctx, tx, scope, classID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO exam_class (tenant_id, exam_id, class_id) VALUES ($1, $2, $3) ON CONFLICT (tenant_id, exam_id, class_id) DO NOTHING`, tenantID, examID, classID); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) requireSchoolInTenant(ctx context.Context, tx *sql.Tx, tenantID string, schoolID string) error {
	var id string
	err := tx.QueryRowContext(ctx, `
SELECT id::text
FROM school
WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
`, tenantID, uuidEqualityArg(schoolID)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidInput
	}
	return err
}

func (s *PostgresStore) requireClassInScope(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, classID string) error {
	var id, schoolID string
	err := tx.QueryRowContext(ctx, `
SELECT id::text, school_id::text
FROM school_class
WHERE tenant_id = $1 AND id = $2::uuid AND deleted_at IS NULL
`, scope.TenantID, uuidEqualityArg(classID)).Scan(&id, &schoolID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidInput
	}
	if err != nil {
		return err
	}
	if !scope.TenantWide && !scope.AllowsClass(id) && !scope.AllowsSchool(schoolID) {
		return ErrScopeForbidden
	}
	return nil
}

func (s *PostgresStore) classIDsTx(ctx context.Context, tx *sql.Tx, tenantID string, examID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT class_id::text FROM exam_class WHERE tenant_id = $1 AND exam_id = $2::uuid AND deleted_at IS NULL ORDER BY created_at`, tenantID, examID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *PostgresStore) getExamForUpdate(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, id string) (Exam, error) {
	// 同一查询同时限定作用域并锁定考试，随后在该事务内检查修订号和修改关联数据。
	row := tx.QueryRowContext(ctx, `
SELECT e.id::text, e.tenant_id::text, e.school_id::text, e.name, e.subject, e.exam_type,
       e.total_score::float8, e.status, e.grading_mode, e.appeal_enabled, e.publish_policy,
       e.created_by::text, e.revision, e.created_at, e.updated_at
FROM exam e
WHERE e.tenant_id=$1 AND e.id=$6::uuid AND e.deleted_at IS NULL
  AND (`+examSubjectScopeSQL+`)
FOR UPDATE
`, append(scopeQueryArgs(scope), uuidEqualityArg(id))...)
	var out Exam
	if err := scanExam(row, &out); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Exam{}, ErrNotFound
		}
		return Exam{}, err
	}
	classIDs, err := s.classIDsTx(ctx, tx, scope.TenantID, out.ID)
	out.ClassIDs = classIDs
	return out, err
}

const examDirectScopeSQL = `$2::boolean OR e.school_id=ANY($3::uuid[]) OR e.id=ANY($4::uuid[])`

// 列表和详情按已连接的班级行过滤，不能把同一场考试的其他班级一起聚合返回。
const examJoinedScopeSQL = examDirectScopeSQL + ` OR ec.class_id=ANY($5::uuid[])`

// 锁定考试和整场管理需要完整班级集合，班级授权只判断这门学科是否可见。
const examSubjectScopeSQL = examDirectScopeSQL + ` OR EXISTS (
    SELECT 1 FROM exam_class mc
    WHERE mc.tenant_id=e.tenant_id AND mc.exam_id=e.id AND mc.deleted_at IS NULL
      AND mc.class_id=ANY($5::uuid[]))`

func scopeQueryArgs(scope auth.AccessScope) []any {
	if scope.RestrictsToManagedSchools() {
		// 学校管理员读取列表与详情都只按管理学校过滤；考试或班级导航不能扩大 SQL 的 OR 分支。
		return []any{scope.TenantID, false, db.CanonicalUUIDFilters(scope.ManagedSchoolIDs()), []string{}, []string{}}
	}
	return []any{
		scope.TenantID,
		scope.TenantWide,
		db.CanonicalUUIDFilters(scope.SchoolIDs),
		db.CanonicalUUIDFilters(scope.ExamIDs),
		db.CanonicalUUIDFilters(scope.ClassIDs),
	}
}

func scopeAllowsRequestedClasses(scope auth.AccessScope, schoolID string, classIDs []string) bool {
	if scope.TenantWide || scope.AllowsSchool(schoolID) {
		return true
	}
	if len(classIDs) == 0 {
		return false
	}
	for _, classID := range classIDs {
		if !scope.AllowsClass(classID) {
			return false
		}
	}
	return true
}

type scanner interface {
	Scan(dest ...any) error
}

func scanExam(row scanner, out *Exam) error {
	return row.Scan(&out.ID, &out.TenantID, &out.SchoolID, &out.Name, &out.Subject, &out.ExamType, &out.TotalScore, &out.Status, &out.GradingMode, &out.AppealEnabled, &out.PublishPolicy, &out.CreatedBy, &out.Revision, &out.CreatedAt, &out.UpdatedAt)
}

func scanExamWithClasses(row scanner, out *Exam) error {
	return row.Scan(&out.ID, &out.TenantID, &out.SchoolID, &out.Name, &out.Subject, &out.ExamType, &out.TotalScore, &out.Status, &out.GradingMode, &out.AppealEnabled, &out.PublishPolicy, &out.CreatedBy, &out.Revision, &out.CreatedAt, &out.UpdatedAt, examTextArray(&out.ClassIDs))
}

func scanExamWithSession(row scanner, out *Exam) error {
	return row.Scan(&out.ID, &out.TenantID, &out.SchoolID, &out.Name, &out.Subject, &out.ExamType, &out.TotalScore, &out.Status, &out.GradingMode, &out.AppealEnabled, &out.PublishPolicy, &out.CreatedBy, &out.Revision, &out.CreatedAt, &out.UpdatedAt, examTextArray(&out.ClassIDs), &out.SessionID, &out.SessionName, &out.SessionGradeID)
}

func examTextArray(target *[]string) any {
	return examScannerFunc(func(src any) error {
		if src == nil {
			*target = nil
			return nil
		}
		var text string
		switch value := src.(type) {
		case string:
			text = value
		case []byte:
			text = string(value)
		default:
			return fmt.Errorf("unsupported PostgreSQL array type %T", src)
		}
		text = strings.Trim(text, "{}")
		if text == "" {
			*target = []string{}
			return nil
		}
		parts := strings.Split(text, ",")
		for i := range parts {
			parts[i] = strings.Trim(parts[i], `"`)
		}
		*target = parts
		return nil
	})
}

type examScannerFunc func(any) error

func (f examScannerFunc) Scan(src any) error { return f(src) }
