package capture

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestStudentSheetCommandsRejectInvalidInputBeforePersistence(t *testing.T) {
	_, claims := captureBarcodeFixture()
	// 这些请求在开启事务前就应被拒绝，因此这里不连接台账数据库。
	handler := NewHandler(NewPostgresStore(nil), nil, nil, nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/answer-sheet-templates/{id}/student-barcodes", handler.IssueStudentBarcodes)
	mux.HandleFunc("POST /api/v1/answer-sheet-print-sheets/{id}/revoke", handler.RevokeStudentSheet)
	mux.HandleFunc("POST /api/v1/answer-sheet-print-sheets/{id}/reprint", handler.ReprintStudentSheet)
	issue := "/api/v1/answer-sheet-templates/" + claims.TemplateID + "/student-barcodes"
	sheet := "/api/v1/answer-sheet-print-sheets/" + claims.SheetSerial
	for _, tc := range []struct {
		name, path string
		input      any
	}{
		{"signing requires students", issue, IssueStudentBarcodesInput{IdempotencyKey: "issue-1"}},
		{"signing rejects a student number", issue, IssueStudentBarcodesInput{StudentIDs: []string{"2026001"}, IdempotencyKey: "issue-1"}},
		{"signing requires an idempotency key", issue, IssueStudentBarcodesInput{StudentIDs: []string{claims.StudentID}, IdempotencyKey: "  "}},
		{"revocation requires a sheet serial", "/api/v1/answer-sheet-print-sheets/invalid/revoke", StudentSheetLifecycleInput{Reason: "纸张损坏"}},
		{"revocation requires a reason", sheet + "/revoke", StudentSheetLifecycleInput{Reason: "  "}},
		{"reprint requires a reason", sheet + "/reprint", ReprintStudentSheetInput{Reason: "  ", IdempotencyKey: "reprint-1"}},
		{"reprint requires an idempotency key", sheet + "/reprint", ReprintStudentSheetInput{Reason: "纸张损坏", IdempotencyKey: "  "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := captureWorkflowRequest(t, mux, http.MethodPost, tc.path, captureWorkflowBody(t, tc.input), nil, nil)
			requireCaptureWorkflowError(t, response, http.StatusBadRequest, "capture_invalid_input")
		})
	}
}

func TestControlledBarcodeVerificationDuringKeyRotation(t *testing.T) {
	previous, claims := captureBarcodeFixture()
	printed, err := previous.Sign(claims)
	if err != nil {
		t.Fatal(err)
	}
	// 已印出的条码由载荷中的密钥标识验证，轮换后新签发才使用新密钥。
	current := BarcodeKeyring{ActiveKeyID: "new-key", Keys: map[string][]byte{
		previous.ActiveKeyID: previous.Keys[previous.ActiveKeyID],
		"new-key":            []byte(strings.Repeat("n", 32)),
	}}
	verified, err := current.Verify(printed)
	if err != nil || verified.KeyID != previous.ActiveKeyID || verified.SheetSerial != claims.SheetSerial {
		t.Fatalf("printed sheet lost its identity during rotation: %+v, %v", verified, err)
	}
	newBarcode, err := current.Sign(claims)
	if err != nil {
		t.Fatal(err)
	}
	verified, err = current.Verify(newBarcode)
	if err != nil || verified.KeyID != current.ActiveKeyID || verified.StudentID != claims.StudentID {
		t.Fatalf("new issuance did not use the active key: %+v, %v", verified, err)
	}
	delete(current.Keys, previous.ActiveKeyID)
	if _, err = current.Verify(printed); !errors.Is(err, ErrBarcodeInvalid) || barcodeRejectionCode(err) != "key_unknown" {
		t.Fatalf("removed key must no longer authenticate a sheet: %v", err)
	}
	current.Keys[current.ActiveKeyID] = []byte("short-key")
	if value, err := current.Sign(claims); value != "" || !errors.Is(err, ErrBarcodeInvalid) {
		t.Fatalf("unusable active key produced a barcode: %q, %v", value, err)
	}
}

func TestMalformedControlledBarcodesPreserveScanRejectionCode(t *testing.T) {
	keyring, claims := captureBarcodeFixture()
	valid, err := keyring.Sign(claims)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ value, code string }{
		{"EG1." + strings.Repeat("A", 2045), "value_too_long"},
		{"EG1.incomplete", "format_invalid"},
		{"EG1.ew.signature", "payload_invalid"},
		{valid[:strings.LastIndexByte(valid, '.')+1] + "*", "signature_invalid"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			_, err := keyring.Verify(tc.value)
			if !errors.Is(err, ErrBarcodeInvalid) || barcodeRejectionCode(err) != tc.code {
				t.Fatalf("want rejection %q, got %v", tc.code, err)
			}
		})
	}
}

func TestSheetPageDuplicateRecoveryRespectsQualityOutcome(t *testing.T) {
	// 只解除重复页冲突，恢复后的页面仍受原质检结论约束。
	for _, tc := range []struct{ quality, want string }{
		{"passed", "normalized"},
		{"review", "needs_review"},
		{"failed", "quality_rejected"},
		{"unchecked", "quality_checking"},
	} {
		t.Run(tc.quality, func(t *testing.T) {
			if got := recoveredSheetPageStatus(tc.quality); got != tc.want {
				t.Fatalf("recovered page status = %q, want %q", got, tc.want)
			}
		})
	}
}
