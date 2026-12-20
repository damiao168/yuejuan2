package capture

import (
	"context"
	"database/sql"
	"encoding/json"
)

// 同批次解码与归组共用批次锁；先锁批次再锁文件，避免两个工作节点各持一个文件后互相等待。
func lockFileBatchTx(ctx context.Context, tx *sql.Tx, tenantID, fileID string) error {
	var id string
	return mapNotFound(tx.QueryRowContext(ctx, `SELECT b.id::text FROM capture_batch b JOIN capture_file f ON f.tenant_id=b.tenant_id AND f.capture_batch_id=b.id WHERE f.tenant_id=$1 AND f.id=$2::uuid AND f.deleted_at IS NULL AND b.deleted_at IS NULL AND b.status<>'cancelled' FOR UPDATE OF b`, tenantID, fileID).Scan(&id))
}

func validateUploadGroupTx(ctx context.Context, tx *sql.Tx, tenantID, batchID string, input RegisterFileInput) error {
	var conflict bool
	// 幂等重放必须保留原组和原顺序；组内文件也必须使用同一份页数设置。
	// 文件登记已规范化组 UUID。用空值安全的比较识别有组与无组之间的变更。
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM capture_file WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND deleted_at IS NULL AND (
 (idempotency_key=$3 AND (file_asset_id<>$4::uuid OR upload_group_id IS DISTINCT FROM NULLIF($5,'')::uuid OR COALESCE(upload_group_file_count,0)<>$6 OR COALESCE(upload_group_file_index,0)<>$7 OR COALESCE(pages_per_student,0)<>$8))
 OR (upload_group_id=NULLIF($5,'')::uuid AND (upload_group_file_count<>$6 OR pages_per_student<>$8 OR (upload_group_file_index=$7 AND idempotency_key<>$3)))))`, tenantID, batchID, input.IdempotencyKey, input.FileAssetID, input.UploadGroupID, input.UploadGroupFileCount, input.UploadGroupFileIndex, input.PagesPerStudent).Scan(&conflict)
	if err != nil {
		return err
	}
	if conflict {
		return ErrConflict
	}
	return nil
}

type uploadGroupPage struct {
	id, submissionID, pageID, assetID, sha, studentID, templateID, sheetSerial, barcodeStatus string
	width, height, assignedPageNo                                                             int
	conflict, readyForBatch                                                                   bool
}

// finalizeUploadGroupTx 仅在本次选择的所有文件解码成功后，按文件选择顺序、文件内页序归组。
// 身份或页面已被人工处理时，文件仍可完成解码，整组保留原归属等待复核。
func (s *PostgresStore) finalizeUploadGroupTx(ctx context.Context, tx *sql.Tx, scope decodedFileScope) error {
	f := scope.file
	if f.PagesPerStudent < 1 {
		return ErrInvalidInput
	}
	var registered, completed, decoded int
	if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE status='completed'),COALESCE(sum(page_count),0)
 FROM capture_file WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND upload_group_id=$3::uuid AND deleted_at IS NULL`, scope.tenantID, f.CaptureBatchID, f.UploadGroupID).Scan(&registered, &completed, &decoded); err != nil {
		return err
	}
	if registered != f.UploadGroupFileCount || completed != registered {
		return nil
	}
	pages, err := loadUploadGroupPagesTx(ctx, tx, scope)
	if err != nil {
		return err
	}
	state := uploadGroupStatus(pages, f.PagesPerStudent)
	// 人工删页会改变后续每份答卷的边界。即使剩余页数恰能整除，也不能重新拼卷或恢复已删页。
	if len(pages) != decoded {
		state = "identity_conflict"
	}
	if state != "complete" {
		_, err = tx.ExecContext(ctx, `UPDATE capture_page cp SET status='needs_review',
 page_identity=page_identity||jsonb_build_object('grouping_status',$4::text,'expected_pages',$5::int,'received_pages',$6::int,'missing_pages',$7::int),updated_at=now()
 FROM capture_file cf WHERE cp.tenant_id=$1 AND cp.capture_batch_id=$2::uuid AND cf.tenant_id=cp.tenant_id AND cf.id=cp.capture_file_id
 AND cf.capture_batch_id=cp.capture_batch_id AND cf.upload_group_id=$3::uuid AND cf.deleted_at IS NULL AND cp.deleted_at IS NULL AND cp.status<>'deleted'`,
			scope.tenantID, f.CaptureBatchID, f.UploadGroupID, state, f.PagesPerStudent, len(pages), (f.PagesPerStudent-len(pages)%f.PagesPerStudent)%f.PagesPerStudent)
		return err
	}
	// 只批写仍在等组的普通解码页。条码页要逐卷核对身份，共享旧页的历史数据沿用原迁移顺序。
	if canBatchUploadGroup(pages, f.PagesPerStudent) {
		return assignUploadGroupBatchTx(ctx, tx, scope, pages)
	}
	oldSubmissions := map[string]bool{}
	for _, p := range pages {
		oldSubmissions[p.submissionID] = true
	}
	for start := 0; start < len(pages); start += f.PagesPerStudent {
		if err := assignUploadGroupSubmissionTx(ctx, tx, scope, pages[start:start+f.PagesPerStudent]); err != nil {
			return err
		}
	}
	for id := range oldSubmissions {
		if _, err = tx.ExecContext(ctx, `UPDATE submission SET deleted_at=now(),updated_at=now() WHERE tenant_id=$1 AND id=$2::uuid AND NOT EXISTS(SELECT 1 FROM capture_page WHERE tenant_id=$1 AND submission_id=$2::uuid AND deleted_at IS NULL AND status<>'deleted')`, scope.tenantID, id); err != nil {
			return err
		}
	}
	return nil
}

