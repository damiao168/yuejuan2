package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"edugrade-enterprise/services/api-gateway/internal/segment"
)

func simulationQuestionPage(questionNo string) int {
	if questionNumber(questionNo) >= 17 {
		return 2
	}
	return 1
}

func (run *candidateImport) writeConfiguredSegments(ctx context.Context, readyRevision int) (map[string]string, error) {
	tx, err := run.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// 换页和质量更新也使用父答卷行锁。锁内核对状态回执，避免新版本沿用旧页面生成片段。
	var locked bool
	err = tx.QueryRowContext(ctx, `
SELECT true FROM submission
WHERE tenant_id=$1::uuid AND id=$2::uuid AND exam_id=$3::uuid AND candidate_no=$4 AND collected_by=$5::uuid
  AND revision=$6 AND status='ready_for_ocr' AND quality_status='passed' AND deleted_at IS NULL
FOR UPDATE`, run.users.tenantID, run.submissionID, run.examID, run.candidate.CandidateNo, run.users.adminID, readyRevision).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("quality-checked submission revision changed before segmentation")
	}
	if err != nil {
		return nil, err
	}

	inputs, err := run.configuredSegmentInputs(ctx, tx)
	if err != nil {
		return nil, err
	}
	segments := make(map[string]string, len(inputs))
	for _, input := range inputs {
		bbox, err := json.Marshal(input.BBox)
		if err != nil {
			return nil, err
		}
		var id, questionID, questionNo, pageID string
		// 重放不能更新旧片段，否则即使字段未变，也会触发处理进度投影刷新。
		err = tx.QueryRowContext(ctx, `
INSERT INTO answer_segment(tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6::jsonb,'configured_answer_area','generated')
ON CONFLICT(tenant_id,submission_id,question_id) DO NOTHING
RETURNING id::text,question_id::text,question_no,submission_page_id::text`,
			input.TenantID, input.SubmissionID, input.SubmissionPageID, input.QuestionID, input.QuestionNo, bbox).Scan(&id, &questionID, &questionNo, &pageID)
		if errors.Is(err, sql.ErrNoRows) {
			// 用单独的查询读取冲突行，核对所属页和坐标后才复用它的 ID。
			err = tx.QueryRowContext(ctx, `
SELECT id::text,question_id::text,question_no,submission_page_id::text FROM answer_segment
WHERE tenant_id=$1::uuid AND submission_id=$2::uuid AND submission_page_id=$3::uuid AND question_id=$4::uuid
  AND question_no=$5 AND bbox=$6::jsonb AND deleted_at IS NULL
FOR SHARE`, input.TenantID, input.SubmissionID, input.SubmissionPageID, input.QuestionID, input.QuestionNo, bbox).Scan(&id, &questionID, &questionNo, &pageID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("existing segment does not match %s and its submission page", input.QuestionNo)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("write segment for %s: %w", input.QuestionNo, err)
		}
		if id == "" || questionID != input.QuestionID || questionNo != input.QuestionNo || pageID != input.SubmissionPageID {
			return nil, fmt.Errorf("segment receipt does not match %s and its submission page", input.QuestionNo)
		}
		segments[questionNo] = id
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return segments, nil
}

func (run *candidateImport) configuredSegmentInputs(ctx context.Context, tx *sql.Tx) ([]segment.CreateSegmentInput, error) {
	// 读取实际保存的答题区与提交页，并核对它们来自本次导入。题目锁保持坐标直到片段落盘。
	rows, err := tx.QueryContext(ctx, `
SELECT q.id::text,q.question_no,q.answer_area,COALESCE(p.id::text,''),COALESCE(p.file_asset_id::text,'')
FROM question q
LEFT JOIN submission_page p ON p.tenant_id=q.tenant_id AND p.submission_id=$3::uuid AND p.deleted_at IS NULL
  AND to_jsonb(p.page_no)=q.answer_area->'page'
WHERE q.tenant_id=$1::uuid AND q.exam_id=$2::uuid AND q.deleted_at IS NULL AND q.status<>'deleted'
ORDER BY q.sort_order,q.question_no
FOR SHARE OF q`, run.users.tenantID, run.examID, run.submissionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	inputs := make([]segment.CreateSegmentInput, 0, len(run.data.Questions))
	seen := make(map[string]bool, len(run.data.Questions))
	for rows.Next() {
		var questionID, questionNo, pageID, assetID string
		var rawArea []byte
		if err := rows.Scan(&questionID, &questionNo, &rawArea, &pageID, &assetID); err != nil {
			return nil, err
		}
		if questionID == "" || run.questions.questionIDs[questionNo] != questionID || seen[questionNo] {
			return nil, fmt.Errorf("unexpected configured question %s", questionNo)
		}
		seen[questionNo] = true
		var area map[string]any
		if err := json.Unmarshal(rawArea, &area); err != nil {
			return nil, fmt.Errorf("read answer area for %s: %w", questionNo, err)
		}
		// 题目存储用 width/height，片段解析器读取 w/h。只转换当前投影，保留已锁定的题目配置。
		if width, ok := area["width"]; ok {
			area["w"] = width
		}
		if height, ok := area["height"]; ok {
			area["h"] = height
		}
		pageNo, bbox, err := segment.ParseAnswerArea(area)
		if err != nil {
			return nil, fmt.Errorf("answer area for %s: %w", questionNo, err)
		}
		if pageNo != simulationQuestionPage(questionNo) || pageNo > len(run.pages) || pageID == "" || assetID == "" {
			return nil, fmt.Errorf("configured page %d for %s does not match the imported pages", pageNo, questionNo)
		}
		page := run.pages[pageNo-1]
		if page.PageNo != pageNo || page.ID != pageID || stringField(page.FileAsset, "id") != assetID {
			return nil, fmt.Errorf("configured page %d for %s does not match the imported file", pageNo, questionNo)
		}
		inputs = append(inputs, segment.CreateSegmentInput{
			TenantID: run.users.tenantID, SubmissionID: run.submissionID, SubmissionPageID: pageID,
			QuestionID: questionID, QuestionNo: questionNo, BBox: bbox,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(inputs) == 0 || len(inputs) != len(run.data.Questions) {
		return nil, fmt.Errorf("configured %d segments, want %d", len(inputs), len(run.data.Questions))
	}
	return inputs, nil
}
