package paper

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

func (s *PostgresStore) CreateQuestion(ctx context.Context, tenantID string, examID string, userID string, input CreateQuestionInput) (Question, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Question{}, err
	}
	defer tx.Rollback()
	if err := ensureExamPaperMutableTx(ctx, tx, tenantID, examID); err != nil {
		return Question{}, err
	}
	if err := ensurePaperBelongsToExam(ctx, tx, tenantID, examID, input.ExamPaperID); err != nil {
		return Question{}, err
	}
	kp, _ := json.Marshal(input.KnowledgePoints)
	area, _ := json.Marshal(input.AnswerArea)
	options, _ := json.Marshal(wireList(input.Options))
	sortOrder := input.SortOrder
	if sortOrder == 0 {
		_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) + 1 FROM question WHERE tenant_id = $1 AND exam_id = $2`, tenantID, examID).Scan(&sortOrder)
	}
	row := tx.QueryRowContext(ctx, `
INSERT INTO question (tenant_id, exam_id, exam_paper_id, question_no, question_type, score, stem, knowledge_points, answer_area, sort_order, status, parent_question_no, subquestion_no, options)
VALUES ($1, $2, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, $10, 'active', $11, $12, $13)
RETURNING id::text, tenant_id::text, exam_id::text, COALESCE(exam_paper_id::text, ''), question_no, question_type, score::float8, COALESCE(stem, ''), knowledge_points, answer_area, sort_order, status
`, tenantID, examID, input.ExamPaperID, input.QuestionNo, input.QuestionType, input.Score, input.Stem, kp, area, sortOrder, input.ParentQuestionNo, input.SubquestionNo, options)
	var out Question
	if err := scanQuestion(row, &out); err != nil {
		return Question{}, err
	}
	if input.AnswerKey != nil {
		key, err := s.insertAnswerKey(ctx, tx, tenantID, out.ID, userID, "v1", *input.AnswerKey)
		if err != nil {
			return Question{}, err
		}
		out.AnswerKey = &key
	}
	out.ParentQuestionNo, out.SubquestionNo, out.Options = input.ParentQuestionNo, input.SubquestionNo, wireList(input.Options)
	if err := tx.Commit(); err != nil {
		return Question{}, err
	}
	return out, nil
}

func (s *PostgresStore) ListQuestions(ctx context.Context, tenantID string, examID string) ([]Question, error) {
	return listQuestions(ctx, s.db, tenantID, examID)
}

func listQuestions(ctx context.Context, queryer postgresQueryer, tenantID string, examID string) ([]Question, error) {
	// 列表也用于导入和就绪确认。题目与各自的最新关联记录在同一条语句中读取，
	// 避免逐题往返，也避免读取期间的新版本混入本次题目列表。
	rows, err := queryer.QueryContext(ctx, `
SELECT q.id::text, q.tenant_id::text, q.exam_id::text, COALESCE(q.exam_paper_id::text, ''),
       q.question_no, q.question_type, q.score::float8, COALESCE(q.stem, ''), q.knowledge_points, q.answer_area,
       q.sort_order, q.status, q.source_type, COALESCE(q.source_bank_item_id::text, ''),
       COALESCE(q.source_bank_item_version_id::text, ''), COALESCE(q.source_content_hash, ''),
       q.bank_content, q.parent_question_no, q.subquestion_no, q.options, q.score_source,
       COALESCE(q.paper_import_id::text, ''), COALESCE(q.paper_import_candidate_id, ''), q.paper_import_source_refs,
       COALESCE(config.archetype_code, q.assessment_archetype, ''),
       COALESCE(ak.id::text, ''), COALESCE(ak.answer_version, ''), ak.standard_answer, ak.equivalent_answers,
       ak.tolerance, COALESCE(ak.paper_import_id::text, ''), COALESCE(ak.paper_import_candidate_id, ''), ak.paper_import_source_refs,
       COALESCE(r.id::text, ''), COALESCE(r.version, ''), COALESCE(r.status, ''), COALESCE(r.max_score::float8, 0),
       r.points, r.deductions, r.examples, COALESCE(r.paper_import_id::text, ''),
       COALESCE(r.paper_import_candidate_id, ''), r.paper_import_source_refs,
       COALESCE(sol.id::text, ''), COALESCE(sol.paper_import_id::text, ''), COALESCE(sol.solution_version, ''),
       COALESCE(sol.raw_text, ''), sol.steps, sol.source_refs, COALESCE(sol.verification_status, ''),
       COALESCE(m.id::text, ''), COALESCE(m.mode, ''), COALESCE(m.revision, 0), COALESCE(m.content_hash, ''),
       material_items.payloads
FROM question q
LEFT JOIN question_assessment_config config
       ON config.tenant_id = q.tenant_id AND config.exam_id = q.exam_id AND config.question_id = q.id
