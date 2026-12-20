package scorerelease

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"github.com/google/uuid"
)

var ErrFormalWorkbookIncomplete = errFormalExportIncomplete

// FormalWorkbookSnapshot 只保存生成工作簿所需的版本和显示名称，不把学生名册复制到作业表。
type FormalWorkbookSnapshot struct {
	ExamID   string            `json:"exam_id"`
	SchoolID string            `json:"school_id"`
	Name     string            `json:"name"`
	School   string            `json:"school"`
	Releases []formalExportPin `json:"releases"`
}

// CaptureFormalWorkbookSnapshot 在入队事务内以单条查询冻结整场版本。重放复用第一次成功提交的快照。
func (s *PostgresStore) CaptureFormalWorkbookSnapshot(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, examID string) (FormalWorkbookSnapshot, error) {
	if scope.TenantID == "" || scope.ActorID == "" {
		return FormalWorkbookSnapshot{}, ErrForbidden
	}
	// 只读当前指针和每科是否有冻结名册。成批加载分数与编码留给后台。
	rows, err := tx.QueryContext(ctx, `
WITH anchor AS (
  SELECT e.id, e.exam_session_id, e.school_id, COALESCE(parent.name,e.name) AS exam_name, school.name AS school_name
  FROM exam e
  JOIN school ON school.tenant_id=e.tenant_id AND school.id=e.school_id
  LEFT JOIN exam_session parent ON parent.tenant_id=e.tenant_id AND parent.id=e.exam_session_id AND parent.deleted_at IS NULL
  WHERE e.tenant_id=$1::uuid AND e.id=$2::uuid AND e.deleted_at IS NULL
    AND (e.exam_session_id IS NULL OR parent.id IS NOT NULL)
)
SELECT a.school_id::text,a.exam_name,a.school_name,e.id::text,e.subject,e.school_id::text,e.status,
       COALESCE(r.id::text,''),COALESCE(r.version,0),
       EXISTS(SELECT 1 FROM exam_candidate_snapshot c WHERE c.tenant_id=e.tenant_id AND c.exam_id=e.id)
FROM anchor a
JOIN exam e ON e.tenant_id=$1::uuid AND e.deleted_at IS NULL
  AND ((a.exam_session_id IS NULL AND e.id=a.id) OR e.exam_session_id=a.exam_session_id)
LEFT JOIN score_release_current p ON p.tenant_id=e.tenant_id AND p.exam_id=e.id
LEFT JOIN score_release r ON r.tenant_id=p.tenant_id AND r.exam_id=p.exam_id AND r.id=p.release_id AND r.status='published'
ORDER BY e.subject,e.id LIMIT 21`, scope.TenantID, examID)
	if err != nil {
		return FormalWorkbookSnapshot{}, err
	}
	defer rows.Close()

	snapshot := FormalWorkbookSnapshot{ExamID: examID}
	for rows.Next() {
		var pin formalExportPin
		var subjectSchoolID, status string
		var hasRoster bool
		if err := rows.Scan(&snapshot.SchoolID, &snapshot.Name, &snapshot.School, &pin.ExamID, &pin.Subject,
			&subjectSchoolID, &status, &pin.ReleaseID, &pin.Version, &hasRoster); err != nil {
			return FormalWorkbookSnapshot{}, err
		}
		if subjectSchoolID != snapshot.SchoolID || !scope.ManagesSchool(subjectSchoolID) {
			return FormalWorkbookSnapshot{}, ErrForbidden
		}
		if !hasRoster || pin.ReleaseID == "" || status == "draft" || status == "configured" {
			return FormalWorkbookSnapshot{}, ErrFormalWorkbookIncomplete
		}
		snapshot.Releases = append(snapshot.Releases, pin)
	}
	if err := rows.Err(); err != nil {
		return FormalWorkbookSnapshot{}, err
	}
	if len(snapshot.Releases) == 0 {
		return FormalWorkbookSnapshot{}, ErrNotFound
	}
	if len(snapshot.Releases) > 20 {
		return FormalWorkbookSnapshot{}, ErrFormalWorkbookIncomplete
	}
	return snapshot, nil
}

