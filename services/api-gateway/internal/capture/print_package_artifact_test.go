package capture

import (
	"bytes"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/files"
	pdfsource "github.com/speedata/pdfdisassembler"
)

func TestStudentPrintArtifactInfoCountsPhysicalPagesWithoutReadingSourceOrBarcodes(t *testing.T) {
	_, _, query := printArtifactTestFixture(t)
	query.values[0][6] = int64(1000)
	store := printLedgerStore(t, []printLedgerQuery{query})
	info, err := store.GetStudentPrintArtifactInfo(t.Context(), "tenant", "batch")
	if err != nil || info.PageCount != 2000 || info.ExamID != "exam" || info.Input.PrintBatchID != "batch" || len(info.Input.LedgerSHA256) != 64 {
		t.Fatalf("unexpected artifact info %+v, err=%v", info, err)
	}
}

func TestStudentPrintArtifactInfoRequiresLayoutOnlyWhenLegacyTemplateLacksQRCodeRegions(t *testing.T) {
	for _, test := range []struct {
		name   string
		layout string
		want   error
	}{
		{
			name:   "one page lacks QR region",
			layout: `{"pages":[{"page_no":1,"width":1000,"height":1400,"identity_regions":[{"id":"QR"}]},{"page_no":2,"width":1400,"height":1000}]}`,
			want:   ErrPrintLayoutConfirmationRequired,
		},
		{
			name:   "all pages declare QR regions",
			layout: `{"pages":[{"page_no":1,"width":1000,"height":1400,"identity_regions":[{"id":"QR"}]},{"page_no":2,"width":1400,"height":1000,"identity_regions":[{"label":"二维码"}]}]}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, query := printArtifactTestFixture(t)
			query.values[0][6] = int64(1000)
			query.values[0][8] = nil
			query.values[0][14] = []byte(test.layout)
			store := printLedgerStore(t, []printLedgerQuery{query})
			info, err := store.GetStudentPrintArtifactInfo(t.Context(), "tenant", "batch")
			if !errors.Is(err, test.want) || err == nil && info.PageCount != 2000 {
				t.Fatalf("artifact info %+v, err=%v, want=%v", info, err, test.want)
			}
		})
	}
}

func TestStudentPrintArtifactUsesFrozenInputAndRechecksLedgerBeforeReturning(t *testing.T) {
	for _, scenario := range []struct {
		name       string
		staleInput bool
		scanned    bool
	}{
		{name: "same issued ledger"},
		{name: "foreign ledger fingerprint", staleInput: true},
		{name: "scanned while rendering", scanned: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			background, getPackage, getInfo := printArtifactTestFixture(t)
			queries := append([]printLedgerQuery{getInfo}, getPackage...)
			if !scenario.staleInput {
				// 完成后重新读台账。模拟第二次查询看到扫描状态，已写文件也不能上传。
				afterRender := getInfo
				afterRender.values = [][]driver.Value{append([]driver.Value{}, getInfo.values[0]...)}
				afterRender.values[0][13] = !scenario.scanned
				queries = append(queries, afterRender)
			}
			store := printLedgerStore(t, queries)
			objects := files.NewMemoryObjectStorage()
			if err := objects.Put(t.Context(), "bucket", "source.pdf", bytes.NewReader(background.payload), int64(len(background.payload)), "application/pdf"); err != nil {
				t.Fatal(err)
			}
			store.printObjects = objects
			info, err := store.GetStudentPrintArtifactInfo(t.Context(), "tenant", "batch")
			if err != nil {
				t.Fatal(err)
			}
			if scenario.staleInput {
				info.Input.LedgerSHA256 = strings.Repeat("0", 64)
			}
			var output bytes.Buffer
			writtenPages, err := store.WriteStudentPrintArtifact(t.Context(), &output, "tenant", info.ExamID, info.Input)
			switch {
			case scenario.staleInput:
				if !errors.Is(err, ErrInvalidTransition) || writtenPages != 0 || output.Len() != 0 {
					t.Fatalf("stale input wrote %d pages, %d bytes, err=%v", writtenPages, output.Len(), err)
				}
			case scenario.scanned:
				if !errors.Is(err, ErrInvalidTransition) || writtenPages != 0 || output.Len() == 0 {
					t.Fatalf("obsolete artifact returned %d pages, %d bytes, err=%v", writtenPages, output.Len(), err)
				}
			default:
				if err != nil || writtenPages != 4 {
					t.Fatalf("returned %d pages, err=%v", writtenPages, err)
				}
				doc, err := pdfsource.Open(bytes.NewReader(output.Bytes()))
				if err != nil {
					t.Fatal(err)
				}
				pages, err := doc.Pages()
				if err != nil || len(pages) != 4 {
					t.Fatalf("PDF contains %d pages, err=%v", len(pages), err)
				}
			}
		})
	}
}

func printArtifactTestFixture(t *testing.T) (*studentPrintBackground, []printLedgerQuery, printLedgerQuery) {
	t.Helper()
	background := samplePrintBackground(t)
	digest := sha256.Sum256(background.payload)
	hash := hex.EncodeToString(digest[:])
	layout := printLayoutJSON(&StudentPrintLayout{SourceSHA256: hash, Pages: []StudentPrintQRPage{
		{PageNo: 2, X: .03, Y: .70, Width: .24, Height: .27},
		{PageNo: 1, X: .03, Y: .70, Width: .24, Height: .27},
	}})
	getPackage := printLedgerPackageQueries()
	getPackage[0].values[0][10] = layout
	getPackage = append(getPackage, printLedgerQuery{
		fragments: []string{"FROM answer_sheet_template t", "f.lifecycle_status='active'"},
		args:      []driver.Value{"tenant", "template", "frozen-hash"}, columns: 6,
		values: [][]driver.Value{{"asset", "bucket", "source.pdf", "application/pdf", hash, int64(len(background.payload))}},
	})
	batch := getPackage[0].values[0]
	getInfo := printLedgerQuery{
		fragments: []string{"FROM answer_sheet_print_batch b", "t.content_hash=b.template_content_hash",
			"p.exam_id=t.exam_id", "f.lifecycle_status='active'", "count(*)=b.sheet_count",
			"bool_and(sh.status='issued')", "sh.tenant_id=b.tenant_id AND sh.print_batch_id=b.id",
			"CASE WHEN b.print_layout IS NULL THEN t.layout END"},
		args: []driver.Value{"tenant", "batch"}, columns: 15,
		values: [][]driver.Value{{
			batch[0], batch[1], batch[3], batch[4], batch[5], batch[6], batch[7], batch[8], layout,
			"asset", hash, "application/pdf", int64(len(background.payload)), true, nil,
		}},
	}
	return background, getPackage, getInfo
}
