package paper

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func (s *PostgresStore) insertAnswerKey(ctx context.Context, tx *sql.Tx, tenantID string, questionID string, userID string, version string, input AnswerKeyInput) (AnswerKey, error) {
	standard, _ := json.Marshal(input.StandardAnswer)
	equiv, _ := json.Marshal(input.EquivalentAnswers)
	tolerance, _ := json.Marshal(input.Tolerance)
	row := tx.QueryRowContext(ctx, `
INSERT INTO question_answer_key (tenant_id, question_id, answer_version, standard_answer, equivalent_answers, tolerance, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id::text
`, tenantID, questionID, version, standard, equiv, tolerance, userID)
	var id string
	if err := row.Scan(&id); err != nil {
		return AnswerKey{}, err
	}
	return AnswerKey{ID: id, QuestionID: questionID, AnswerVersion: version, StandardAnswer: input.StandardAnswer, EquivalentAnswers: input.EquivalentAnswers, Tolerance: input.Tolerance}, nil
}

func ensurePaperBelongsToExam(ctx context.Context, tx *sql.Tx, tenantID string, examID string, paperID string) error {
	if paperID == "" {
		return nil
	}
	// 兼容旧文本条件：可选试卷的非规范标识视为未找到。
	if !db.IsCanonicalUUID(paperID) {
		return ErrNotFound
	}
	var exists int
	err := tx.QueryRowContext(ctx, `
SELECT 1
FROM exam_paper
WHERE tenant_id = $1 AND exam_id = $2 AND id = $3::uuid AND deleted_at IS NULL
`, tenantID, examID, paperID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// 状态检查和后续配置写入必须共用事务；考试行锁使就绪确认与配置修改串行。
func ensureExamPaperMutableTx(ctx context.Context, tx *sql.Tx, tenantID, examID string) error {
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM exam WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, examID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if status != "draft" && status != "configured" {
		return ErrExamFrozen
	}
	return nil
}

type questionScanner interface {
	Scan(dest ...any) error
}

func scanQuestion(row questionScanner, out *Question, additionalColumns ...any) error {
	var kp, area []byte
	destinations := []any{&out.ID, &out.TenantID, &out.ExamID, &out.ExamPaperID, &out.QuestionNo, &out.QuestionType, &out.Score, &out.Stem, &kp, &area, &out.SortOrder, &out.Status}
	if err := row.Scan(append(destinations, additionalColumns...)...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_ = json.Unmarshal(kp, &out.KnowledgePoints)
	if len(area) > 0 {
		_ = json.Unmarshal(area, &out.AnswerArea)
	}
	return nil
}

func contentHash(parts ...[]byte) string {
	hash := sha256.New()
	for _, part := range parts {
		_, _ = hash.Write(part)
	}
	return hex.EncodeToString(hash.Sum(nil))
}
