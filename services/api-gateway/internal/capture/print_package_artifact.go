package capture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"
	"time"
)

// MaxSynchronousPrintPackagePages 是 HTTP 即时下载允许渲染的物理页数上限。
const MaxSynchronousPrintPackagePages = 100

// StudentPrintArtifactInput 只保存批次和版本。Worker 从同一租户台账读取签名页及底图。
type StudentPrintArtifactInput struct {
	PrintBatchID string `json:"print_batch_id"`
	LedgerSHA256 string `json:"ledger_sha256"`
}

// StudentPrintArtifactInfo 提供作业版本和批次物理页数，调用方按此划分即时下载与异步生成。
type StudentPrintArtifactInfo struct {
	Input     StudentPrintArtifactInput
	ExamID    string
	PageCount int
}

type studentPrintArtifactLedger struct {
	TenantID, BatchID, ExamID, TemplateID, TemplateHash, KeyID string
	IssuedAt                                                   time.Time
	SheetCount, PagesPerSheet                                  int
	SourceAssetID, SourceSHA256, SourceContentType             string
	SourceSize                                                 int64
	QRLayout                                                   *StudentPrintLayout
}

// GetStudentPrintArtifactInfo 仅查询台账元数据，供已完成考试授权的提交与下载入口使用。
// 有纸张处于已扫描、冲突或作废状态时拒绝沿用产物。状态和元数据均从同一 SQL 快照读取。
func (s *PostgresStore) GetStudentPrintArtifactInfo(ctx context.Context, tenantID, batchID string) (StudentPrintArtifactInfo, error) {
	ledger := studentPrintArtifactLedger{TenantID: tenantID}
	var rawLayout, templateLayout []byte
	var issued bool
	err := s.db.QueryRowContext(ctx, `
SELECT b.id::text,b.exam_id::text,b.template_id::text,b.template_content_hash,b.key_id,
  b.issued_at,b.sheet_count,b.page_count,b.print_layout,
  COALESCE(f.id::text,''),COALESCE(f.hash_sha256,''),COALESCE(f.content_type,''),COALESCE(f.size_bytes,0),
  (SELECT count(*)=b.sheet_count AND COALESCE(bool_and(sh.status='issued'),false)
   FROM answer_sheet_print_sheet sh WHERE sh.tenant_id=b.tenant_id AND sh.print_batch_id=b.id),
  CASE WHEN b.print_layout IS NULL THEN t.layout END
`+studentPrintBatchJoin+studentPrintSourceLeftJoin+`
WHERE b.tenant_id=$1 AND b.id=$2::uuid
`, tenantID, batchID).Scan(
		&ledger.BatchID, &ledger.ExamID, &ledger.TemplateID, &ledger.TemplateHash, &ledger.KeyID,
		&ledger.IssuedAt, &ledger.SheetCount, &ledger.PagesPerSheet, &rawLayout,
		&ledger.SourceAssetID, &ledger.SourceSHA256, &ledger.SourceContentType, &ledger.SourceSize, &issued, &templateLayout,
	)
	if err != nil {
		return StudentPrintArtifactInfo{}, mapNotFound(err)
	}
	if err := validatePrintPackagePageCount(ledger.SheetCount, ledger.PagesPerSheet); err != nil {
		return StudentPrintArtifactInfo{}, err
	}
	if !issued {
		return StudentPrintArtifactInfo{}, ErrInvalidTransition
	}
	if ledger.SourceAssetID == "" {
		return StudentPrintArtifactInfo{}, errPrintSourceMissing
	}
	if err := validatePrintSourceSize(ledger.SourceSize); err != nil {
		return StudentPrintArtifactInfo{}, err
	}
	if err := validatePrintSourceContentType(ledger.SourceContentType); err != nil {
		return StudentPrintArtifactInfo{}, err
	}
	ledger.QRLayout, err = decodeStudentPrintLayout(rawLayout)
	if err != nil {
		return StudentPrintArtifactInfo{}, ErrInvalidTransition
	}
	// 旧批次可能尚未确认二维码位置。用锁定模板判定并在提交前返回确认要求，避免后台重试无效任务。
	if ledger.QRLayout == nil {
		pages, err := printPackagePages(templateLayout, ledger.SheetCount, ledger.PagesPerSheet)
		if err != nil {
			return StudentPrintArtifactInfo{}, err
		}
		if _, err := normalizedStudentPrintLayout(pages, ledger.SourceSHA256, nil); err != nil {
			return StudentPrintArtifactInfo{}, err
		}
	}
	return ledger.info()
}

