package capture

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestRenderStudentPrintPackageIsDeterministicAndContainsOnePagePerLedgerPage(t *testing.T) {
	pkg := StudentPrintPackage{
		PrintBatchID:        "11111111-1111-4111-8111-111111111111",
		ExamID:              "22222222-2222-4222-8222-222222222222",
		TemplateID:          "33333333-3333-4333-8333-333333333333",
		TemplateContentHash: "sha256:" + strings.Repeat("a", 64),
		KeyID:               "2026-01",
		IssuedAt:            time.Date(2026, 7, 28, 9, 0, 0, 0, time.UTC),
		QRLayout: &StudentPrintLayout{Pages: []StudentPrintQRPage{
			{PageNo: 1, X: .82, Y: .85, Width: .16, Height: .12},
			{PageNo: 2, X: .82, Y: .85, Width: .16, Height: .12},
		}},
		Sheets: []PrintPackageSheet{{
			StudentID:   "44444444-4444-4444-8444-444444444444",
			SheetSerial: "55555555-5555-4555-8555-555555555555",
			Ordinal:     1,
			Pages: []PrintPackagePage{
				{
					PageNo: 1, TemplateWidth: 1000, TemplateHeight: 1400,
					BarcodeValue: "EG1." + strings.Repeat("A", 180) + ".signature",
					QuestionRegions: []PrintPackageRegion{
						{Label: "Q1", X: 0.08, Y: 0.1, Width: 0.84, Height: 0.25},
						{Label: "Q2", X: 0.08, Y: 0.45, Width: 0.84, Height: 0.35},
					},
				},
				{
					PageNo: 2, TemplateWidth: 1000, TemplateHeight: 1400,
					BarcodeValue: "EG1." + strings.Repeat("B", 180) + ".signature",
				},
			},
		}},
	}

	// 打印台账是不可变凭据；相同输入必须得到相同 PDF 字节和摘要，便于下载核对。
	first, firstDigest, err := RenderStudentPrintPackage(pkg)
	if err != nil {
		t.Fatal(err)
	}
	second, secondDigest, err := RenderStudentPrintPackage(pkg)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) || firstDigest != secondDigest {
		index := firstByteDifference(first, second)
		t.Fatalf("immutable print ledger must render byte-identical packages: first_difference=%d first_digest=%s second_digest=%s",
			index, firstDigest, secondDigest)
	}
	if !bytes.HasPrefix(first, []byte("%PDF-")) || !bytes.Contains(first, []byte("%%EOF")) {
		t.Fatal("renderer did not produce a complete PDF")
	}
	if got := bytes.Count(first, []byte("/Type /Page\n")); got != 2 {
		t.Fatalf("expected one PDF page per print-ledger page, got %d", got)
	}
	if !strings.HasPrefix(firstDigest, "sha256:") || len(firstDigest) != len("sha256:")+64 {
		t.Fatalf("unexpected package digest: %q", firstDigest)
	}
}

func firstByteDifference(first, second []byte) int {
	for index := 0; index < len(first) && index < len(second); index++ {
		if first[index] != second[index] {
			return index
		}
	}
	if len(first) != len(second) {
		return min(len(first), len(second))
	}
	return -1
}

func TestRenderStudentPrintPackageRejectsInvalidLedger(t *testing.T) {
	if _, _, err := RenderStudentPrintPackage(StudentPrintPackage{}); err == nil {
		t.Fatal("empty print ledger must be rejected")
	}
}

type printPackageTestOutput func([]byte) (int, error)

func (out printPackageTestOutput) Write(data []byte) (int, error) { return out(data) }

func TestWriteStudentPrintPackageRejectsPartialArtifact(t *testing.T) {
	pkg := printDownloadFixture()
	pkg.background = samplePrintBackground(t)

	t.Run("incomplete write", func(t *testing.T) {
		// 写入 PDF 对象开头时，底层库可能忽略这一次短写。后续写入即使可用也不能返回摘要。
		failed := false
		out := printPackageTestOutput(func(data []byte) (int, error) {
			if !failed && bytes.HasSuffix(data, []byte(" 0 obj\n")) {
				failed = true
				return len(data) / 2, nil
			}
			return len(data), nil
		})
		size, digest, err := writeStudentPrintPackage(t.Context(), out, pkg)
		if !errors.Is(err, io.ErrShortWrite) || size != 0 || digest != "" {
			t.Fatalf("size=%d digest=%q error=%v", size, digest, err)
		}
	})
	t.Run("canceled after writing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var written int
		out := printPackageTestOutput(func(data []byte) (int, error) {
			written += len(data)
			cancel()
			return len(data), nil
		})
		size, digest, err := writeStudentPrintPackage(ctx, out, pkg)
		if written == 0 || !errors.Is(err, context.Canceled) || size != 0 || digest != "" {
			t.Fatalf("written=%d size=%d digest=%q error=%v", written, size, digest, err)
		}
	})
}
