package grading

import (
	"context"
	"database/sql"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

const (
	questionGradeEvidenceColumn = "question_grade.evidence"
)

// scoringReviewCause 同时记录复核队列来源和具体原因，二者共同决定这项人工工作的含义。
type scoringReviewCause struct {
	source string
	reason string
}

// confirmedOMRAnswer 关联本次回调刚写入的候选和答案，不能改成按时间查找最新答案。
type confirmedOMRAnswer struct {
	segmentID         string
	candidateID       string
	answerID          string
	minimumConfidence float64
}

func (s *PostgresStore) GetOMRRun(ctx context.Context, tenantID, id string) (OMRRun, error) {
	return scanOMRRun(s.db.QueryRowContext(ctx, omrRunQuery, tenantID, id))
}

const omrRunQuery = `SELECT o.id::text,o.tenant_id::text,o.scoring_run_id::text,o.answer_segment_id::text,s.exam_id::text,COALESCE(o.runtime_task_id::text,''),o.status,COALESCE(o.decision,''),o.confidence,o.measurements,o.selected_options,COALESCE(o.overlay_file_asset_id::text,''),o.crop_sha256,COALESCE(o.reference_file_asset_id::text,''),COALESCE(o.reference_sha256,''),COALESCE(o.calibration_session_id::text,''),COALESCE(o.calibration_evidence_hash,''),o.profile_version,o.profile_hash,o.auto_confirm_min_confidence,o.auto_confirm_eligible,o.auto_confirm_reason FROM omr_run o JOIN scoring_run s ON s.tenant_id=o.tenant_id AND s.id=o.scoring_run_id WHERE o.tenant_id=$1::uuid AND o.id=$2::uuid AND o.deleted_at IS NULL`

func scanOMRRun(row *sql.Row) (OMRRun, error) {
	var out OMRRun
	var confidence sql.NullFloat64
	var measurements, selected []byte
	err := row.Scan(&out.ID, &out.TenantID, &out.ScoringRunID, &out.AnswerSegmentID, &out.ExamID, &out.RuntimeTaskID, &out.Status, &out.Decision, &confidence, &measurements, &selected, &out.OverlayFileAssetID, &out.CropSHA256, &out.ReferenceFileAssetID, &out.ReferenceSHA256, &out.CalibrationSessionID, &out.CalibrationEvidenceHash, &out.ProfileVersion, &out.ProfileHash, &out.AutoConfirmMinConfidence, &out.AutoConfirmEligible, &out.AutoConfirmReason)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if confidence.Valid {
		v := confidence.Float64
		out.Confidence = &v
	}
	if err := decodeJSONB(measurements, &out.Measurements, "omr_run.measurements"); err != nil {
		return out, err
	}
	if err := decodeJSONB(selected, &out.SelectedOptions, "omr_run.selected_options"); err != nil {
		return out, err
	}
	return out, nil
}

func (s *PostgresStore) ApplyOMRResult(ctx context.Context, tenantID, id, actorID string, input OMRResultInput, engine *Engine) (OMRRun, *QuestionGrade, error) {
	run, grade, _, err := s.SubmitOMRResultCommand(ctx, tenantID, id, actorID, input, engine)
	return run, grade, err
}

// SubmitOMRResultCommand 在同一事务内保存评分事实和首次响应；只有首次提交才触发完成审计。
func (s *PostgresStore) SubmitOMRResultCommand(ctx context.Context, tenantID, id, actorID string, input OMRResultInput, engine *Engine) (OMRRun, *QuestionGrade, bool, error) {
	measurements, selected, err := encodeOMRResultInput(input)
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	defer tx.Rollback()
	// 取消也先锁父运行；回调持有相同顺序，避免运行与 OMR 子记录互相等待。
	var parentStatus string
	if err := tx.QueryRowContext(ctx, `SELECT run.status FROM scoring_run run JOIN omr_run omr ON omr.tenant_id=run.tenant_id AND omr.scoring_run_id=run.id WHERE omr.tenant_id=$1::uuid AND omr.id=$2::uuid AND omr.deleted_at IS NULL AND run.deleted_at IS NULL FOR UPDATE OF run`, tenantID, id).Scan(&parentStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OMRRun{}, nil, false, ErrNotFound
		}
		return OMRRun{}, nil, false, err
	}
	var currentStatus, boundTaskID string
	if err = tx.QueryRowContext(ctx, `SELECT status,COALESCE(runtime_task_id::text,'') FROM omr_run
WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, id).Scan(&currentStatus, &boundTaskID); err != nil {
		return OMRRun{}, nil, false, err
	}
	if boundTaskID != input.TaskID {
		return OMRRun{}, nil, false, workerruntime.ErrLeaseMismatch
	}
	// 已完成的回调只能读取旧回执。重新识别会让原运行失效，不能根据当前裁图或成绩重算响应。
	if currentStatus == "completed" || currentStatus == "invalidated" {
		task, err := lockOMRCompletionTask(ctx, tx, tenantID, id, input)
		if err != nil {
			return OMRRun{}, nil, false, err
		}
		run, grade, err := replayOMRReceipt(ctx, tx, task, input)
		return run, grade, false, err
	}
	var expectedProfileVersion, expectedProfileHash, expectedReferenceAssetID, expectedReferenceSHA256, expectedCalibrationID, expectedCalibrationEvidenceHash, calibrationStatus, calibrationEvidenceHash, autoConfirmReason, expectedCropHash, currentCropHash string
	var autoConfirmEligible bool
	var autoConfirmMinimumConfidence float64
	if err = tx.QueryRowContext(ctx, `SELECT o.profile_version,o.profile_hash,COALESCE(o.reference_file_asset_id::text,''),COALESCE(o.reference_sha256,''),COALESCE(o.calibration_session_id::text,''),COALESCE(o.calibration_evidence_hash,''),COALESCE(c.status,''),COALESCE(c.evidence_hash,''),o.auto_confirm_min_confidence,o.auto_confirm_eligible,o.auto_confirm_reason,o.crop_sha256,seg.crop_sha256 FROM omr_run o JOIN answer_segment seg ON seg.tenant_id=o.tenant_id AND seg.id=o.answer_segment_id AND seg.deleted_at IS NULL LEFT JOIN omr_calibration_session c ON c.tenant_id=o.tenant_id AND c.id=o.calibration_session_id WHERE o.tenant_id=$1::uuid AND o.id=$2::uuid AND o.deleted_at IS NULL FOR UPDATE OF o,seg`, tenantID, id).Scan(&expectedProfileVersion, &expectedProfileHash, &expectedReferenceAssetID, &expectedReferenceSHA256, &expectedCalibrationID, &expectedCalibrationEvidenceHash, &calibrationStatus, &calibrationEvidenceHash, &autoConfirmMinimumConfidence, &autoConfirmEligible, &autoConfirmReason, &expectedCropHash, &currentCropHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return OMRRun{}, nil, false, ErrNotFound
		}
		return OMRRun{}, nil, false, err
	}
	if parentStatus != "processing" {
		return OMRRun{}, nil, false, ErrInvalidTransition
	}
	// 裁图已被配准修正替换时，旧任务只保留原运行历史，不能覆盖新输入的当前候选。
	if expectedCropHash != currentCropHash {
		return OMRRun{}, nil, false, ErrRevisionConflict
	}
	if input.ProfileVersion != expectedProfileVersion || input.ProfileHash != expectedProfileHash || input.ReferenceSHA256 != expectedReferenceSHA256 {
		return OMRRun{}, nil, false, ErrInvalidInput
	}
	// 任务排队后校准可能被撤销，或历史批准漏计了现在会自动接受的空白/多选错例；识别事实保留，但必须转人工。
	if expectedCalibrationID != "" {
		calibrationValid := calibrationStatus == "approved" && calibrationEvidenceHash == expectedCalibrationEvidenceHash
		if calibrationValid {
			calibrationValid, err = omrCalibrationEvidenceAllowsAutoConfirmTx(ctx, tx, tenantID, expectedCalibrationID)
			if err != nil {
				return OMRRun{}, nil, false, err
			}
		}
		if !calibrationValid {
			autoConfirmEligible = false
			autoConfirmReason = paper.OMRAutoConfirmReasonCalibrationRevoked
			if _, err = tx.ExecContext(ctx, `UPDATE omr_run SET auto_confirm_eligible=false,auto_confirm_reason=$3,updated_at=now() WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, id, autoConfirmReason); err != nil {
				return OMRRun{}, nil, false, err
			}
		}
	}
	task, err := lockOMRCompletionTask(ctx, tx, tenantID, id, input)
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	if task.Status == workerruntime.StatusSucceeded {
		return OMRRun{}, nil, false, workerruntime.ErrConflict
	}
	if actorID == "" {
		// 跨租户服务账户没有学校用户 ID；评分事实沿用创建任务的校内身份。
		actorID = task.CreatedBy
	}
	var segmentID, scoringRunID string
	// 可重试失败是临时 Worker 故障留下的持久状态；新租约可以继续完成，旧租约仍由运行时完成检查拒绝。
	err = tx.QueryRowContext(ctx, `
UPDATE omr_run o
SET status='completed',decision=$3,confidence=$4,measurements=$5::jsonb,selected_options=$6::jsonb,
  overlay_file_asset_id=$7::uuid,result_version=$8,duration_ms=$9,completed_at=now(),updated_at=now()
FROM scoring_run sr
WHERE o.tenant_id=$1::uuid AND o.id=$2::uuid AND o.status IN ('queued','processing','retryable_error')
	  AND o.runtime_task_id=$10::uuid
  AND sr.tenant_id=o.tenant_id AND sr.id=o.scoring_run_id AND sr.status='processing'
RETURNING o.answer_segment_id::text,o.scoring_run_id::text`, tenantID, id, input.Decision, input.Confidence, measurements, selected, input.OverlayFileAssetID, input.ResultVersion, input.DurationMS, task.ID).Scan(&segmentID, &scoringRunID)
	if errors.Is(err, sql.ErrNoRows) {
		return OMRRun{}, nil, false, ErrRevisionConflict
	}
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	evidence, err := json.Marshal(map[string]any{
		"measurements":                input.Measurements,
		"thresholds":                  input.Thresholds,
		"needs_human_review":          input.NeedsHumanReview,
		"profile_version":             expectedProfileVersion,
		"profile_hash":                expectedProfileHash,
		"reference_file_asset_id":     expectedReferenceAssetID,
		"reference_sha256":            expectedReferenceSHA256,
		"calibration_session_id":      expectedCalibrationID,
		"calibration_evidence_hash":   expectedCalibrationEvidenceHash,
		"auto_confirm_min_confidence": autoConfirmMinimumConfidence,
		"auto_confirm_eligible":       autoConfirmEligible,
		"auto_confirm_reason":         autoConfirmReason,
		"overlay_file_asset_id":       input.OverlayFileAssetID,
		"overlay_sha256":              input.OverlaySHA256,
	})
	if err != nil {
		return OMRRun{}, nil, false, ErrInvalidInput
	}
	_, err = tx.ExecContext(ctx, `UPDATE answer_candidate SET is_current=false WHERE tenant_id=$1::uuid AND answer_segment_id=$2::uuid AND is_current`, tenantID, segmentID)
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	answerText := strings.Join(input.Selected, ",")
	var questionType string
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(run.rule_snapshot->'questions'->(seg.question_id::text)->>'question_type',q.question_type) FROM answer_segment seg JOIN question q ON q.tenant_id=seg.tenant_id AND q.id=seg.question_id JOIN scoring_run run ON run.tenant_id=seg.tenant_id AND run.id=$3::uuid WHERE seg.tenant_id=$1::uuid AND seg.id=$2::uuid`, tenantID, segmentID, scoringRunID).Scan(&questionType); err != nil {
		return OMRRun{}, nil, false, err
	}
	decision := input.Decision
	if omrResultCanAutoConfirmForQuestion(input, questionType, autoConfirmEligible, autoConfirmMinimumConfidence) {
		decision = "confirmed"
	}
	presence := "present"
	if input.Decision == "blank" {
		presence = "blank"
	}
	var candidateID string
	// 只有旧运行的空快照能回退到最新版本。已有冻结内容时，历史 JSON 里的其他 UUID 拼法仍不匹配。
	err = tx.QueryRowContext(ctx, `