// WriteStudentPrintArtifact 将锁定版本的打印包装入调用方提供的写入目标，成功时返回物理页数。
// 台账或写入失败时调用方须丢弃已写出的内容。下载前仍需按当前台账核验可用性。
func (s *PostgresStore) WriteStudentPrintArtifact(ctx context.Context, dst io.Writer, tenantID, examID string, input StudentPrintArtifactInput) (int64, error) {
	digest, err := hex.DecodeString(input.LedgerSHA256)
	if input.PrintBatchID == "" || len(digest) != sha256.Size || err != nil {
		return 0, ErrInvalidInput
	}
	pkg, err := s.GetStudentPrintPackage(ctx, tenantID, input.PrintBatchID)
	if err != nil {
		return 0, err
	}
	// 用实际载入并验过摘要的底图生成同一指纹，避免异步提交到执行之间替换底图或首次确认位置。
	ledger := studentPrintArtifactLedger{
		TenantID: tenantID, BatchID: pkg.PrintBatchID, ExamID: pkg.ExamID, TemplateID: pkg.TemplateID,
		TemplateHash: pkg.TemplateContentHash, KeyID: pkg.KeyID, IssuedAt: pkg.IssuedAt,
		SheetCount: len(pkg.Sheets), PagesPerSheet: len(pkg.Sheets[0].Pages),
		SourceAssetID: pkg.background.assetID, SourceSHA256: pkg.background.sha256,
		SourceContentType: pkg.background.contentType, SourceSize: int64(len(pkg.background.payload)), QRLayout: pkg.QRLayout,
	}
	current, err := ledger.info()
	if err != nil {
		return 0, err
	}
	if current.Input != input || current.ExamID != examID {
		return 0, ErrInvalidTransition
	}
	if _, _, err := writeStudentPrintPackage(ctx, dst, pkg); err != nil {
		return 0, err
	}
	// 渲染可能持续数分钟。若这段时间已扫描同批纸张，执行器应在上传前丢弃临时文件。
	latest, err := s.GetStudentPrintArtifactInfo(ctx, tenantID, input.PrintBatchID)
	if err != nil {
		return 0, err
	}
	if latest != current {
		return 0, ErrInvalidTransition
	}
	return int64(current.PageCount), nil
}

func (ledger studentPrintArtifactLedger) info() (StudentPrintArtifactInfo, error) {
	ledger.IssuedAt = ledger.IssuedAt.UTC()
	ledger.SourceSHA256 = strings.ToLower(ledger.SourceSHA256)
	ledger.QRLayout = canonicalPrintLayout(ledger.QRLayout)
	// 签发事务为批次保存页序、序列号和签名条码，后续流程只更新纸张状态。
	// 首次位置确认和底图版本单独加入指纹。影响产物字节的渲染改动可提升指纹版本。
	raw, err := json.Marshal(ledger)
	if err != nil {
		return StudentPrintArtifactInfo{}, err
	}
	sum := sha256.Sum256(append([]byte("student-print-package-v1:"), raw...))
	return StudentPrintArtifactInfo{
		Input:     StudentPrintArtifactInput{PrintBatchID: ledger.BatchID, LedgerSHA256: hex.EncodeToString(sum[:])},
		ExamID:    ledger.ExamID,
		PageCount: ledger.SheetCount * ledger.PagesPerSheet,
	}, nil
}
