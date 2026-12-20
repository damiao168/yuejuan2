package paper

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

// 这里只核对已登记的版本和文件事实，不读取对象内容，也不把历史空绑定补成 text_only。
func referenceMaterialsAvailable(ctx context.Context, q postgresQueryer, tenant, exam string, question Question) (bool, error) {
	b := question.ReferenceMaterials
	if b == nil {
		return true, nil
	}
	var available bool
	err := q.QueryRowContext(ctx, `SELECT reference_authorization_active(m.tenant_id,m.id) AND m.content_hash=$5 AND m.revision=$6 AND m.mode=$7
 AND (SELECT count(*) FROM question_reference_manifest_item i WHERE i.tenant_id=m.tenant_id AND i.manifest_id=m.id)=$8
 AND NOT EXISTS(SELECT 1 FROM question_reference_manifest_item i JOIN file_asset f ON f.tenant_id=i.tenant_id AND f.id IN(i.source_file_asset_id,i.page_file_asset_id,i.derived_file_asset_id)
 WHERE i.tenant_id=m.tenant_id AND i.manifest_id=m.id AND (f.lifecycle_status<>'active' OR f.deleted_at IS NOT NULL
 OR (f.id=i.source_file_asset_id AND f.hash_sha256<>i.payload->'source'->>'source_sha256')
 OR (f.id=i.page_file_asset_id AND f.hash_sha256<>i.payload->'source'->>'sha256')
 OR (f.id=i.derived_file_asset_id AND f.hash_sha256<>i.payload->>'sha256')))
 FROM question_reference_manifest m WHERE m.tenant_id=$1 AND m.exam_id=$2 AND m.question_id=$3 AND m.id=$4`, tenant, exam, question.ID, b.ID, b.ContentHash, b.Revision, b.Mode, b.ImageCount).Scan(&available)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return available, err
}

func withReferenceReadiness(ctx context.Context, q postgresQueryer, tenant, exam string, questions []Question, result ReadinessResult) (ReadinessResult, error) {
	for _, question := range questions {
		if question.ReferenceMaterials != nil {
			result.referenceQuestions = append(result.referenceQuestions, question)
		}
	}
	if len(result.referenceQuestions) == 0 {
		return result, nil
	}
	check := ReadinessCheck{Code: "reference_materials", Label: "本题参考材料", Passed: true, Severity: "blocker", Section: "questions", Message: "参考材料版本与文件状态可用"}
	for _, question := range result.referenceQuestions {
		available, err := referenceMaterialsAvailable(ctx, q, tenant, exam, question)
		if err != nil {
			return result, err
		}
		if !available {
			check.Passed = false
			check.Message = "参考材料已撤回或文件不可用，请核对本题材料"
			result.Ready = false
		}
	}
	result.Checks = append(result.Checks, check)
	return result, nil
}

// 确认和开考在考试锁内，按清单 ID、文件 ID 顺序持共享锁至提交。
// 撤回或隔离若先完成则阻断；若后取得锁，冻结保留原内容而后续试改仍受实时授权约束。
func lockReadinessReferenceMaterials(ctx context.Context, tx *sql.Tx, tenant, exam string, questions []Question) error {
	ids := []string{}
	for _, question := range questions {
		if question.ReferenceMaterials != nil {
			// 锁集合沿用旧查询的逗号分隔；可用性复核仍使用原清单标识。
			ids = append(ids, strings.Split(question.ReferenceMaterials.ID, ",")...)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	ids = db.CanonicalUUIDFilters(ids)
	// 题库转移的清单仍依赖原授权；一次排序锁住所有祖先，避免仅锁目标而遗漏并发撤回。
	manifestRows, err := tx.QueryContext(ctx, `WITH RECURSIVE chain AS (
 SELECT id,origin_manifest_id FROM question_reference_manifest WHERE tenant_id=$1 AND exam_id=$2 AND id=ANY($3::uuid[])
 UNION SELECT m.id,m.origin_manifest_id FROM question_reference_manifest m JOIN chain c ON c.origin_manifest_id=m.id WHERE m.tenant_id=$1
) SELECT m.id::text FROM question_reference_manifest m JOIN chain c ON c.id=m.id WHERE m.tenant_id=$1 ORDER BY m.id FOR SHARE OF m`, tenant, exam, ids)
	if err != nil {
		return err
	}
	defer manifestRows.Close()
	for manifestRows.Next() {
		var id string
		if err = manifestRows.Scan(&id); err != nil {
			manifestRows.Close()
			return err
		}
	}
	err = manifestRows.Err()
	manifestRows.Close()
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id::text FROM file_asset WHERE tenant_id=$1 AND id IN(SELECT unnest(ARRAY[i.source_file_asset_id,i.page_file_asset_id,i.derived_file_asset_id]) FROM question_reference_manifest_item i WHERE i.tenant_id=$1 AND i.manifest_id=ANY($2::uuid[])) ORDER BY id FOR SHARE`, tenant, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, question := range questions {
		available, e := referenceMaterialsAvailable(ctx, tx, tenant, exam, question)
		if e != nil {
			return e
		}
		if !available {
			return ErrNotReady
		}
	}
	return nil
}