INSERT INTO answer_candidate (
  tenant_id,answer_segment_id,scoring_run_id,exam_question_snapshot_id,source,payload,display_text,
  confidence,decision,evidence,engine_version,profile_version,input_hash,is_current,created_by
)
SELECT $1::uuid,$2::uuid,$3::uuid,eqs.id,'omr',jsonb_build_object('answers',$4::jsonb,'presence',$11::text),
  $5,$6,$7,$8::jsonb,'opencv-omr-v1',$9,seg.crop_sha256,true,$10::uuid
FROM answer_segment seg
JOIN scoring_run run ON run.tenant_id=seg.tenant_id AND run.id=$3::uuid
JOIN LATERAL (
  (
    SELECT snapshot.id FROM exam_question_snapshot snapshot
    WHERE run.rule_snapshot='{}'::jsonb AND snapshot.tenant_id=seg.tenant_id AND snapshot.question_id=seg.question_id
    ORDER BY snapshot.snapshot_version DESC
    LIMIT 1
  )
  UNION ALL
  SELECT snapshot.id FROM exam_question_snapshot snapshot
  CROSS JOIN LATERAL (
    SELECT run.rule_snapshot->'questions'->(seg.question_id::text)->'assessment_snapshot'->>'id' AS id_text
  ) frozen
  WHERE snapshot.tenant_id=seg.tenant_id AND snapshot.question_id=seg.question_id
    AND snapshot.id=CASE WHEN frozen.id_text COLLATE "C" ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
      THEN frozen.id_text::uuid END
) eqs ON true
WHERE seg.tenant_id=$1::uuid AND seg.id=$2::uuid
RETURNING id::text`, tenantID, segmentID, scoringRunID, selected, answerText, input.Confidence, decision, evidence, expectedProfileVersion, actorID, presence).Scan(&candidateID)
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	var answerID string
	err = tx.QueryRowContext(ctx, `INSERT INTO answer_segment_answer(tenant_id,answer_segment_id,answer_text,answer_payload,source,confidence,recorded_by) VALUES($1::uuid,$2::uuid,$3,jsonb_build_object('answers',$4::jsonb,'presence',$7::text), 'omr',$5,$6::uuid) RETURNING id::text`, tenantID, segmentID, answerText, selected, input.Confidence, actorID, presence).Scan(&answerID)
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	var questionGrade *QuestionGrade
	if decision != "confirmed" {
		// 未取得服务端资格时，清晰观察仍按本轮冻结规则给教师提供建议。
		// 建议附在对应候选证据中，不伪装成已确认的 question_grade。
		if engine != nil && omrResultCanAutoConfirmForQuestion(input, questionType, true, 0.9) {
			contextValue, contextErr := s.loadContextForAnswerTx(ctx, tx, tenantID, segmentID, answerID)
			if contextErr != nil {
				return OMRRun{}, nil, false, contextErr
			}
			contextValue, ruleID, contextErr := applyFrozenScoringRunContextTx(ctx, tx, tenantID, scoringRunID, contextValue)
			if contextErr == nil {
				suggestion, gradeErr := engine.Grade(contextValue)
				if presence == "blank" {
					suggestion = applyInputConfidence(contextValue, finalize(engine.baseGrade(contextValue, "omr_explicit_blank")))
					gradeErr = nil
				}
				if gradeErr == nil {
					raw, marshalErr := json.Marshal(map[string]any{"suggested_score": suggestion.SuggestedScore, "max_score": suggestion.MaxScore, "scoring_rule_id": ruleID, "confidence": suggestion.Confidence})
					if marshalErr != nil {
						return OMRRun{}, nil, false, marshalErr
					}
					if _, updateErr := tx.ExecContext(ctx, `UPDATE answer_candidate SET evidence=evidence || jsonb_build_object('rule_suggestion',$3::jsonb) WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, candidateID, raw); updateErr != nil {
						return OMRRun{}, nil, false, updateErr
					}
				}
			}
		}
		err = s.insertScoringReviewTaskTx(ctx, tx, tenantID, segmentID, scoringRunID, actorID, scoringReviewCause{source: "omr_ambiguous", reason: omrReviewReasonForQuestion(input, questionType, autoConfirmEligible, autoConfirmReason, autoConfirmMinimumConfidence)})
	} else {
		answer := confirmedOMRAnswer{segmentID: segmentID, candidateID: candidateID, answerID: answerID, minimumConfidence: autoConfirmMinimumConfidence}
		questionGrade, err = s.gradeConfirmedOMRAnswerTx(ctx, tx, tenantID, scoringRunID, actorID, answer, engine)
	}
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	if _, err = s.refreshScoringRunTx(ctx, tx, tenantID, scoringRunID); err != nil {
		return OMRRun{}, nil, false, err
	}
	run, err := scanOMRRun(tx.QueryRowContext(ctx, omrRunQuery, tenantID, id))
	if err != nil {
		return OMRRun{}, nil, false, err
	}
	if err = saveOMRReceipt(ctx, tx, task, input, run, questionGrade); err != nil {
		return OMRRun{}, nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return OMRRun{}, nil, false, err
	}
	return run, questionGrade, true, nil
}