LEFT JOIN LATERAL (
    SELECT id, answer_version, standard_answer, equivalent_answers, tolerance,
           paper_import_id, paper_import_candidate_id, paper_import_source_refs
    FROM question_answer_key
    WHERE tenant_id = q.tenant_id AND question_id = q.id AND deleted_at IS NULL
    ORDER BY created_at DESC LIMIT 1
) ak ON true
LEFT JOIN LATERAL (
    SELECT qr.id, rv.version, qr.status, qr.max_score, qr.points, qr.deductions, qr.examples,
           qr.paper_import_id, qr.paper_import_candidate_id, qr.paper_import_source_refs
    FROM question_rubric qr
    JOIN rubric_version rv ON rv.tenant_id = qr.tenant_id AND rv.id = qr.rubric_version_id
    WHERE qr.tenant_id = q.tenant_id AND qr.question_id = q.id AND qr.deleted_at IS NULL
    ORDER BY qr.created_at DESC LIMIT 1
) r ON true
LEFT JOIN LATERAL (
    SELECT id, paper_import_id, solution_version, raw_text, steps, source_refs, verification_status
    FROM question_solution
    WHERE tenant_id = q.tenant_id AND question_id = q.id AND deleted_at IS NULL
    ORDER BY created_at DESC, id DESC LIMIT 1
) sol ON true
LEFT JOIN LATERAL (
    SELECT id, mode, revision, content_hash
    FROM question_reference_manifest
    WHERE tenant_id = q.tenant_id AND exam_id = q.exam_id AND question_id = q.id
    ORDER BY revision DESC LIMIT 1
) m ON true
LEFT JOIN LATERAL (
    SELECT jsonb_agg(payload ORDER BY ordinal) AS payloads
    FROM question_reference_manifest_item
    WHERE tenant_id = q.tenant_id AND manifest_id = m.id
) material_items ON true
WHERE q.tenant_id = $1 AND q.exam_id = $2 AND q.deleted_at IS NULL AND q.status <> 'deleted'
ORDER BY q.sort_order, q.question_no
`, tenantID, examID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Question{}
	for rows.Next() {
		var item Question
		if err := scanListedQuestion(rows, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanListedQuestion(row questionScanner, item *Question) error {
	var key AnswerKey
	var rubric Rubric
	var solution QuestionSolution
	var materials ReferenceMaterialBinding
	var options, bankContent, questionRefs, standard, equivalents, tolerance, keyRefs []byte
	var points, deductions, examples, rubricRefs, steps, solutionRefs, materialItems []byte
	if err := scanQuestion(row, item,
		&item.SourceType, &item.SourceBankItemID, &item.SourceBankItemVersionID, &item.SourceContentHash,
		&bankContent, &item.ParentQuestionNo, &item.SubquestionNo, &options, &item.ScoreSource,
		&item.PaperImportID, &item.PaperImportCandidateID, &questionRefs, &item.AssessmentArchetype,
		&key.ID, &key.AnswerVersion, &standard, &equivalents, &tolerance, &key.PaperImportID, &key.PaperImportCandidateID, &keyRefs,
		&rubric.ID, &rubric.Version, &rubric.Status, &rubric.MaxScore, &points, &deductions, &examples,
		&rubric.PaperImportID, &rubric.PaperImportCandidateID, &rubricRefs,
		&solution.ID, &solution.PaperImportID, &solution.SolutionVersion, &solution.RawText, &steps, &solutionRefs, &solution.VerificationStatus,
		&materials.ID, &materials.Mode, &materials.Revision, &materials.ContentHash, &materialItems,
	); err != nil {
		return err
	}
	if err := json.Unmarshal(options, &item.Options); err != nil {
		return err
	}
	if len(bankContent) > 0 {
		if err := json.Unmarshal(bankContent, &item.BankContent); err != nil {
			return err
		}
	}
	// 历史导入可能保存了无法解码的来源或评分字段。列表沿用各字段独立解码，保留同一记录中其余可读字段。
	_ = json.Unmarshal(questionRefs, &item.PaperImportSourceRefs)
	if key.ID != "" {
		key.QuestionID = item.ID
		_ = json.Unmarshal(standard, &key.StandardAnswer)
		_ = json.Unmarshal(equivalents, &key.EquivalentAnswers)
		_ = json.Unmarshal(tolerance, &key.Tolerance)
		_ = json.Unmarshal(keyRefs, &key.PaperImportSourceRefs)
		item.AnswerKey = &key
	}
	if rubric.ID != "" {
		rubric.QuestionID = item.ID
		_ = json.Unmarshal(points, &rubric.Points)
		_ = json.Unmarshal(deductions, &rubric.Deductions)
		_ = json.Unmarshal(examples, &rubric.Examples)
		_ = json.Unmarshal(rubricRefs, &rubric.PaperImportSourceRefs)
		item.Rubric = &rubric
	}
	if solution.ID != "" {
		solution.QuestionID = item.ID
		_ = json.Unmarshal(steps, &solution.Steps)
		_ = json.Unmarshal(solutionRefs, &solution.SourceRefs)
		item.Solution = &solution
	}
	if materials.ID != "" {
		// 清单绑定只返回内容身份和图片数，但仍校验最新清单的图片可读，缺失清单保留 nil。
		if len(materialItems) > 0 {
			var items []ReferenceMaterialItem
			if err := json.Unmarshal(materialItems, &items); err != nil {
				return err
			}
			materials.ImageCount = len(items)
		}
		item.ReferenceMaterials = &materials
	}
	return nil
}

func (s *PostgresStore) UpdateQuestion(ctx context.Context, tenantID string, id string, userID string, input UpdateQuestionInput) (Question, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Question{}, err
	}
	defer tx.Rollback()
	var current Question
	if err := scanQuestion(tx.QueryRowContext(ctx, `SELECT id::text,tenant_id::text,exam_id::text,COALESCE(exam_paper_id::text,''),question_no,question_type,score::float8,COALESCE(stem,''),knowledge_points,answer_area,sort_order,status FROM question WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL AND status<>'deleted' FOR UPDATE`, tenantID, id), &current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Question{}, ErrNotFound
		}
		return Question{}, err
	}
	if err := ensureExamPaperMutableTx(ctx, tx, tenantID, current.ExamID); err != nil {
		return Question{}, err
	}
	var currentOptions []byte
	if err := tx.QueryRowContext(ctx, `SELECT parent_question_no,subquestion_no,options FROM question WHERE tenant_id=$1 AND id=$2::uuid`, tenantID, id).Scan(&current.ParentQuestionNo, &current.SubquestionNo, &currentOptions); err != nil {
		return Question{}, err
	}
	if err := json.Unmarshal(currentOptions, &current.Options); err != nil {
		return Question{}, err
	}
	merged := current
	if input.ParentQuestionNo != nil {
		merged.ParentQuestionNo = *input.ParentQuestionNo
	}
	if input.SubquestionNo != nil {
		merged.SubquestionNo = *input.SubquestionNo
	}
	if input.Options != nil {
		merged.Options = wireList(*input.Options)
	}
	if input.QuestionNo != nil {
		merged.QuestionNo = *input.QuestionNo
	}
	if input.QuestionType != nil {
		merged.QuestionType = *input.QuestionType
	}
	if input.Score != nil {
		merged.Score = *input.Score
	}
	if input.Stem != nil {
		merged.Stem = *input.Stem
	}
	if input.KnowledgePoints != nil {
		merged.KnowledgePoints = cloneStrings(*input.KnowledgePoints)
	}
	if input.AnswerArea != nil {
		merged.AnswerArea = cloneMap(*input.AnswerArea)
	}
	if input.SortOrder != nil {
		merged.SortOrder = *input.SortOrder
	}
	kp, _ := json.Marshal(merged.KnowledgePoints)
	area, _ := json.Marshal(merged.AnswerArea)
	options, _ := json.Marshal(wireList(merged.Options))
	row := tx.QueryRowContext(ctx, `