func loadUploadGroupPagesTx(ctx context.Context, tx *sql.Tx, scope decodedFileScope) ([]uploadGroupPage, error) {
	f := scope.file
	// 人工确认身份不会修改采集页。两种归组路径都要锁定答卷和页面，直到清理旧答卷。
	// 人工操作可能先持行锁再等批次锁。此处已持批次锁，按上传顺序遇锁即退，允许重试。
	// 人工发起的质检尚未回写 latest_quality_run_id 时，运行记录的复合外键也已固定原答卷。
	rows, err := tx.QueryContext(ctx, `SELECT cp.id::text,cp.submission_id::text,cp.submission_page_id::text,cp.decoded_file_asset_id::text,
 COALESCE(cp.page_identity->>'sha256',''),COALESCE((cp.page_identity->>'width')::int,0),COALESCE((cp.page_identity->>'height')::int,0),COALESCE(cp.assigned_page_no,0),
 COALESCE(cp.barcode_student_id::text,''),COALESCE(cp.barcode_template_id::text,''),COALESCE(cp.sheet_serial::text,''),COALESCE(cp.page_identity->>'barcode_status','none'),
 s.exam_id<>$4::uuid OR s.deleted_at IS NOT NULL OR s.student_id IS NOT NULL OR NULLIF(s.candidate_no,'') IS NOT NULL
 OR s.identity_status<>'unassigned' OR s.identity_revision<>1 OR s.identity_evidence<>'{}' OR s.status<>'pages_uploaded' OR s.quality_status<>'unchecked'
 OR cp.revision<>1 OR cp.duplicate_of_page_id IS NOT NULL OR cp.manual_override<>'{}'
 OR sp.submission_id<>s.id OR sp.deleted_at IS NOT NULL OR sp.status<>'uploaded' OR sp.quality_override<>'{}'
 OR sp.latest_quality_run_id IS NOT NULL OR sp.quality_status<>'unchecked'
 OR EXISTS(SELECT 1 FROM submission_page_quality_run r WHERE r.tenant_id=sp.tenant_id AND r.submission_id=sp.submission_id AND r.submission_page_id=sp.id),
 COALESCE((`+uploadGroupBatchEligibleSQL+`),false)
 FROM capture_page cp JOIN capture_file cf ON cf.tenant_id=cp.tenant_id AND cf.id=cp.capture_file_id
 JOIN submission s ON s.tenant_id=cp.tenant_id AND s.id=cp.submission_id
 JOIN submission_page sp ON sp.tenant_id=cp.tenant_id AND sp.id=cp.submission_page_id
 WHERE cp.tenant_id=$1 AND cp.capture_batch_id=$2::uuid AND cf.capture_batch_id=cp.capture_batch_id
 AND cf.upload_group_id=$3::uuid AND cf.deleted_at IS NULL AND cp.deleted_at IS NULL AND cp.status<>'deleted'
 ORDER BY cf.upload_group_file_index,cp.source_index FOR UPDATE OF s,sp,cp NOWAIT`, scope.tenantID, f.CaptureBatchID, f.UploadGroupID, scope.examID)
	if err != nil {
		return nil, mapCaptureRowLockError(err)
	}
	defer rows.Close()
	pages := []uploadGroupPage{}
	for rows.Next() {
		var p uploadGroupPage
		if err = rows.Scan(&p.id, &p.submissionID, &p.pageID, &p.assetID, &p.sha, &p.width, &p.height, &p.assignedPageNo,
			&p.studentID, &p.templateID, &p.sheetSerial, &p.barcodeStatus, &p.conflict, &p.readyForBatch); err != nil {
			return nil, err
		}
		pages = append(pages, p)
	}
	if err = rows.Err(); err != nil {
		return nil, mapCaptureRowLockError(err)
	}
	return pages, nil
}

