package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exportjob"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/idempotency"
	"github.com/google/uuid"
)

func TestAuditIntegrityTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	owner := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, owner, []string{"teacher", "auditor", "tenant_admin"})
	runtime := panelRoleRLSPostgresDB(t, owner, dsn)
	maintenance := maintenanceRLSFixturePool(t, owner, dsn)
	objects := files.NewMemoryObjectStorage()
	const bucket = "edugrade-audit-integrity"
	router := e2ePostgresRLSRouterWithFiles(runtime, maintenance, objects, e2ePostgresFileConfig(bucket))
	auditor := e2eLoginWithTenant(t, router, "demo", "auditor", e2ePassword)
	manager := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	teacher := e2eLoginWithTenant(t, router, "demo", "teacher", e2ePassword)
	actorID := e2eLookupUserID(t, owner, "demo", "auditor")
	var tenant string
	if err := owner.QueryRow("SELECT tenant_id::text FROM app_user WHERE id=$1", actorID).Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	const action = "synthetic.audit.integrity"
	const key = "synthetic-private-token"
	var ids [3]string
	ctx := db.WithTenant(t.Context(), tenant)
	store := auth.NewPostgresStore(runtime)
	for i := range ids {
		ids[i] = uuid.NewString()
		if err := store.Audit(ctx, auth.AuditEvent{
			TenantID: tenant, ActorID: actorID, Action: action, TargetType: "user", TargetID: actorID,
			RequestID: ids[i], AfterValue: map[string]any{"public_label": "visible", "nested": map[string]any{"access_token": key}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	const list = "/api/v1/audit-logs"
	read := func(t *testing.T) string {
		t.Helper()
		response := e2eExpectStatus(t, router, http.MethodGet, list+"?action="+action, auditor, "", http.StatusOK)
		var result struct {
			Rows []struct{ ID, Action string } `json:"audit_logs"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || len(result.Rows) != 3 ||
			result.Rows[1].Action != action || result.Rows[1].ID == "" || strings.Contains(response.Body.String(), key) {
			t.Fatalf("unexpected audit list or unredacted data: count=%d err=%v", len(result.Rows), err)
		}
		return result.Rows[1].ID
	}
	// 取三条相邻记录的完整内容及摘要。拒绝响应之外，还要确认链的两端仍指向原记录。
	snapshot := func(t *testing.T) string {
		t.Helper()
		var value string
		var linked int
		err := owner.QueryRowContext(ctx, `WITH ordered AS (
  SELECT to_jsonb(a) AS fact, a.append_sequence, a.previous_hash, lag(a.record_hash) OVER (ORDER BY a.append_sequence) AS prior
  FROM public.audit_log a WHERE a.tenant_id=$1 AND a.request_id IN ($2,$3,$4)
)
SELECT jsonb_agg(fact ORDER BY append_sequence)::text, count(*) FILTER (WHERE previous_hash=prior)
FROM ordered`, tenant, ids[0], ids[1], ids[2]).Scan(&value, &linked)
		if err != nil || linked != 2 || !strings.Contains(value, key) {
			t.Fatalf("invalid original audit chain: adjacent links=%d err=%v", linked, err)
		}
		return value
	}
	t.Run("history is read only", func(t *testing.T) {
		middle := read(t)
		before := snapshot(t)
		for _, token := range []string{manager, auditor} {
			for _, path := range []string{list, list + "/" + middle} {
				for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
					req := httptest.NewRequest(method, path, strings.NewReader(`{"reason":"amended"}`))
					req.Header.Set("Authorization", "Bearer "+token)
					req.Header.Set("Content-Type", "application/json")
					rec := httptest.NewRecorder()
					router.ServeHTTP(rec, req)
					switch rec.Code {
					case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusForbidden:
					default:
						t.Fatalf("audit mutation %s %s returned %d", method, path, rec.Code)
					}
				}
			}
		}
		if read(t) != middle || snapshot(t) != before {
			t.Fatal("historical record or adjacent audit changed")
		}
	})

	t.Run("auditor export is redacted and logged", func(t *testing.T) {
		submit := "/api/v1/audit-log-exports?action=" + action
		headers := map[string]string{idempotency.Header: uuid.NewString()}
		e2eExpectStatus(t, router, http.MethodPost, submit, teacher, "", http.StatusForbidden, headers)
		response := e2eExpectStatus(t, router, http.MethodPost, submit, auditor, "", http.StatusAccepted, headers)
		var receipt exportjob.Receipt
		if err := json.Unmarshal(response.Body.Bytes(), &receipt); err != nil || receipt.ExportID == "" {
			t.Fatalf("missing audit receipt: %v", err)
		}
		handler := auditExportHandler{audits: store}
		processor, err := exportjob.NewProcessor(exportjob.NewPostgresStore(maintenance), objects, bucket, t.TempDir(), handler.render)
		if err != nil {
			t.Fatal(err)
		}
		if ran, err := processor.RunOnce(t.Context(), "audit-rls-export-test"); err != nil || !ran {
			t.Fatalf("process audit export: ran=%v err=%v", ran, err)
		}
		path := auditExportPrefix + receipt.ExportID + "/download"
		e2eExpectStatus(t, router, http.MethodGet, path, manager, "", http.StatusNotFound)
		file := e2eExpectStatus(t, router, http.MethodGet, path, auditor, "", http.StatusOK)
		digest := sha256.Sum256(file.Body.Bytes())
		if file.Header().Get("Content-Digest") != "sha-256=:"+base64.StdEncoding.EncodeToString(digest[:])+":" ||
			file.Header().Get("Cache-Control") != "private, no-store" || bytes.Contains(file.Body.Bytes(), []byte(key)) {
			t.Fatal("download is unredacted or has invalid digest or cache headers")
		}
		rows, err := csv.NewReader(bytes.NewReader(file.Body.Bytes())).ReadAll()
		if err != nil || len(rows) != 4 {
			t.Fatalf("unexpected audit CSV rows=%d err=%v", len(rows), err)
		}
		seen := map[string]bool{}
		for _, r := range rows[1:] {
			if len(r) != 14 || r[1] != tenant || r[2] != actorID || r[3] != action ||
				!strings.Contains(r[7], "[REDACTED]") || !strings.Contains(r[7], "visible") || r[13] == "" {
				t.Fatal("unexpected or unredacted CSV row")
			}
			seen[r[11]] = true
		}
		for _, id := range ids {
			if !seen[id] {
				t.Fatal("missing original audit in export")
			}
		}
		// 文件就绪与越权下载不能代替成功下载的操作人审计。
		var total, correct int
		err = owner.QueryRow(`SELECT count(*), count(*) FILTER (WHERE tenant_id=$2 AND actor_id=$3
 AND record_hash IS NOT NULL AND append_sequence IS NOT NULL AND target_type='audit_log')
FROM audit_log WHERE target_id=$1 AND action='audit.exported'`, receipt.ExportID, tenant, actorID).Scan(&total, &correct)
		if err != nil || total != 1 || correct != 1 {
			t.Fatalf("download audit total=%d correct=%d: %v", total, correct, err)
		}
	})
}
