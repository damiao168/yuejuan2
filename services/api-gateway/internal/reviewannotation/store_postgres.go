package reviewannotation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

type PostgresStore struct{ db *sql.DB }

func NewPostgresStore(db *sql.DB) *PostgresStore { return &PostgresStore{db: db} }

// 创建时从任务和答案段关联表读取不可变归属，避免客户端伪造 segment/page ID。
func (s *PostgresStore) CreateAnnotation(ctx context.Context, tenantID, reviewTaskID, actorID string, input CreateAnnotationInput) (Annotation, error) {
	input = normalizeAnnotationInput(input)
	if tenantID == "" || reviewTaskID == "" || actorID == "" || validateAnnotationInput(input) != nil {
		return Annotation{}, ErrInvalidInput
	}
	payload, err := json.Marshal(input.Payload)
	if err != nil {
		return Annotation{}, ErrInvalidInput
	}
	return scanAnnotation(s.db.QueryRowContext(ctx, `
INSERT INTO review_annotation (
  tenant_id, review_task_id, answer_segment_id, submission_page_id,
  annotation_type, coordinate_space, x, y, width, height, payload, content,
  visibility, created_by, updated_by
)
SELECT rt.tenant_id, rt.id, rt.answer_segment_id, seg.submission_page_id,
       $4, $5, $6, $7, $8, $9, $10, $11, $12, $3::uuid, $3::uuid
FROM review_task rt
JOIN answer_segment seg
  ON seg.tenant_id = rt.tenant_id AND seg.id = rt.answer_segment_id AND seg.deleted_at IS NULL
WHERE rt.tenant_id = $1::uuid AND rt.id = $2::uuid AND rt.deleted_at IS NULL
RETURNING `+annotationColumns()+`
`, tenantID, annotationExactUUID(reviewTaskID), actorID, input.Type, input.Geometry.CoordinateSpace,
		input.Geometry.X, input.Geometry.Y, input.Geometry.Width, input.Geometry.Height,
		payload, input.Content, input.Visibility))
}

