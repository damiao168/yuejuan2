package report

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
)

func TestReportCommandPreservesArtifactAndNewOperationIsDistinct(t *testing.T) {
	store := NewMemoryStore()
	ctx := commandreceipt.WithID(context.Background(), "export-one")
	first, err := store.Export(ctx, "tenant", "exam", "actor")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Export(ctx, "tenant", "exam", "actor")
	if err != nil || first.ReportID != second.ReportID || !bytes.Equal(first.Content, second.Content) || store.ExportCount() != 1 {
		t.Fatalf("artifact replay: %+v %v", second, err)
	}
	next, err := store.Export(commandreceipt.WithID(ctx, "export-two"), "tenant", "exam", "actor")
	if err != nil || next.ReportID == first.ReportID || store.ExportCount() != 2 {
		t.Fatalf("new operation: %+v %v", next, err)
	}
}

func TestRecoverReportCommandRequiresCurrentManagementOfStoredExam(t *testing.T) {
	const examID, commandID = "original-exam", "legacy-export"
	owner := auth.User{ID: "actor", TenantID: "tenant", Roles: []string{"school_admin"}, Permissions: []string{"report:export"},
		DataScope: map[string]any{"scope": "school", "school_id": "original-school"}}
	store := NewMemoryStore()
	export, err := store.Export(commandreceipt.WithID(t.Context(), commandID), owner.TenantID, examID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	identities := auth.NewMemoryStore()
	identities.AddResourceBoundary("exam", examID, auth.ResourceBoundary{TenantID: owner.TenantID, SchoolID: "original-school", ExamID: examID})
	handler := NewHandler(store, identities)

	recover := func(user auth.User) *httptest.ResponseRecorder {
		t.Helper()
		scope, err := identities.ResolveAccessScope(t.Context(), user)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/report-commands/"+commandID, nil)
		req.SetPathValue("commandId", commandID)
		rec := httptest.NewRecorder()
		handler.RecoverCommand(rec, req.WithContext(auth.WithAccessScope(auth.WithUser(req.Context(), user), scope)))
		return rec
	}
	rec := recover(owner)
	var receipt commandreceipt.Receipt
	var recovered ExportResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil || receipt.Status != "succeeded" ||
		receipt.TargetID != examID || json.Unmarshal(receipt.Result, &recovered) != nil || !bytes.Equal(recovered.Content, export.Content) {
		t.Fatalf("expected original export in receipt, got %d %s", rec.Code, rec.Body.String())
	}

	owner.DataScope = map[string]any{"scope": "school", "school_id": "other-school"}
	rec = recover(owner)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected forbidden after moving schools, got %d %s", rec.Code, rec.Body.String())
	}

	// 同一人保留导出权限，还能因任课看见原考试，但已不再管理原学校。
	owner.Roles = []string{"teacher"}
	owner.DataScope = map[string]any{"scope": "exam_task", "exam_id": examID}
	rec = recover(owner)
	if rec.Code != http.StatusForbidden || bytes.Contains(rec.Body.Bytes(), []byte(export.ReportID)) {
		t.Fatalf("expected forbidden without original export, got %d %s", rec.Code, rec.Body.String())
	}

	owner.ID = "other-actor"
	rec = recover(owner)
	receipt = commandreceipt.Receipt{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil || receipt.Status != "not_accepted" || len(receipt.Result) != 0 {
		t.Fatalf("expected no receipt for another actor, got %d %s", rec.Code, rec.Body.String())
	}
}