UPDATE question
SET question_no = $3, question_type = $4, score = $5, stem = $6, knowledge_points = $7, answer_area = $8, sort_order = $9, parent_question_no=$10, subquestion_no=$11, options=$12, score_source=CASE WHEN $13 THEN 'human' ELSE score_source END, updated_at = now()
WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL
RETURNING id::text, tenant_id::text, exam_id::text, COALESCE(exam_paper_id::text, ''), question_no, question_type, score::float8, COALESCE(stem, ''), knowledge_points, answer_area, sort_order, status
`, tenantID, id, merged.QuestionNo, merged.QuestionType, merged.Score, merged.Stem, kp, area, merged.SortOrder, merged.ParentQuestionNo, merged.SubquestionNo, options, input.Score != nil)
	var out Question
	if err := scanQuestion(row, &out); err != nil {
		return Question{}, err
	}
	if input.AnswerKey != nil {
		key, err := s.insertAnswerKey(ctx, tx, tenantID, out.ID, userID, "v2", *input.AnswerKey)
		if err != nil {
			return Question{}, err
		}
		out.AnswerKey = &key
	}
	out.ParentQuestionNo, out.SubquestionNo, out.Options = merged.ParentQuestionNo, merged.SubquestionNo, wireList(merged.Options)
	if err := tx.Commit(); err != nil {
		return Question{}, err
	}
	return out, nil
}

func (s *PostgresStore) DeleteQuestion(ctx context.Context, tenantID string, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var examID string
	if err := tx.QueryRowContext(ctx, `SELECT exam_id::text FROM question WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL AND status<>'deleted' FOR UPDATE`, tenantID, id).Scan(&examID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if err := ensureExamPaperMutableTx(ctx, tx, tenantID, examID); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE question SET status = 'deleted', deleted_at = now(), updated_at = now() WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL`, tenantID, id)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}