func (s *PostgresStore) ListAnnotations(ctx context.Context, tenantID, reviewTaskID string) ([]Annotation, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT `+annotationColumns()+`
FROM review_annotation
WHERE tenant_id = $1::uuid AND review_task_id = $2::uuid AND deleted_at IS NULL
ORDER BY created_at, id
`, tenantID, annotationExactUUID(reviewTaskID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Annotation{}
	for rows.Next() {
		item, err := scanAnnotation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetAnnotation(ctx context.Context, tenantID, id string) (Annotation, error) {
	return scanAnnotation(s.db.QueryRowContext(ctx, `
SELECT `+annotationColumns()+`
FROM review_annotation
WHERE tenant_id = $1::uuid AND id = $2::uuid AND deleted_at IS NULL
`, tenantID, annotationExactUUID(id)))
}

// 学生列表只在考试已发布且批注标记为 student_after_publish 时返回，查询结果再转换为安全 DTO。
func (s *PostgresStore) ListStudentAnnotations(ctx context.Context, tenantID, submissionID string) ([]StudentAnnotation, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT ra.id::text, ra.answer_segment_id::text, ra.submission_page_id::text,
       ra.annotation_type, ra.coordinate_space, ra.x::float8, ra.y::float8,
       ra.width::float8, ra.height::float8, ra.content, ra.created_at, ra.updated_at
FROM review_annotation ra
JOIN answer_segment seg
  ON seg.tenant_id = ra.tenant_id AND seg.id = ra.answer_segment_id AND seg.deleted_at IS NULL
JOIN submission sub
  ON sub.tenant_id = seg.tenant_id AND sub.id = seg.submission_id AND sub.deleted_at IS NULL
JOIN exam e
  ON e.tenant_id = sub.tenant_id AND e.id = sub.exam_id AND e.deleted_at IS NULL
WHERE ra.tenant_id = $1::uuid AND sub.id = $2::uuid
  AND e.status = 'published'
  AND ra.visibility = 'student_after_publish' AND ra.deleted_at IS NULL
ORDER BY ra.created_at, ra.id
`, tenantID, annotationExactUUID(submissionID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StudentAnnotation{}
	for rows.Next() {
		item, err := scanStudentAnnotation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// 学生批注只能来自当前发布版本中该学生的 release_item 和指定题目；
// 查询不接受提交 ID，未发布或未授权题目自然返回空结果。
func (s *PostgresStore) ListStudentQuestionAnnotations(ctx context.Context, tenantID, examID, studentID, questionID string, expectedReleaseID ...string) ([]StudentAnnotation, error) {
	// 只读重复读事务把发布校验和批注查询固定在同一快照；先查指针再独立查批注会混入刚发布的版本。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if len(expectedReleaseID) > 0 && expectedReleaseID[0] != "" {
		var actual string
		err := tx.QueryRowContext(ctx, `SELECT release_id::text FROM score_release_current WHERE tenant_id=$1::uuid AND exam_id=$2::uuid`, tenantID, examID).Scan(&actual)
		if errors.Is(err, sql.ErrNoRows) || err == nil && actual != expectedReleaseID[0] {
			return nil, ErrStudentReleaseChanged
		}
		if err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `
SELECT ra.id::text, ra.answer_segment_id::text, ra.submission_page_id::text,
       ra.annotation_type, ra.coordinate_space, ra.x::float8, ra.y::float8,
       ra.width::float8, ra.height::float8, ra.content, ra.created_at, ra.updated_at
FROM score_release_current current_release
JOIN score_release release
  ON release.tenant_id = current_release.tenant_id
 AND release.id = current_release.release_id
 AND release.exam_id = current_release.exam_id
JOIN score_release_item release_item
  ON release_item.tenant_id = release.tenant_id
 AND release_item.release_id = release.id
 AND release_item.student_id = $3::uuid
JOIN score_release_question release_question
  ON release_question.tenant_id = release.tenant_id
 AND release_question.release_id = release.id
 AND release_question.submission_id = release_item.submission_id
 AND release_question.question_id = $4::uuid
JOIN answer_segment segment
  ON segment.tenant_id = release_question.tenant_id
 AND segment.submission_id = release_question.submission_id
 AND segment.question_id = release_question.question_id
 AND segment.deleted_at IS NULL
JOIN review_annotation ra
  ON ra.tenant_id = segment.tenant_id
 AND ra.answer_segment_id = segment.id
WHERE current_release.tenant_id = $1::uuid
  AND current_release.exam_id = $2::uuid
  AND release.status = 'published'
  AND COALESCE((release.visibility_policy ->> 'show_question_scores')::boolean, false)
  AND ra.visibility = 'student_after_publish'
  AND ra.deleted_at IS NULL
ORDER BY ra.created_at, ra.id
`, tenantID, examID, studentID, questionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StudentAnnotation{}
	for rows.Next() {
		item, err := scanStudentAnnotation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// UPDATE 把 revision 作为并发条件；影响行数为零时再区分资源不存在和版本过期。
func (s *PostgresStore) UpdateAnnotation(ctx context.Context, tenantID, id, actorID string, input UpdateAnnotationInput) (Annotation, error) {
	normalized := normalizeAnnotationInput(CreateAnnotationInput{
		Type: input.Type, Geometry: input.Geometry, Payload: input.Payload,
		Content: input.Content, Visibility: input.Visibility,
	})
	if tenantID == "" || id == "" || actorID == "" || input.ExpectedRevision <= 0 || validateAnnotationInput(normalized) != nil {
		return Annotation{}, ErrInvalidInput
	}
	payload, err := json.Marshal(normalized.Payload)
	if err != nil {
		return Annotation{}, ErrInvalidInput
	}
	item, err := scanAnnotation(s.db.QueryRowContext(ctx, `
UPDATE review_annotation
SET annotation_type = $4, coordinate_space = $5,
    x = $6, y = $7, width = $8, height = $9, payload = $10, content = $11,
    visibility = $12, updated_by = $3::uuid, revision = revision + 1, updated_at = now()
WHERE tenant_id = $1::uuid AND id = $2::uuid AND revision = $13 AND deleted_at IS NULL
RETURNING `+annotationColumns()+`
`, tenantID, annotationExactUUID(id), actorID, normalized.Type, normalized.Geometry.CoordinateSpace,
		normalized.Geometry.X, normalized.Geometry.Y, normalized.Geometry.Width, normalized.Geometry.Height,
		payload, normalized.Content, normalized.Visibility, input.ExpectedRevision))
	if !errors.Is(err, ErrNotFound) {
		return item, err
	}
	return Annotation{}, s.annotationMutationError(ctx, tenantID, id)
}

func scanStudentAnnotation(row scanner) (StudentAnnotation, error) {
	var item StudentAnnotation
	if err := row.Scan(
		&item.ID, &item.AnswerSegmentID, &item.SubmissionPageID, &item.Type,
		&item.Geometry.CoordinateSpace, &item.Geometry.X, &item.Geometry.Y,
		&item.Geometry.Width, &item.Geometry.Height, &item.Content,
		&item.CreatedAt, &item.UpdatedAt,
	); err != nil {
		return StudentAnnotation{}, err
	}
	item.CreatedAt, item.UpdatedAt = item.CreatedAt.UTC(), item.UpdatedAt.UTC()
	return item, nil
}

// 删除沿用 revision 条件；更新或删除竞争时统一映射为版本冲突，调用方需重新读取。
func (s *PostgresStore) DeleteAnnotation(ctx context.Context, tenantID, id, actorID string, expectedRevision int64) error {
	if tenantID == "" || id == "" || actorID == "" || expectedRevision <= 0 {
		return ErrInvalidInput
	}
	var deletedID string
	err := s.db.QueryRowContext(ctx, `
UPDATE review_annotation
SET deleted_at = now(), updated_at = now(), updated_by = $3::uuid, revision = revision + 1
WHERE tenant_id = $1::uuid AND id = $2::uuid AND revision = $4 AND deleted_at IS NULL
RETURNING id::text
`, tenantID, annotationExactUUID(id), actorID, expectedRevision).Scan(&deletedID)
	if errors.Is(err, sql.ErrNoRows) {
		return s.annotationMutationError(ctx, tenantID, id)
	}
	return err
}

func (s *PostgresStore) annotationMutationError(ctx context.Context, tenantID, id string) error {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM review_annotation WHERE tenant_id = $1::uuid AND id = $2::uuid AND deleted_at IS NULL
)`, tenantID, annotationExactUUID(id)).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrRevisionConflict
	}
	return ErrNotFound
}

// 原文本等值只接受 PostgreSQL 的规范 UUID。其他写法仍走原查询，但用 NULL 匹配零行。
func annotationExactUUID(value string) any {
	if db.IsCanonicalUUID(value) {
		return value
	}
	return nil
}

type scanner interface{ Scan(...any) error }

func scanAnnotation(row scanner) (Annotation, error) {
	var item Annotation
	var payload []byte
	err := row.Scan(
		&item.ID, &item.TenantID, &item.ReviewTaskID, &item.AnswerSegmentID,
		&item.SubmissionPageID, &item.Type, &item.Geometry.CoordinateSpace,
		&item.Geometry.X, &item.Geometry.Y, &item.Geometry.Width, &item.Geometry.Height,
		&payload, &item.Content, &item.Visibility, &item.Revision,
		&item.CreatedBy, &item.UpdatedBy, &item.CreatedAt, &item.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Annotation{}, ErrNotFound
	}
	if err != nil {
		return Annotation{}, err
	}
	if err := json.Unmarshal(payload, &item.Payload); err != nil {
		return Annotation{}, err
	}
	item.CreatedAt, item.UpdatedAt = item.CreatedAt.UTC(), item.UpdatedAt.UTC()
	return item, nil
}

func annotationColumns() string {
	return `id::text, tenant_id::text, review_task_id::text, answer_segment_id::text,
submission_page_id::text, annotation_type, coordinate_space, x::float8, y::float8,
width::float8, height::float8, payload, content, visibility, revision,
created_by::text, updated_by::text, created_at, updated_at`
}
