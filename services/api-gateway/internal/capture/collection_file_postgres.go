package capture

import (
	"context"
	"database/sql"
	"strings"

	"github.com/google/uuid"
)

// 仅供排除命令恢复时检查考试作用域，包含已排除记录；不能用于重新开放旧文件下载或处理。
func (s *PostgresStore) GetCollectionFileExam(ctx context.Context, tenantID, fileID string) (string, error) {
	var examID string
	err := s.db.QueryRowContext(ctx, `SELECT b.exam_id::text FROM capture_file f JOIN capture_batch b ON b.tenant_id=f.tenant_id AND b.id=f.capture_batch_id WHERE f.tenant_id=$1 AND f.id=$2::uuid AND b.deleted_at IS NULL`, tenantID, fileID).Scan(&examID)
	return examID, mapNotFound(err)
}

func (s *PostgresStore) ExcludeFile(ctx context.Context, tenantID, fileID, actorID string, input ExcludeFileInput) (Batch, error) {
	input.Reason = strings.TrimSpace(input.Reason)
	if input.Reason == "" || len(input.Reason) > 500 {
		return Batch{}, ErrInvalidInput
	}
	if input.ReplacementFileID != "" {
		if _, err := uuid.Parse(input.ReplacementFileID); err != nil {
			return Batch{}, ErrInvalidInput
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Batch{}, err
	}
	defer tx.Rollback()
	var batchID, examID, groupID, priorReason, priorActor, priorReplacement string
	var excludedAt sql.NullTime
	readFile := func() error {
		return tx.QueryRowContext(ctx, `SELECT f.capture_batch_id::text,b.exam_id::text,COALESCE(f.upload_group_id::text,''),f.deleted_at,COALESCE(f.exclusion_reason,''),COALESCE(f.excluded_by::text,''),COALESCE(f.replaced_by_file_id::text,'')
FROM capture_file f JOIN capture_batch b ON b.tenant_id=f.tenant_id AND b.id=f.capture_batch_id
WHERE f.tenant_id=$1 AND f.id=$2::uuid`, tenantID, fileID).Scan(&batchID, &examID, &groupID, &excludedAt, &priorReason, &priorActor, &priorReplacement)
	}
	if err = readFile(); err != nil {
		return Batch{}, mapNotFound(err)
	}
	var batchErr error
	if !excludedAt.Valid {
		batchErr = ensureBatchWritableTx(ctx, tx, tenantID, batchID)
		if batchErr != nil && batchErr != ErrInvalidTransition {
			return Batch{}, batchErr
		}
		// 等待批次锁时，另一笔处置可能已提交。用下一条语句读取已提交结果，避免重复写审计。
		if err = readFile(); err != nil {
			return Batch{}, mapNotFound(err)
		}
	}
	// 排除成功但响应丢失时恢复原结果；不同原因、替代目标或操作者不能复用这次处置。
	if excludedAt.Valid {
		if priorReason != input.Reason || priorActor != actorID || priorReplacement != input.ReplacementFileID {
			return Batch{}, ErrConflict
		}
		return scanBatch(tx.QueryRowContext(ctx, `SELECT `+batchColumns+` FROM capture_batch WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL`, tenantID, batchID))
	}
	if batchErr != nil {
		return Batch{}, batchErr
	}
	if err := validateExclusionReplacementTx(ctx, tx, tenantID, batchID, fileID, groupID, input.ReplacementFileID); err != nil {
		return Batch{}, err
	}
	ids, err := lockExcludedFileGroupTx(ctx, tx, tenantID, batchID, fileID, groupID)
	if err != nil {
		return Batch{}, err
	}
	// 同场的归档保护和采集事实写入使用不同的锁。先尝试取锁，再判断是否还有其它有效来源。
	if err := tryCollectionExamLock(ctx, tx, tenantID, examID); err != nil {
		return Batch{}, err
	}
	var sealedAt sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT completed_at FROM capture_collection WHERE tenant_id=$1 AND exam_id=$2::uuid FOR UPDATE NOWAIT`, tenantID, examID).Scan(&sealedAt)
	if err != nil {
		return Batch{}, mapCaptureRowLockError(err)
	}
	if sealedAt.Valid {
		return Batch{}, errCaptureCollectionClosed
	}
	retiredPages, err := lockExclusiveExclusionPagesTx(ctx, tx, tenantID, examID, ids)
	if err != nil {
		return Batch{}, err
	}
	// 回执可能先持有采集页或答卷行等收卷锁。遇到忙行立即回滚，避免反向等待。
	if err := lockCaptureRowsNowait(ctx, tx, `SELECT id FROM capture_page
WHERE tenant_id=$1 AND capture_file_id=ANY($2::uuid[]) AND deleted_at IS NULL AND status<>'deleted'
ORDER BY id FOR UPDATE NOWAIT`, tenantID, ids); err != nil {
		return Batch{}, err
	}
	if err := lockCaptureRowsNowait(ctx, tx, `SELECT s.id FROM submission s
WHERE s.tenant_id=$1 AND s.deleted_at IS NULL AND s.id IN (
 SELECT submission_id FROM submission_page WHERE tenant_id=$1 AND id=ANY($2::uuid[])
)
ORDER BY s.id FOR UPDATE OF s NOWAIT`, tenantID, retiredPages); err != nil {
		return Batch{}, err
	}
	if err := ensureExcludedFilesUngradedTx(ctx, tx, tenantID, ids, retiredPages); err != nil {
		return Batch{}, err
	}
	if err := excludeCaptureFilesTx(ctx, tx, tenantID, ids, retiredPages, actorID, input); err != nil {
		return Batch{}, err
	}
	_, err = tx.ExecContext(ctx, `
WITH affected AS (
 SELECT DISTINCT submission_id FROM submission_page WHERE tenant_id=$1 AND id=ANY($2::uuid[])
), remaining AS (
 SELECT a.submission_id,count(p.id)::int AS pages FROM affected a
 LEFT JOIN submission_page p ON p.tenant_id=$1 AND p.submission_id=a.submission_id AND p.deleted_at IS NULL
 GROUP BY a.submission_id
)
UPDATE submission s SET actual_page_count=r.pages,deleted_at=CASE WHEN r.pages=0 THEN now() END,updated_at=now()
FROM remaining r WHERE s.tenant_id=$1 AND s.id=r.submission_id AND s.deleted_at IS NULL
  AND (r.pages=0 OR s.actual_page_count IS DISTINCT FROM r.pages)`, tenantID, retiredPages)
	if err != nil {
		return Batch{}, err
	}
	if input.ReplacementFileID != "" {
		// 完整重传常包含旧组中未损坏的同一张图。旧组退出后释放新组的重复标记，不能让替代流程卡死。
		_, err = tx.ExecContext(ctx, `WITH eligible AS (
 SELECT target.id FROM capture_file target
 WHERE target.tenant_id=$1 AND target.deleted_at IS NULL AND target.status='duplicate'
 AND (target.id=$2::uuid OR target.upload_group_id=(SELECT upload_group_id FROM capture_file WHERE tenant_id=$1 AND id=$2::uuid))
 AND target.sha256 IN(SELECT sha256 FROM capture_file WHERE tenant_id=$1 AND (id=$3::uuid OR upload_group_id=NULLIF($4,'')::uuid))
 AND NOT EXISTS(SELECT 1 FROM capture_file other WHERE other.tenant_id=target.tenant_id AND other.capture_batch_id=target.capture_batch_id AND other.id<>target.id AND other.sha256=target.sha256 AND other.deleted_at IS NULL AND other.status IN ('uploaded','queued','processing','completed'))
 ORDER BY target.id FOR UPDATE OF target NOWAIT
)
UPDATE capture_file target SET status='uploaded',error_code=NULL,updated_at=now()
FROM eligible e WHERE target.tenant_id=$1 AND target.id=e.id`, tenantID, input.ReplacementFileID, fileID, groupID)
		if err != nil {
			return Batch{}, mapCaptureRowLockError(err)
		}
	}
	if err = aggregateBatchTx(ctx, tx, tenantID, batchID); err != nil {
		return Batch{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO capture_operation(tenant_id,capture_batch_id,operation,target_type,target_id,actor_id,reason,before_state,after_state) VALUES($1,$2::uuid,'delete','capture_file',$3::uuid,$4::uuid,$5,'{}',jsonb_build_object('replacement_file_id',$6::text,'upload_group_id',$7::text))`, tenantID, batchID, fileID, actorID, input.Reason, input.ReplacementFileID, groupID); err != nil {
		return Batch{}, err
	}
	out, err := scanBatch(tx.QueryRowContext(ctx, `SELECT `+batchColumns+` FROM capture_batch WHERE tenant_id=$1 AND id=$2::uuid`, tenantID, batchID))
	if err != nil {
		return Batch{}, err
	}
	return out, tx.Commit()
}

