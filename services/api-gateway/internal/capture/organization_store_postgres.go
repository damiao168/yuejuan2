package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
)

func (s *PostgresStore) DeletePage(ctx context.Context, tenantID, pageID, actorID string, input PageLifecycleInput) (Page, error) {
	return s.setPageDeleted(ctx, tenantID, pageID, actorID, input, true)
}
func (s *PostgresStore) RestorePage(ctx context.Context, tenantID, pageID, actorID string, input PageLifecycleInput) (Page, error) {
	return s.setPageDeleted(ctx, tenantID, pageID, actorID, input, false)
}
func (s *PostgresStore) setPageDeleted(ctx context.Context, tenantID, pageID, actorID string, input PageLifecycleInput, deleting bool) (Page, error) {
	if input.Revision <= 0 || strings.TrimSpace(input.Reason) == "" {
		return Page{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Page{}, err
	}
	defer tx.Rollback()
	current, err := scanPage(tx.QueryRowContext(ctx, `SELECT `+pageColumns+` FROM capture_page WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, pageID))
	if err != nil {
		return Page{}, err
	}
	if err = ensureBatchWritableTx(ctx, tx, tenantID, current.CaptureBatchID); err != nil {
		return Page{}, err
	}
	if err = validatePageDeletionTransition(current, input.Revision, deleting); err != nil {
		return Page{}, err
	}
	status := "needs_review"
	op := "restore"
	if deleting {
		status = "deleted"
		op = "delete"
	}
	override, _ := json.Marshal(map[string]any{"operation": op, "actor_id": actorID, "reason": strings.TrimSpace(input.Reason), "previous_status": current.Status})
	out, err := scanPage(tx.QueryRowContext(ctx, `UPDATE capture_page SET status=$3,revision=revision+1,manual_override=$4,updated_at=now() WHERE tenant_id=$1 AND id=$2::uuid RETURNING `+pageColumns, tenantID, pageID, status, override))
	if err != nil {
		return Page{}, err
	}
	if err = invalidatePageTx(ctx, tx, tenantID, pageID); err != nil {
		return Page{}, err
	}
	if out, err = s.reconcileDeletedPageTx(ctx, tx, tenantID, pageID, current, out); err != nil {
		return Page{}, err
	}
	before, _ := json.Marshal(current)
	after, _ := json.Marshal(out)
	_, err = tx.ExecContext(ctx, `INSERT INTO capture_operation(tenant_id,capture_batch_id,operation,target_type,target_id,actor_id,reason,before_state,after_state)VALUES($1,$2::uuid,$3,'capture_page',$4::uuid,$5::uuid,$6,$7,$8)`, tenantID, current.CaptureBatchID, op, pageID, actorID, input.Reason, before, after)
	if err != nil {
		return Page{}, err
	}
	if err = s.aggregateBatchTx(ctx, tx, tenantID, current.CaptureBatchID); err != nil {
		return Page{}, err
	}
	return out, tx.Commit()
}

func validatePageDeletionTransition(current Page, revision int, deleting bool) error {
	if current.Revision != revision {
		return ErrConflict
	}
	if deleting && current.Status == "deleted" || !deleting && current.Status != "deleted" {
		return ErrInvalidTransition
	}
	return nil
}

// 删除或恢复可能改变同流水号页的归组；审计和响应使用本事务重新归组后的页面状态。
func (s *PostgresStore) reconcileDeletedPageTx(ctx context.Context, tx *sql.Tx, tenantID, pageID string, previous, updated Page) (Page, error) {
	if previous.SheetSerial == "" {
		return updated, nil
	}
	if err := s.reconcileSheetSerialTx(ctx, tx, tenantID, previous.SheetSerial); err != nil {
		return Page{}, err
	}
	return scanPage(tx.QueryRowContext(ctx, `
SELECT `+pageColumns+`
FROM capture_page
WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL
`, tenantID, pageID))
}

func (s *PostgresStore) SplitSubmission(ctx context.Context, tenantID, batchID, actorID string, input SplitSubmissionInput) (MatchingQueue, error) {
	if input.SubmissionID == "" || len(input.PageIDs) == 0 || strings.TrimSpace(input.Reason) == "" {
		return MatchingQueue{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MatchingQueue{}, err
	}
	defer tx.Rollback()
	if err = ensureBatchWritableTx(ctx, tx, tenantID, batchID); err != nil {
		return MatchingQueue{}, err
	}
	var examID, sourceType, collectedBy string
	var total int
	err = tx.QueryRowContext(ctx, `SELECT s.exam_id::text,s.source_type,s.collected_by::text,count(cp.id) FROM submission s JOIN capture_page cp ON cp.tenant_id=s.tenant_id AND cp.submission_id=s.id AND cp.capture_batch_id=$3::uuid AND cp.status<>'deleted' WHERE s.tenant_id=$1 AND s.id=$2::uuid AND s.deleted_at IS NULL GROUP BY s.id`, tenantID, input.SubmissionID, batchID).Scan(&examID, &sourceType, &collectedBy, &total)
	if err != nil {
		return MatchingQueue{}, mapNotFound(err)
	}
	if len(input.PageIDs) >= total {
		return MatchingQueue{}, ErrInvalidInput
	}
	var newID string
	err = tx.QueryRowContext(ctx, `INSERT INTO submission(tenant_id,exam_id,source_type,status,expected_page_count,actual_page_count,quality_status,quality_issues,collected_by,identity_status)VALUES($1,$2::uuid,$3,'pages_uploaded',$4,$4,'unchecked','[]',$5::uuid,'unassigned')RETURNING id::text`, tenantID, examID, sourceType, len(input.PageIDs), collectedBy).Scan(&newID)
	if err != nil {
		return MatchingQueue{}, err
	}
	moves, err := lockSplitSourcePagesTx(ctx, tx, tenantID, batchID, input.SubmissionID, input.PageIDs)
	if err != nil {
		return MatchingQueue{}, err
	}
	if err = movePagesTx(ctx, tx, tenantID, batchID, input.SubmissionID, newID, moves); err != nil {
		return MatchingQueue{}, err
	}
	if err = recordGroupOperation(ctx, tx, tenantID, batchID, actorID, submissionGroupOperation{
		Operation: "split", TargetID: input.SubmissionID, Reason: input.Reason,
		After: map[string]any{"new_submission_id": newID, "page_ids": input.PageIDs},
	}); err != nil {
		return MatchingQueue{}, err
	}
	if err = s.aggregateBatchTx(ctx, tx, tenantID, batchID); err != nil {
		return MatchingQueue{}, err
	}
	return s.finishSubmissionOrganization(ctx, tx, tenantID, batchID, input.changesOnly, []string{input.SubmissionID, newID}, "")
}

func (s *PostgresStore) MergeSubmissions(ctx context.Context, tenantID, batchID, actorID string, input MergeSubmissionsInput) (MatchingQueue, error) {
	if input.TargetSubmissionID == "" || input.SourceSubmissionID == "" || input.TargetSubmissionID == input.SourceSubmissionID || strings.TrimSpace(input.Reason) == "" {
		return MatchingQueue{}, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MatchingQueue{}, err
	}
	defer tx.Rollback()
	if err = ensureBatchWritableTx(ctx, tx, tenantID, batchID); err != nil {
		return MatchingQueue{}, err
	}
	if err = lockMergeSubmissionsTx(ctx, tx, tenantID, batchID, input.SourceSubmissionID, input.TargetSubmissionID); err != nil {
		return MatchingQueue{}, err
	}
	moves, err := lockMergeSourcePagesTx(ctx, tx, tenantID, batchID, input.SourceSubmissionID)
	if err != nil {
		return MatchingQueue{}, err
	}
	if err = movePagesTx(ctx, tx, tenantID, batchID, input.SourceSubmissionID, input.TargetSubmissionID, moves); err != nil {
		return MatchingQueue{}, err
	}
	var removedID string
	err = tx.QueryRowContext(ctx, `UPDATE submission SET deleted_at=now(),updated_at=now() WHERE tenant_id=$1 AND id=$2::uuid RETURNING id::text`, tenantID, input.SourceSubmissionID).Scan(&removedID)
	if err != nil {
		return MatchingQueue{}, err
	}
	if err = recordGroupOperation(ctx, tx, tenantID, batchID, actorID, submissionGroupOperation{
		Operation: "merge", TargetID: input.SourceSubmissionID, Reason: input.Reason,
		After: map[string]any{"target_submission_id": input.TargetSubmissionID},
	}); err != nil {
		return MatchingQueue{}, err
	}
	if err = s.aggregateBatchTx(ctx, tx, tenantID, batchID); err != nil {
		return MatchingQueue{}, err
	}
	return s.finishSubmissionOrganization(ctx, tx, tenantID, batchID, input.changesOnly, []string{input.TargetSubmissionID}, removedID)
}

func (s *PostgresStore) finishSubmissionOrganization(ctx context.Context, tx *sql.Tx, tenantID, batchID string, changesOnly bool, affected []string, removedID string) (MatchingQueue, error) {
	if !changesOnly {
		// 旧版先提交再读取完整队列。读取失败时拆合可能已生效，需先核对批次再重试。
		if err := tx.Commit(); err != nil {
			return MatchingQueue{}, err
		}
		return s.GetMatchingQueue(ctx, tenantID, batchID)
	}
	// 在提交前按本次变动的答卷读取结果。读失败随拆合卷回滚，客户端可以安全重试。
	out := MatchingQueue{
		BatchID: batchID, View: matchingOrganizationChangesView,
		Candidates: []StudentCandidate{}, RemovedSubmissionID: removedID,
	}
	examID, err := matchingBatchExamID(ctx, tx, tenantID, batchID)
	if err != nil {
		return MatchingQueue{}, err
	}
	out.ExamID = examID
	out.Submissions, err = listMatchingSubmissions(ctx, tx, tenantID, batchID, affected)
	if err != nil {
		return MatchingQueue{}, err
	}
	if len(out.Submissions) != len(affected) {
		return MatchingQueue{}, ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return MatchingQueue{}, err
	}
	return out, nil
}

// 双方必须都是当前批次、同一考试的有效答卷；按 ID 固定锁序，校验失败前不移动任何页。
func lockMergeSubmissionsTx(ctx context.Context, tx *sql.Tx, tenantID, batchID, sourceID, targetID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT s.id::text
FROM submission s JOIN capture_batch b ON b.tenant_id=s.tenant_id AND b.exam_id=s.exam_id AND b.id=$2::uuid AND b.deleted_at IS NULL
WHERE s.tenant_id=$1::uuid AND s.id IN ($3::uuid,$4::uuid) AND s.deleted_at IS NULL
 AND EXISTS(SELECT 1 FROM capture_page p WHERE p.tenant_id=s.tenant_id AND p.submission_id=s.id AND p.capture_batch_id=b.id AND p.deleted_at IS NULL AND p.status<>'deleted')
 AND NOT EXISTS(SELECT 1 FROM capture_page p WHERE p.tenant_id=s.tenant_id AND p.submission_id=s.id AND p.capture_batch_id<>b.id AND p.deleted_at IS NULL AND p.status<>'deleted')
ORDER BY s.id FOR UPDATE OF s`, tenantID, batchID, sourceID, targetID)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != 2 {
		return ErrInvalidInput
	}
	return nil
}

type submissionPageMove struct {
	CapturePageID       string `json:"capture_page_id"`
	OldSubmissionPageID string `json:"old_page_id"`
	NewSubmissionPageID string `json:"new_page_id"`
	TemporaryPageNo     int    `json:"temporary_page_no"`
}

// 拆分按请求顺序锁页。重复的 UUID 和不属于来源答卷的页都不能满足完整选取。
func lockSplitSourcePagesTx(ctx context.Context, tx *sql.Tx, tenantID, batchID, submissionID string, pageIDs []string) ([]submissionPageMove, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT p.id::text, p.submission_page_id::text
FROM unnest($4::uuid[]) WITH ORDINALITY AS requested(id, position)
JOIN capture_page p ON p.tenant_id=$1 AND p.id=requested.id
WHERE p.capture_batch_id=$2::uuid AND p.submission_id=$3::uuid AND p.status<>'deleted'
ORDER BY requested.position FOR UPDATE OF p
`, tenantID, batchID, submissionID, pageIDs)
	if err != nil {
		return nil, err
	}
	moves, err := scanLockedPageMoves(rows)
	if err != nil {
		return nil, err
	}
	if len(moves) != len(pageIDs) {
		return nil, ErrNotFound
	}
	seenPages := make(map[string]bool, len(moves))
	for _, move := range moves {
		if seenPages[move.CapturePageID] {
			return nil, ErrNotFound
		}
		seenPages[move.CapturePageID] = true
	}
	return moves, nil
}

// 合并只移动当前租户、批次和来源答卷的有效页；先按原页序加锁，后续移动沿用同一顺序。
func lockMergeSourcePagesTx(ctx context.Context, tx *sql.Tx, tenantID, batchID, submissionID string) ([]submissionPageMove, error) {
	rows, err := tx.QueryContext(ctx, `
SELECT id::text, submission_page_id::text FROM capture_page
WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND submission_id=$3::uuid AND status<>'deleted' AND deleted_at IS NULL
ORDER BY sequence_no FOR UPDATE
`, tenantID, batchID, submissionID)
	if err != nil {
		return nil, err
	}
	return scanLockedPageMoves(rows)
}

func scanLockedPageMoves(rows *sql.Rows) ([]submissionPageMove, error) {
	// 批量写入前关闭结果集；事务仍持有所有选中页的锁。
	defer rows.Close()
	var moves []submissionPageMove
	for rows.Next() {
		var move submissionPageMove
		if err := rows.Scan(&move.CapturePageID, &move.OldSubmissionPageID); err != nil {
			return nil, err
		}
		moves = append(moves, move)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(moves) == 0 {
		return nil, ErrNotFound
	}
	return moves, nil
}

// 拆合答卷后重新排页并清空双方身份绑定；旧配准与切片失效，不能沿用原答卷的识别结论。
func movePagesTx(ctx context.Context, tx *sql.Tx, tenantID, batchID, sourceID, targetID string, moves []submissionPageMove) error {
	pageIDs := make([]string, 0, len(moves))
	seenOldPages := make(map[string]bool, len(moves))
	hasRepeatedOldPages := false
	for i := range moves {
		moves[i].NewSubmissionPageID = uuid.NewString()
		moves[i].TemporaryPageNo = 100000 + i
		pageIDs = append(pageIDs, moves[i].CapturePageID)
		hasRepeatedOldPages = hasRepeatedOldPages || seenOldPages[moves[i].OldSubmissionPageID]
		seenOldPages[moves[i].OldSubmissionPageID] = true
	}
	batch, err := json.Marshal(moves)
	if err != nil {
		return err
	}
	// 临时页码让旧页和新页在重排前共存。各阶段使用独立语句，收卷和投影触发器可读取上一阶段写入的事实。
	inserted, err := tx.ExecContext(ctx, `
INSERT INTO submission_page(
  id,tenant_id,submission_id,file_asset_id,page_no,status,latest_quality_run_id,normalized_file_asset_id,quality_status,quality_override,quality_issues
)
SELECT m.new_page_id,p.tenant_id,$3::uuid,p.file_asset_id,m.temporary_page_no,'uploaded',NULL,NULL,'unchecked','{}','[]'
FROM jsonb_to_recordset($2::jsonb) AS m(old_page_id uuid,new_page_id uuid,temporary_page_no int)
JOIN submission_page p ON p.tenant_id=$1 AND p.id=m.old_page_id
ORDER BY m.temporary_page_no
`, tenantID, batch, targetID)
	if err != nil {
		return err
	}
	if count, err := inserted.RowsAffected(); err != nil {
		return err
	} else if count != int64(len(moves)) {
		return sql.ErrNoRows
	}
	_, err = tx.ExecContext(ctx, `
UPDATE capture_page p
SET submission_id=$4::uuid,submission_page_id=m.new_page_id,assigned_page_no=m.temporary_page_no,
    revision=p.revision+1,status='needs_review',updated_at=now()
FROM jsonb_to_recordset($5::jsonb) AS m(capture_page_id uuid,new_page_id uuid,temporary_page_no int)
WHERE p.tenant_id=$1 AND p.capture_batch_id=$2::uuid AND p.submission_id=$3::uuid AND p.id=m.capture_page_id
`, tenantID, batchID, sourceID, targetID, batch)
	if err != nil {
		return err
	}
	if err := retireMovedSubmissionPagesTx(ctx, tx, tenantID, batch, moves, hasRepeatedOldPages); err != nil {
		return err
	}
	if err := invalidatePagesTx(ctx, tx, tenantID, pageIDs); err != nil {
		return err
	}
	for _, sid := range []string{sourceID, targetID} {
		_, err := tx.ExecContext(ctx, `WITH historical AS(SELECT id,row_number()OVER(ORDER BY created_at,id) n FROM submission_page WHERE tenant_id=$1 AND submission_id=$2::uuid AND deleted_at IS NOT NULL) UPDATE submission_page sp SET page_no=2000000+h.n,updated_at=now() FROM historical h WHERE sp.id=h.id`, tenantID, sid)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `WITH ordered AS(SELECT submission_page_id,row_number()OVER(ORDER BY sequence_no) n FROM capture_page WHERE tenant_id=$1 AND submission_id=$2::uuid AND status<>'deleted' AND deleted_at IS NULL) UPDATE submission_page sp SET page_no=o.n,updated_at=now() FROM ordered o WHERE sp.tenant_id=$1 AND sp.id=o.submission_page_id`, tenantID, sid)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE capture_page cp SET assigned_page_no=sp.page_no,updated_at=now() FROM submission_page sp WHERE cp.tenant_id=$1 AND cp.submission_id=$2::uuid AND sp.tenant_id=cp.tenant_id AND sp.id=cp.submission_page_id`, tenantID, sid)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE submission SET actual_page_count=(SELECT count(*)FROM submission_page WHERE tenant_id=$1 AND submission_id=$2::uuid AND deleted_at IS NULL),identity_status='unassigned',student_id=NULL,candidate_no=NULL,identity_revision=identity_revision+1,updated_at=now() WHERE tenant_id=$1 AND id=$2::uuid`, tenantID, sid)
		if err != nil {
			return err
		}
	}
	return nil
}

func retireMovedSubmissionPagesTx(ctx context.Context, tx *sql.Tx, tenantID string, batch []byte, moves []submissionPageMove, hasRepeatedOldPages bool) error {
	if hasRepeatedOldPages {
		// 历史采集页可能共享旧答卷页。逐次软删除保留每条关联原有的收卷版本递增。
		for _, move := range moves {
			if _, err := tx.ExecContext(ctx, `UPDATE submission_page SET deleted_at=now(),updated_at=now() WHERE tenant_id=$1 AND id=$2::uuid`, tenantID, move.OldSubmissionPageID); err != nil {
				return err
			}
		}
		return nil
	}
	_, err := tx.ExecContext(ctx, `
UPDATE submission_page p
SET deleted_at=now(),updated_at=now()
FROM jsonb_to_recordset($2::jsonb) AS m(old_page_id uuid)
WHERE p.tenant_id=$1 AND p.id=m.old_page_id
`, tenantID, batch)
	return err
}

func invalidatePageTx(ctx context.Context, tx *sql.Tx, tenantID, pageID string) error {
	return invalidatePagesTx(ctx, tx, tenantID, []string{pageID})
}

func invalidatePagesTx(ctx context.Context, tx *sql.Tx, tenantID string, pageIDs []string) error {
	_, err := tx.ExecContext(ctx, `UPDATE answer_segment SET processing_status='invalidated',status='needs_manual_review',updated_at=now() WHERE tenant_id=$1 AND registration_run_id IN(SELECT id FROM page_registration_run WHERE tenant_id=$1 AND capture_page_id=ANY($2::uuid[]))`, tenantID, pageIDs)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE page_registration_run SET processing_status='invalidated',updated_at=now() WHERE tenant_id=$1 AND capture_page_id=ANY($2::uuid[]) AND processing_status<>'invalidated'`, tenantID, pageIDs)
	return err
}

type submissionGroupOperation struct {
	Operation string
	TargetID  string
	Reason    string
	After     any
}

func recordGroupOperation(ctx context.Context, tx *sql.Tx, tenantID, batchID, actorID string, operation submissionGroupOperation) error {
	raw, _ := json.Marshal(operation.After)
	_, err := tx.ExecContext(ctx, `INSERT INTO capture_operation(tenant_id,capture_batch_id,operation,target_type,target_id,actor_id,reason,before_state,after_state)VALUES($1,$2::uuid,$3,'submission',$4::uuid,$5::uuid,$6,'{}',$7)`, tenantID, batchID, operation.Operation, operation.TargetID, actorID, operation.Reason, raw)
	return err
}