// 组内身份或卷面序号冲突优先于缺页；待处理组保持原答卷关系。
func uploadGroupStatus(pages []uploadGroupPage, pagesPerStudent int) string {
	state := "complete"
	if len(pages) == 0 || len(pages)%pagesPerStudent != 0 {
		state = "incomplete_pages"
	}
	for start := 0; start < len(pages); start += pagesPerStudent {
		if uploadGroupHasIdentityConflict(pages[start:min(start+pagesPerStudent, len(pages))]) {
			return "identity_conflict"
		}
	}
	return state
}

func uploadGroupHasIdentityConflict(pages []uploadGroupPage) bool {
	students, sheets := map[string]bool{}, map[string]bool{}
	for _, p := range pages {
		if p.studentID != "" {
			students[p.studentID] = true
		}
		if p.sheetSerial != "" {
			sheets[p.sheetSerial] = true
		}
		if p.conflict {
			return true
		}
	}
	return len(students) > 1 || len(sheets) > 1
}

// 新答卷、各页外键和质检入队在调用方事务中一起更新。
func assignUploadGroupSubmissionTx(ctx context.Context, tx *sql.Tx, scope decodedFileScope, pages []uploadGroupPage) error {
	f := scope.file
	var target string
	err := tx.QueryRowContext(ctx, `INSERT INTO submission(tenant_id,exam_id,source_type,status,expected_page_count,actual_page_count,quality_status,quality_issues,collected_by,identity_status) VALUES($1,$2::uuid,'image_upload','pages_uploaded',$3,$3,'unchecked','[]',$4::uuid,'unassigned') RETURNING id::text`, scope.tenantID, scope.examID, f.PagesPerStudent, f.UploadedBy).Scan(&target)
	if err != nil {
		return err
	}
	grouped := scope
	grouped.submissionID = target
	identity := decodedFileIdentity{verifiedPageNumbers: map[int]bool{}}
	// 未识别页使用内部占位号，不能预占正式第 1、2 页；否则反面先匹配到第 2 页时会被另一张的临时页号挡住。
	// 界面使用 capture_page 的上传页序，正式 submission_page 页号由条码或图像匹配写回。
	for offset, p := range pages {
		pageNo := offset + 1
		storedPageNo := 1000000 + pageNo
		if p.barcodeStatus == "verified" && p.assignedPageNo > 0 {
			storedPageNo = p.assignedPageNo
		}
		if _, err = tx.ExecContext(ctx, `UPDATE submission_page SET submission_id=$3::uuid,page_no=$4,updated_at=now() WHERE tenant_id=$1 AND id=$2::uuid`, scope.tenantID, p.pageID, target, storedPageNo); err != nil {
			return err
		}
		fields, _ := json.Marshal(map[string]any{"grouping_status": "complete", "expected_pages": f.PagesPerStudent, "received_pages": f.PagesPerStudent, "upload_page_no": pageNo, "upload_group_id": f.UploadGroupID})
		assigned := pageNo
		if p.barcodeStatus == "verified" && p.assignedPageNo > 0 {
			assigned = p.assignedPageNo
		}
		if _, err = tx.ExecContext(ctx, `UPDATE capture_page SET submission_id=$3::uuid,assigned_page_no=$4,status='quality_checking',page_identity=page_identity||$5::jsonb,revision=revision+1,updated_at=now() WHERE tenant_id=$1 AND id=$2::uuid`, scope.tenantID, p.id, target, assigned, fields); err != nil {
			return err
		}
		identity.observePage(decodedCapturePageResult{capturePageID: p.id, assignedPageNo: assigned, barcodeStatus: p.barcodeStatus, barcode: barcodeEvaluation{AssignedStudentID: p.studentID, AssignedTemplateID: p.templateID, AssignedSheetSerial: p.sheetSerial}})
		if err = queueDecodedPageQualityTx(ctx, tx, grouped, DecodedPageInput{SourceIndex: pageNo, FileAssetID: p.assetID, SHA256: p.sha, Width: p.width, Height: p.height}, p.pageID, p.id); err != nil {
			return err
		}
	}
	if err = reconcileDecodedFileIdentityTx(ctx, tx, grouped, identity); err != nil {
		return err
	}
	return nil
}