func validateExclusionReplacementTx(ctx context.Context, tx *sql.Tx, tenantID, batchID, fileID, groupID, replacementID string) error {
	if replacementID == "" {
		return nil
	}
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM capture_file f JOIN capture_batch b ON b.tenant_id=f.tenant_id AND b.id=f.capture_batch_id JOIN capture_batch old ON old.tenant_id=b.tenant_id AND old.exam_id=b.exam_id WHERE old.id=$2::uuid AND f.tenant_id=$1 AND f.id=$3::uuid AND f.id<>$4::uuid AND f.deleted_at IS NULL AND (NULLIF($5,'')::uuid IS NULL OR f.upload_group_id IS DISTINCT FROM NULLIF($5,'')::uuid))`, tenantID, batchID, replacementID, fileID, groupID).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrInvalidInput
	}
	return nil
}

func lockExcludedFileGroupTx(ctx context.Context, tx *sql.Tx, tenantID, batchID, fileID, groupID string) ([]string, error) {
	// 一次选择是完整分组单位；只移除其中一张会改变余下学生的分组，必须整体退出有效输入。
	rows, err := tx.QueryContext(ctx, `SELECT id::text FROM capture_file WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND deleted_at IS NULL AND (id=$3::uuid OR upload_group_id=NULLIF($4,'')::uuid) ORDER BY id FOR UPDATE NOWAIT`, tenantID, batchID, fileID, groupID)
	if err != nil {
		return nil, mapCaptureRowLockError(err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	if err != nil {
		return nil, mapCaptureRowLockError(err)
	}
	return ids, nil
}

// 其它有效来源继续拥有共享提交页。资产对不上的历史记录需要人工处置，不能偷偷换原图。
func lockExclusiveExclusionPagesTx(ctx context.Context, tx *sql.Tx, tenantID, examID string, fileIDs []string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT sp.id::text,kept.source_count,kept.same_asset,
 COALESCE(owner.exam_id=$2::uuid,false) AND NOT EXISTS (
  SELECT 1 FROM capture_page p
  WHERE p.tenant_id=$1 AND p.submission_page_id=sp.id AND p.capture_file_id=ANY($3::uuid[])
    AND p.deleted_at IS NULL AND p.status<>'deleted' AND p.submission_id IS DISTINCT FROM sp.submission_id
 ) AS same_owner
FROM submission_page sp
LEFT JOIN submission owner ON owner.tenant_id=sp.tenant_id AND owner.id=sp.submission_id AND owner.deleted_at IS NULL
CROSS JOIN LATERAL (
 SELECT count(*) AS source_count,
        COALESCE(bool_or(p.submission_id=sp.submission_id AND p.decoded_file_asset_id=sp.file_asset_id),false) AS same_asset
 FROM capture_page p
 JOIN capture_file f ON f.tenant_id=p.tenant_id AND f.id=p.capture_file_id AND f.deleted_at IS NULL
 JOIN capture_batch b ON b.tenant_id=p.tenant_id AND b.id=p.capture_batch_id
                    AND b.exam_id=$2::uuid AND b.deleted_at IS NULL AND b.status<>'cancelled'
 WHERE p.tenant_id=$1 AND p.submission_page_id=sp.id AND p.deleted_at IS NULL AND p.status<>'deleted'
   AND NOT (p.capture_file_id=ANY($3::uuid[]))
) kept
WHERE sp.tenant_id=$1 AND sp.deleted_at IS NULL AND sp.id IN (
 SELECT submission_page_id FROM capture_page
 WHERE tenant_id=$1 AND capture_file_id=ANY($3::uuid[]) AND deleted_at IS NULL AND status<>'deleted'
)
ORDER BY sp.id FOR UPDATE OF sp NOWAIT`, tenantID, examID, fileIDs)
	if err != nil {
		return nil, mapCaptureRowLockError(err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		var sourceCount int
		var sameAsset, sameOwner bool
		if err := rows.Scan(&id, &sourceCount, &sameAsset, &sameOwner); err != nil {
			return nil, err
		}
		if !sameOwner || (sourceCount > 0 && !sameAsset) {
			return nil, errSharedExclusionSource
		}
		if sourceCount == 0 {
			ids = append(ids, id)
		}
	}
	return ids, mapCaptureRowLockError(rows.Err())
}