// ValidFor 核对作业绑定的考试及版本，拒绝调用方传来的缺失、重复或不属于此作业的引用。
func (s FormalWorkbookSnapshot) ValidFor(examID string) bool {
	validID := func(value string) bool {
		id, err := uuid.Parse(value)
		return err == nil && id != uuid.Nil && id.String() == value
	}
	if s.ExamID != examID || !validID(examID) || !validID(s.SchoolID) || len(s.Releases) == 0 || len(s.Releases) > 20 {
		return false
	}
	exams := make(map[string]struct{}, len(s.Releases))
	for _, pin := range s.Releases {
		if _, exists := exams[pin.ExamID]; exists || !validID(pin.ExamID) || !validID(pin.ReleaseID) || pin.Version < 1 {
			return false
		}
		exams[pin.ExamID] = struct{}{}
	}
	_, includesRequestedExam := exams[examID]
	return includesRequestedExam
}

// AuditValues 将对象摘要和冻结的发布版本写入既有正式导出审计格式，关联异步回执。
func (s FormalWorkbookSnapshot) AuditValues(exportID, checksum string, count int64) map[string]any {
	return map[string]any{"exam_id": s.ExamID, "releases": s.Releases, "template_version": teacherScoreTemplate,
		"format": "xlsx", "sha256": checksum, "row_count": count, "export_id": exportID}
}

// WriteFormalWorkbook 只读取指定发布 ID 的不可变分数；重新发布只会移动当前指针。
// 名册在考试进入准备完成阶段后冻结。旧版或异常数据缺少完整名册时终止生成。
func (s *PostgresStore) WriteFormalWorkbook(ctx context.Context, out io.Writer, tenantID, actorID string, snapshot FormalWorkbookSnapshot, now time.Time) (int64, error) {
	if !snapshot.ValidFor(snapshot.ExamID) {
		return 0, ErrInvalidInput
	}
	subjects, err := s.readFormalWorkbookSubjects(ctx, tenantID, snapshot)
	if err != nil {
		return 0, err
	}
	result, err := prepareFormalExport(snapshot.Name, snapshot.School, subjects)
	if err != nil {
		return 0, err
	}
	return int64(result.RowCount), writeTeacherWorkbook(out, result, actorID, now)
}

func (s *PostgresStore) readFormalWorkbookSubjects(ctx context.Context, tenantID string, snapshot FormalWorkbookSnapshot) ([]formalExportSubject, error) {
	pins, err := json.Marshal(snapshot.Releases)
	if err != nil {
		return nil, err
	}
	// 同一语句检查发布条目都对应冻结名册，再按明确的发布版本读分数。避免依赖执行时的 current 指针。
	rows, err := s.db.QueryContext(ctx, `
WITH pins AS (
  SELECT exam_id,subject,release_id,version
  FROM jsonb_to_recordset($2::jsonb) AS p(exam_id uuid,subject text,release_id uuid,version int)
),
valid_pins AS (
  SELECT p.* FROM pins p
  JOIN exam e ON e.tenant_id=$1::uuid AND e.id=p.exam_id AND e.school_id=$3::uuid
  JOIN score_release r ON r.tenant_id=e.tenant_id AND r.exam_id=e.id AND r.id=p.release_id
    AND r.version=p.version AND r.status='published'
  WHERE NOT EXISTS (
    SELECT 1 FROM score_release_item i WHERE i.tenant_id=r.tenant_id AND i.release_id=r.id
      AND (i.student_id IS NULL OR NOT EXISTS (
        SELECT 1 FROM exam_candidate_snapshot c WHERE c.tenant_id=r.tenant_id AND c.exam_id=e.id AND c.student_id=i.student_id))
  )
)
SELECT p.exam_id::text,c.student_id::text,c.student_no_snapshot,c.student_name_snapshot,
       COALESCE(c.grade_id_snapshot::text,''),COALESCE(c.grade_name_snapshot,''),
       COALESCE(c.class_id_snapshot::text,''),COALESCE(c.class_name_snapshot,''),i.total_score::float8,i.max_score::float8
FROM valid_pins p
JOIN exam_candidate_snapshot c ON c.tenant_id=$1::uuid AND c.exam_id=p.exam_id
LEFT JOIN score_release_item i ON i.tenant_id=c.tenant_id AND i.release_id=p.release_id AND i.student_id=c.student_id
ORDER BY c.exam_id,c.student_id LIMIT 200001`, tenantID, pins, snapshot.SchoolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	subjects := make([]formalExportSubject, len(snapshot.Releases))
	for i, pin := range snapshot.Releases {
		subjects[i].formalExportPin = pin
	}
	if err := readFormalRoster(rows, subjects); err != nil {
		return nil, err
	}
	return subjects, nil
}

// IsFormalWorkbookInputError 标记无需重试的快照与工作簿规格错误。
func IsFormalWorkbookInputError(err error) bool {
	return errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrFormalWorkbookIncomplete) || errors.Is(err, errTeacherExportTooLarge)
}
