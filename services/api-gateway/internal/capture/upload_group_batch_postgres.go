package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
)

// 通过两种路径共用的身份和人工改动检查后，只有无条码、未改页号的原始解码页可以批写。
const uploadGroupBatchEligibleSQL = `
 cp.status='decoded' AND cp.assigned_page_no=cp.source_index AND cp.barcode_student_id IS NULL
 AND cp.barcode_template_id IS NULL AND cp.sheet_serial IS NULL AND cp.page_identity->>'barcode_status'='none'
 AND cp.page_identity->'barcode_observations'='[]' AND cp.page_identity->>'grouping_status'='waiting_files'
 AND cp.page_identity->'upload_group_id'=to_jsonb(cf.upload_group_id)
 AND sp.page_no=cp.source_index AND sp.file_asset_id=cp.decoded_file_asset_id`

func canBatchUploadGroup(pages []uploadGroupPage, perStudent int) bool {
	// 登记目前最多每卷 20 页。若以后放宽限制，整卷装不进一批时仍可逐卷处理。
	if perStudent < 1 || perStudent > decodeUploadMaxPages {
		return false
	}
	seen := make(map[string]bool, len(pages))
	for _, page := range pages {
		if !page.readyForBatch || seen[page.pageID] {
			return false
		}
		seen[page.pageID] = true
	}
	return true
}

type uploadGroupMove struct {
	CapturePageID    string `json:"capture_page_id"`
	SubmissionPageID string `json:"submission_page_id"`
	SourceID         string `json:"source_id"`
	TargetID         string `json:"target_id"`
	PageNo           int    `json:"page_no"`
}

// 调用方已锁住批次、来源答卷和两张表的页，文件、迁页、质检和回执在同一事务内完成。
// 每批限 500 页且不拆开同一份答卷。所有页都迁完后才检查哪些旧答卷不再有有效页。
func assignUploadGroupBatchTx(ctx context.Context, tx *sql.Tx, scope decodedFileScope, pages []uploadGroupPage) error {
	perStudent := scope.file.PagesPerStudent
	chunkSize := decodeUploadMaxPages / perStudent * perStudent
	oldIDs := map[string]bool{}
	for chunk := range slices.Chunk(pages, chunkSize) {
		targets := make([]string, len(chunk)/perStudent)
		for i := range targets {
			targets[i] = uuid.NewString()
		}
		moves := make([]uploadGroupMove, len(chunk))
		tasks := make([]map[string]any, len(chunk))
		for i, p := range chunk {
			target, pageNo := targets[i/perStudent], i%perStudent+1
			oldIDs[p.submissionID] = true
			moves[i] = uploadGroupMove{
				CapturePageID: p.id, SubmissionPageID: p.pageID, SourceID: p.submissionID, TargetID: target, PageNo: pageNo,
			}
			tasks[i] = decodedQualityPayload(target, DecodedPageInput{SourceIndex: pageNo, FileAssetID: p.assetID, SHA256: p.sha}, p.pageID, p.id)
		}
		if err := moveUploadGroupChunkTx(ctx, tx, scope, targets, moves); err != nil {
			return err
		}
		if err := queueDecodedQualityTasksTx(ctx, tx, scope, tasks); err != nil {
			return err
		}
	}
	ids := make([]string, 0, len(oldIDs))
	for id := range oldIDs {
		ids = append(ids, id)
	}
	_, err := tx.ExecContext(ctx, `UPDATE submission s SET deleted_at=now(),updated_at=now()
WHERE s.tenant_id=$1 AND s.id=ANY($2::uuid[]) AND NOT EXISTS (
 SELECT 1 FROM capture_page cp WHERE cp.tenant_id=s.tenant_id AND cp.submission_id=s.id AND cp.deleted_at IS NULL AND cp.status<>'deleted'
)`, scope.tenantID, ids)
	return err
}

func moveUploadGroupChunkTx(ctx context.Context, tx *sql.Tx, scope decodedFileScope, targets []string, moves []uploadGroupMove) error {
	f := scope.file
	batch, err := json.Marshal(moves)
	if err != nil {
		return err
	}
	if err = execDecodedBatchTx(ctx, tx, len(targets), `
INSERT INTO submission(id,tenant_id,exam_id,source_type,status,expected_page_count,actual_page_count,quality_status,quality_issues,collected_by,identity_status)
SELECT t.id,$1,$2::uuid,'image_upload','pages_uploaded',$3,$3,'unchecked','[]',$4::uuid,'unassigned'
FROM unnest($5::uuid[]) WITH ORDINALITY AS t(id,position) ORDER BY t.position`, scope.tenantID, scope.examID, f.PagesPerStudent, f.UploadedBy, targets); err != nil {
		return err
	}
	// 未识别页先用占位号，给后续模板匹配留出正式页码。分表写入让触发器和质检外键看见新归属。
	if err = execDecodedBatchTx(ctx, tx, len(moves), `
UPDATE submission_page sp SET submission_id=m.target_id,page_no=1000000+m.page_no,updated_at=now()
FROM jsonb_to_recordset($2::jsonb) m(submission_page_id uuid,source_id uuid,target_id uuid,page_no int)
WHERE sp.tenant_id=$1 AND sp.id=m.submission_page_id AND sp.submission_id=m.source_id AND sp.deleted_at IS NULL`, scope.tenantID, batch); err != nil {
		return err
	}
	return execDecodedBatchTx(ctx, tx, len(moves), `
UPDATE capture_page cp SET submission_id=m.target_id,assigned_page_no=m.page_no,status='quality_checking',
 page_identity=cp.page_identity||jsonb_build_object('grouping_status','complete','expected_pages',$4::int,'received_pages',$4::int,
 'upload_page_no',m.page_no,'upload_group_id',$5::text),revision=cp.revision+1,updated_at=now()
FROM jsonb_to_recordset($3::jsonb) m(capture_page_id uuid,submission_page_id uuid,source_id uuid,target_id uuid,page_no int)
WHERE cp.tenant_id=$1 AND cp.capture_batch_id=$2::uuid AND cp.id=m.capture_page_id AND cp.submission_id=m.source_id
 AND cp.submission_page_id=m.submission_page_id AND cp.deleted_at IS NULL AND cp.status='decoded'`,
		scope.tenantID, f.CaptureBatchID, batch, f.PagesPerStudent, f.UploadGroupID)
}