// 独有页的题块及明确来自退出源的裁切都受评分保护。共享页上的其它裁切不参与排除。
const exclusionSegmentScope = `(a.submission_page_id=ANY($3::uuid[]) OR a.registration_run_id IN (
 SELECT r.id FROM page_registration_run r
 JOIN capture_page p ON p.tenant_id=r.tenant_id AND p.id=r.capture_page_id
 WHERE p.tenant_id=$1 AND p.capture_file_id=ANY($2::uuid[])
))`

func ensureExcludedFilesUngradedTx(ctx context.Context, tx *sql.Tx, tenantID string, fileIDs, pageIDs []string) error {
	// 评分插入也会锁题块。取锁成功后再检查评分，失败时整组保持原状。
	bySource := ` FROM answer_segment a WHERE a.tenant_id=$1 AND ` + exclusionSegmentScope
	if err := lockCaptureRowsNowait(ctx, tx, `SELECT a.id`+bySource+` ORDER BY a.id FOR UPDATE OF a NOWAIT`, tenantID, fileIDs, pageIDs); err != nil {
		return err
	}
	var graded bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+bySource+` AND (`+answerSegmentHasGradingUse+`))`, tenantID, fileIDs, pageIDs).Scan(&graded)
	if err != nil {
		return err
	}
	if graded {
		return ErrFileHasGrades
	}
	return nil
}

