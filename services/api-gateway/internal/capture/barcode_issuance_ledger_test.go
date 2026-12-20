package capture

import (
	"database/sql/driver"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTemplateBarcodesUseLockedLayoutPageNumbersAndNoStudentBinding(t *testing.T) {
	keyring, claims := captureBarcodeFixture()
	query := printLedgerQuery{
		fragments: []string{"tenant_id=$1 AND id=$2::uuid AND status='locked' AND deleted_at IS NULL"},
		args:      []driver.Value{claims.TenantID, claims.TemplateID}, columns: 3,
		values: [][]driver.Value{{claims.ExamID, claims.TemplateContentHash, []byte(`{"pages":[{"page_no":1},{"page_no":3}]}`)}},
	}
	store := printLedgerStore(t, []printLedgerQuery{query})
	store.barcodeKeyring = keyring
	out, err := store.IssueTemplateBarcodes(t.Context(), claims.TenantID, claims.TemplateID)
	if err != nil || out.TemplateID != claims.TemplateID || out.TemplateContentHash != claims.TemplateContentHash || out.KeyID != keyring.ActiveKeyID || len(out.Pages) != 2 {
		t.Fatalf("wrong locked template barcode set: %+v %v", out, err)
	}
	for i, pageNo := range []int{1, 3} {
		got, err := keyring.Verify(out.Pages[i].Value)
		if err != nil || out.Pages[i].PageNo != pageNo || got.PageNo != pageNo || got.Version != 1 || got.StudentID != "" || got.SheetSerial != "" ||
			got.TenantID != claims.TenantID || got.ExamID != claims.ExamID || got.TemplateID != claims.TemplateID || got.TemplateContentHash != claims.TemplateContentHash || got.Nonce == "" {
			t.Fatalf("wrong signed template page claims: %+v %v", got, err)
		}
	}

	// 第二页无效时，不能返回已经签好的第一页作为一份可用的条码集。
	query.values[0][2] = []byte(`{"pages":[{"page_no":1},{"page_no":0}]}`)
	invalid := printLedgerStore(t, []printLedgerQuery{query})
	invalid.barcodeKeyring = keyring
	if partial, err := invalid.IssueTemplateBarcodes(t.Context(), claims.TenantID, claims.TemplateID); !errors.Is(err, ErrInvalidTransition) || len(partial.Pages) != 0 {
		t.Fatalf("invalid layout returned a partial barcode set: %+v %v", partial, err)
	}
}

func TestStudentBarcodeIssuanceReplayReturnsExistingSheetsAndRejectsChangedRoster(t *testing.T) {
	const (
		studentA = "aaaaaaaa-1111-4111-8111-111111111111"
		studentB = "bbbbbbbb-2222-4222-8222-222222222222"
		studentC = "cccccccc-3333-4333-8333-333333333333"
	)
	issued := time.Date(2026, 11, 16, 8, 0, 0, 0, time.FixedZone("test-offset", 8*3600))
	for _, tc := range []struct {
		name, lastStudent string
		wantConflict      bool
	}{
		{name: "same roster different order and UUID casing", lastStudent: strings.ToUpper(studentA)},
		{name: "changed roster", lastStudent: studentC, wantConflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []collectionSQLStep{{kind: "begin"},
				captureTxQuery(3, [][]driver.Value{{"exam", "frozen-hash", []byte(fixturePrintLayout)}}, []driver.Value{"tenant", "template"},
					"FROM answer_sheet_template WHERE tenant_id=$1 AND id=$2::uuid AND status='locked'", "FOR SHARE"),
				captureTxQuery(2, [][]driver.Value{{"batch", studentBarcodeRequestHash([]string{studentA, studentB})}}, []driver.Value{"tenant", "template", "original-request"},
					"FROM answer_sheet_print_batch", "WHERE tenant_id=$1 AND template_id=$2::uuid AND idempotency_key=$3"),
			}
			// 回放只读取原台账。即使签名器和原底图不可用，也不应创建新纸张或更换序列号。
			if tc.wantConflict {
				steps = append(steps, collectionSQLStep{kind: "rollback"})
			} else {
				steps = append(steps,
					captureTxQuery(5, [][]driver.Value{{"batch", "template", "frozen-hash", "retired-key", issued}}, []driver.Value{"tenant", "batch"},
						"FROM answer_sheet_print_batch", "WHERE tenant_id=$1 AND id=$2::uuid"),
					captureTxQuery(4, [][]driver.Value{{studentA, "sheet-a", int64(1), "stored-barcode-a"}, {studentB, "sheet-b", int64(1), "stored-barcode-b"}},
						[]driver.Value{"tenant", "batch"}, "p.tenant_id=s.tenant_id AND p.print_sheet_id=s.id", "ORDER BY s.ordinal,p.page_no"),
					collectionSQLStep{kind: "commit"})
			}
			store, _ := collectionProbeStore(t, steps)
			mux := http.NewServeMux()
			mux.HandleFunc("POST /templates/{id}/student-barcodes", NewHandler(store, nil, nil, nil, nil).IssueStudentBarcodes)
			request := IssueStudentBarcodesInput{StudentIDs: []string{studentB, tc.lastStudent}, IdempotencyKey: " original-request "}
			rec := captureWorkflowRequest(t, mux, "POST", "/templates/template/student-barcodes", captureWorkflowBody(t, request), nil, nil)
			if tc.wantConflict {
				requireCaptureWorkflowError(t, rec, http.StatusConflict, "capture_revision_conflict")
				return
			}
			type response struct{ Barcodes IssuedStudentBarcodes }
			out := captureWorkflowJSON[response](t, rec, http.StatusOK).Barcodes
			if out.PrintBatchID != "batch" || out.KeyID != "retired-key" || out.TemplateContentHash != "frozen-hash" || !out.IssuedAt.Equal(issued) || len(out.Students) != 2 {
				t.Fatalf("issuance replay lost its ledger identity: %+v", out)
			}
			for i, want := range []struct{ student, sheet, barcode string }{{studentA, "sheet-a", "stored-barcode-a"}, {studentB, "sheet-b", "stored-barcode-b"}} {
				row := out.Students[i]
				if row.StudentID != want.student || row.SheetSerial != want.sheet || len(row.Pages) != 1 || row.Pages[0] != (IssuedPageBarcode{PageNo: 1, Value: want.barcode}) {
					t.Fatalf("issuance replay changed the original student sheets: %+v", out.Students)
				}
			}
		})
	}
}