// encodeOMRResultInput 在开启事务前完成输入检查和编码，避免无效结果取得运行锁。
func encodeOMRResultInput(input OMRResultInput) ([]byte, []byte, error) {
	if input.Decision != "selected" && input.Decision != "blank" && input.Decision != "multiple" && input.Decision != "ambiguous" {
		return nil, nil, ErrInvalidInput
	}
	if math.IsNaN(input.Confidence) || math.IsInf(input.Confidence, 0) || input.Confidence < 0 || input.Confidence > 1 || input.ResultVersion == "" || strings.TrimSpace(input.ProfileVersion) == "" || strings.TrimSpace(input.ProfileHash) == "" {
		return nil, nil, ErrInvalidInput
	}
	labels := map[string]bool{}
	for _, label := range input.Selected {
		if strings.TrimSpace(label) == "" || labels[label] {
			return nil, nil, ErrInvalidInput
		}
		labels[label] = true
	}
	if input.Decision == "blank" && len(input.Selected) != 0 || input.Decision == "selected" && len(input.Selected) == 0 || input.Decision == "multiple" && len(input.Selected) < 2 {
		return nil, nil, ErrInvalidInput
	}
	measurements, err := json.Marshal(input.Measurements)
	if err != nil {
		return nil, nil, ErrInvalidInput
	}
	selected, err := json.Marshal(input.Selected)
	if err != nil {
		return nil, nil, ErrInvalidInput
	}
	return measurements, selected, nil
}

// omrRuntimeResult 是 Worker Runtime 幂等哈希使用的精确语义载荷。
// 全部持久化 OMR 决策输入都放在此处，防止同一结果版本的重放静默改变持久化事实。
func omrRuntimeResult(id string, input OMRResultInput) map[string]any {
	return map[string]any{
		"omr_run_id":            id,
		"result_version":        input.ResultVersion,
		"decision":              input.Decision,
		"selected":              input.Selected,
		"confidence":            input.Confidence,
		"needs_human_review":    input.NeedsHumanReview,
		"measurements":          input.Measurements,
		"profile_version":       input.ProfileVersion,
		"profile_hash":          input.ProfileHash,
		"reference_sha256":      input.ReferenceSHA256,
		"thresholds":            input.Thresholds,
		"overlay_file_asset_id": input.OverlayFileAssetID,
		"overlay_sha256":        input.OverlaySHA256,
	}
}