const answerSegmentHasGradingUse = `
   EXISTS(SELECT 1 FROM ai_grade g WHERE g.tenant_id=a.tenant_id AND g.answer_segment_id=a.id AND g.deleted_at IS NULL) OR
   EXISTS(SELECT 1 FROM human_grade g WHERE g.tenant_id=a.tenant_id AND g.answer_segment_id=a.id AND g.deleted_at IS NULL) OR
   EXISTS(SELECT 1 FROM question_grade g WHERE g.tenant_id=a.tenant_id AND g.answer_segment_id=a.id AND g.deleted_at IS NULL) OR
   EXISTS(SELECT 1 FROM final_grade g WHERE g.tenant_id=a.tenant_id AND g.answer_segment_id=a.id AND g.deleted_at IS NULL) OR
   EXISTS(SELECT 1 FROM subjective_grading_run g WHERE g.tenant_id=a.tenant_id AND g.answer_segment_id=a.id AND g.deleted_at IS NULL) OR
   EXISTS(SELECT 1 FROM scoring_run_item g WHERE g.tenant_id=a.tenant_id AND g.answer_segment_id=a.id)`

func excludeCaptureFilesTx(ctx context.Context, tx *sql.Tx, tenantID string, fileIDs, pageIDs []string, actorID string, input ExcludeFileInput) error {
	// 排除页面和任务在同一事务内完成；旧租约回调只能被拒绝，不能把已排除的材料重新激活。
	if _, err := tx.ExecContext(ctx, `
WITH selected_pages AS (
 SELECT id FROM capture_page WHERE tenant_id=$1 AND capture_file_id=ANY($2::uuid[])
), selected_tasks AS (
 SELECT id FROM agent_worker_task WHERE tenant_id=$1 AND status IN ('queued','leased','running') AND (
    (source_type='capture_file' AND source_id=ANY($2::uuid[]))
 OR (source_type='page_registration_run' AND source_id IN (SELECT id FROM page_registration_run WHERE tenant_id=$1 AND capture_page_id IN (SELECT id FROM selected_pages)))
 OR (source_type='page_template_match_run' AND source_id IN (SELECT id FROM page_template_match_run WHERE tenant_id=$1 AND capture_page_id IN (SELECT id FROM selected_pages)))
 OR (source_type='page_registration_correction' AND source_id IN (SELECT id FROM page_registration_correction WHERE tenant_id=$1 AND capture_page_id IN (SELECT id FROM selected_pages)))
 OR (source_type='image_quality_run' AND source_id IN (SELECT id FROM submission_page_quality_run WHERE tenant_id=$1 AND submission_page_id=ANY($3::uuid[]))))
 ORDER BY id FOR UPDATE NOWAIT
), stopped AS (
 UPDATE agent_worker_task t SET status='cancelled',lease_token=NULL,lease_expires_at=NULL,leased_by=NULL,
   cancelled_at=now(),completed_at=now(),updated_at=now(),revision=revision+1,error_code='capture_file_excluded'
 FROM selected_tasks s WHERE t.tenant_id=$1 AND t.id=s.id RETURNING t.id
)
UPDATE agent_worker_task_attempt SET status='cancelled',completed_at=now(),error_code='capture_file_excluded'
WHERE tenant_id=$1 AND task_id IN (SELECT id FROM stopped) AND completed_at IS NULL`, tenantID, fileIDs, pageIDs); err != nil {
		return mapCaptureRowLockError(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE answer_segment a SET processing_status='invalidated',deleted_at=now(),updated_at=now() WHERE a.tenant_id=$1 AND a.deleted_at IS NULL AND `+exclusionSegmentScope, tenantID, fileIDs, pageIDs); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE submission_page SET deleted_at=now(),updated_at=now() WHERE tenant_id=$1 AND id=ANY($2::uuid[]) AND deleted_at IS NULL`, tenantID, pageIDs); err != nil {
		return err
	}
	// 收卷触发器禁止修改来源已退出的页面，所以先更新采集页，再软删文件。
	if _, err := tx.ExecContext(ctx, `UPDATE capture_page SET status='deleted',revision=revision+1,updated_at=now() WHERE tenant_id=$1 AND capture_file_id=ANY($2::uuid[]) AND deleted_at IS NULL AND status<>'deleted'`, tenantID, fileIDs); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE capture_file SET exclusion_reason=$3,excluded_by=$4::uuid,replaced_by_file_id=NULLIF($5,'')::uuid,deleted_at=now(),updated_at=now() WHERE tenant_id=$1 AND id=ANY($2::uuid[])`, tenantID, fileIDs, input.Reason, actorID, input.ReplacementFileID); err != nil {
		return err
	}
	return nil
}

var _ CollectionStore = (*PostgresStore)(nil)
var _ collectionQueryer = (*sql.Tx)(nil)
