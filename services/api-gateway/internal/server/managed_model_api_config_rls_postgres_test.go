package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/logger"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"edugrade-enterprise/services/api-gateway/internal/platformschools"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

const managedRLSMasterKey = "synthetic-model-rls-test-key-at-least-32-characters"
const managedRLSRequestedSchool = "AbCde307-89ef-4cf2-8a80-24aeb43C0371"

func TestManagedModelAPIConfigTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	primary := panelRoleRLSPostgresDB(t, admin, dsn)
	maintenance := maintenanceRLSFixturePool(t, admin, dsn)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var actor string
	if err := admin.QueryRowContext(ctx, `SELECT id::text FROM app_user
WHERE tenant_id=$1 AND username='platform_admin' AND deleted_at IS NULL`, auth.PlatformTenantID).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	school, other := strings.ToLower(managedRLSRequestedSchool), uuid.NewString()
	for _, tenant := range []string{school, other} {
		if _, err := admin.ExecContext(ctx, `INSERT INTO tenant(id,tenant_id,code,name,status)
VALUES($1,$1,$2,'Synthetic school','active')`, tenant, tenant); err != nil {
			t.Fatal(err)
		}
		if _, err := admin.ExecContext(ctx, `INSERT INTO school(id,tenant_id,code,name,status)
VALUES($1,$2,$3,'Synthetic school','active')`, uuid.NewString(), tenant, tenant); err != nil {
			t.Fatal(err)
		}
	}
	cipher, err := modelgovernance.NewCredentialCipher(managedRLSMasterKey)
	if err != nil {
		t.Fatal(err)
	}
	store := modelgovernance.NewPostgresStore(primary, cipher)
	platform := auth.WithUser(ctx, auth.User{ID: actor, TenantID: auth.PlatformTenantID, Roles: []string{"platform_admin"}, Permissions: []string{"model:read", "model:managed_api:manage"}})
	defaultID := assertManagedRLSHandlers(t, platform, primary, store, cipher, school, actor)

	// 即使传入有效学校 ID，通用存储也不能代替调用方切换数据库身份。
	for _, untrusted := range []context.Context{ctx, platform, db.WithTenant(ctx, other)} {
		if configs, err := store.ListManagedAPIConfigs(untrusted, school); err != nil || len(configs) != 0 {
			t.Fatalf("unexpected school configuration visibility: count=%d err=%v", len(configs), err)
		}
	}
	if _, err := store.ListManagedAPIConfigs(db.WithTenantMaintenance(ctx), school); err == nil || !strings.Contains(err.Error(), "maintenance pool") {
		t.Fatalf("business pool accepted maintenance: %v", err)
	}
	input := modelgovernance.ManagedAPIConfigInput{
		ProviderKey: "custom", DisplayName: "Synthetic panel model", AdapterType: "openai_compatible",
		BaseURL: "https://example.invalid/v1", ModelName: "panel", ModelVersion: "v1", Region: "global", Status: "active",
		APIKey: "synthetic-model-for-rls-panel-only",
	}
	_, err = store.CreateManagedAPIConfig(db.WithTenant(ctx, school), other, actor, input)
	var denied *pgconn.PgError
	if !errors.As(err, &denied) || denied.Code != "42501" || !strings.Contains(denied.Message, "row-level security") {
		t.Fatalf("cross-tenant insert should reach the configuration write policy: %v", err)
	}
	otherCtx := db.WithTenant(ctx, other)
	model, err := store.CreateManagedAPIConfig(otherCtx, other, actor, input)
	if err != nil {
		t.Fatal(err)
	}
	assertManagedRLSPreflight(t, ctx, primary, maintenance, school, defaultID, other, model.ID, actor)
}

// 只替换外部供应商。配置、探测证据、汇总和凭据解密仍经过真实的受限连接。
type managedRLSProber struct {
	t              *testing.T
	school, secret string
}

func (p *managedRLSProber) Probe(ctx context.Context, c modelgovernance.ManagedAPIConnection) modelgovernance.ManagedAPIProbeResult {
	p.t.Fatal("unexpected structured probe")
	return modelgovernance.ManagedAPIProbeResult{}
}

func (p *managedRLSProber) ProbeQuick(ctx context.Context, c modelgovernance.ManagedAPIConnection) modelgovernance.ManagedAPIProbeResult {
	if tenant, _ := db.TenantFromContext(ctx); tenant != p.school || c.Config.TenantID != p.school || c.APIKey != p.secret {
		p.t.Fatal("probe used a different school or credential")
	}
	return modelgovernance.ManagedAPIProbeResult{OK: true, ProbeMode: "quick"}
}

func (p *managedRLSProber) ProbeText(ctx context.Context, c modelgovernance.ManagedAPIConnection) modelgovernance.ManagedAPIProbeResult {
	p.ProbeQuick(ctx, c)
	return modelgovernance.ManagedAPIProbeResult{OK: true, ProbeMode: "text", GeneratedRequest: true,
		Usage:     modelgovernance.ManagedAPIProbeUsage{InputTokens: 3, OutputTokens: 2, TotalTokens: 5},
		TextCheck: modelgovernance.ManagedAPICheckResult{OK: true, Message: "text-" + c.Config.ModelName}}
}

func (p *managedRLSProber) ListModels(ctx context.Context, c modelgovernance.ManagedAPIConnection) (modelgovernance.ManagedAPIModelListResult, modelgovernance.ManagedAPIProbeResult) {
	return modelgovernance.ManagedAPIModelListResult{Models: []string{"deepseek-v4-flash"}}, p.ProbeQuick(ctx, c)
}

type managedRLSAudit struct {
	t             *testing.T
	actor, school string
	count         int
}

func (a *managedRLSAudit) Audit(ctx context.Context, event auth.AuditEvent) error {
	if scope, _ := db.TenantFromContext(ctx); scope != auth.PlatformTenantID || event.TenantID != auth.PlatformTenantID ||
		event.ActorID != a.actor || event.AfterValue["tenant_id"] != a.school ||
		event.RequestID == "" || event.RequestID != logger.RequestID(ctx) {
		a.t.Fatal("managed configuration audit lost the platform actor or target school")
	}
	a.count++
	return nil
}

func assertManagedRLSHandlers(t *testing.T, platform context.Context, primary *sql.DB, store *modelgovernance.PostgresStore, cipher *modelgovernance.CredentialCipher, school, actor string) string {
	t.Helper()
	const secret = "synthetic-managed-model-school-key"
	const replacement = "synthetic-replacement-school-key"
	probe := &managedRLSProber{t: t, school: school, secret: secret}
	audit := &managedRLSAudit{t: t, school: school, actor: actor}
	handler := modelgovernance.NewHandler(store, audit, nil).WithManagedAPIProber(probe)
	schools := platformschools.NewService(platformschools.NewPostgresStore(primary))
	schoolCtx := db.WithTenant(platform, school)
	var requestIDs []string
	type response struct {
		Config  modelgovernance.ManagedAPIConfig   `json:"config"`
		Configs []modelgovernance.ManagedAPIConfig `json:"configs"`
		Models  []string                           `json:"models"`
	}
	request := func(run http.HandlerFunc, method, id string, input any, status int) response {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		requestID := uuid.NewString()
		requestIDs = append(requestIDs, requestID)
		req := httptest.NewRequest(method, "/managed?tenant_id="+managedRLSRequestedSchool+"&mode=text", bytes.NewReader(body)).
			WithContext(logger.WithRequestID(platform, requestID))
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		run(rec, req)
		if rec.Code != status || strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), replacement) {
			t.Fatalf("unexpected managed model response or credential disclosure: status=%d want=%d", rec.Code, status)
		}
		var result response
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	source := request(handler.CreateManagedAPIConfig, http.MethodPost, "", modelgovernance.ManagedAPIConfigInput{
		TenantID: strings.ToUpper(school), ProviderKey: "deepseek", DisplayName: "Synthetic school model", AdapterType: "openai_compatible",
		BaseURL: "https://api.deepseek.com", ModelName: "deepseek-v4-pro", ModelVersion: "v1", Region: "global", Status: "active", APIKey: secret,
	}, http.StatusCreated).Config
	reuse := modelgovernance.AutoManagedAPIConfigInput{TenantID: managedRLSRequestedSchool, CredentialSourceID: source.ID, Provider: "deepseek", ModelName: "deepseek-v4-flash"}
	request(handler.ValidateManagedAPIConfig, http.MethodPost, "", reuse, http.StatusOK)
	if found := request(handler.ListAvailableManagedAPIModels, http.MethodPost, "", reuse, http.StatusOK); len(found.Models) != 1 || found.Models[0] != reuse.ModelName {
		t.Fatal("school model discovery did not reuse the credential")
	}
	next := request(handler.AutoCreateManagedAPIConfig, http.MethodPost, "", reuse, http.StatusCreated).Config
	if listed := request(handler.ListManagedAPIConfigs, http.MethodGet, "", nil, http.StatusOK); len(listed.Configs) != 2 || source.ID == next.ID {
		t.Fatal("platform failed to list both school models")
	}

	// 新建凭据应能用数据库返回的小写 UUID 读取。再模拟旧版本用请求原文作为认证数据的密文，
	// 后续探测和换密须能在同一学校内读取旧值，换密后后台任务应能直接使用小写 UUID。
	if conn, err := store.GetManagedAPIConnection(schoolCtx, school, next.ID); err != nil || conn.APIKey != secret {
		t.Fatalf("new credential did not use the canonical school ID: %v", err)
	}
	ciphertext, nonce, err := cipher.Encrypt(secret, managedRLSRequestedSchool, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := primary.ExecContext(schoolCtx, `UPDATE managed_model_api_config SET credential_ciphertext=$2,credential_nonce=$3 WHERE id=$1`, next.ID, ciphertext, nonce); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetManagedAPIConnection(schoolCtx, school, next.ID); !errors.Is(err, modelgovernance.ErrManagedConfigUnavailable) {
		t.Fatalf("legacy credential must require the original school spelling before rotation: %v", err)
	}

	// 快速检查只能保存备用模型。两次切换默认项后，列表和单校详情都应显示新模型自己的文本证据。
	for _, item := range []modelgovernance.ManagedAPIConfig{source, next} {
		tested := request(handler.ProbeManagedAPIConfig, http.MethodPost, item.ID, nil, http.StatusOK).Config
		if tested.LastTextStatus != "success" || tested.LastTextTestedAt == nil {
			t.Fatal("text evidence not recorded")
		}
		item = request(handler.UpdateManagedAPIConfig, http.MethodPatch, item.ID, modelgovernance.ManagedAPIConfigUpdateInput{
			DisplayName: item.DisplayName, AdapterType: item.AdapterType, BaseURL: item.BaseURL, ModelName: item.ModelName,
			ModelVersion: item.ModelVersion, Region: item.Region, Status: item.Status, IsDefault: true, ClientExpectedUpdatedAt: tested.UpdatedAt.Format(time.RFC3339Nano),
		}, http.StatusOK).Config
		if !item.IsDefault {
			t.Fatal("default configuration not updated")
		}
		list, err := schools.List(platform, platformschools.ListFilter{Query: school, ModelHealth: platformschools.ModelHealthy})
		if err != nil || len(list.Schools) != 1 || list.Schools[0].TenantID != school {
			t.Fatalf("healthy school filter failed: %v", err)
		}
		detail, err := schools.ModelHealth(platform, school)
		if err != nil {
			t.Fatal(err)
		}
		for _, health := range []platformschools.ModelHealth{list.Schools[0].ModelHealth, detail.DefaultModel} {
			if health.ConfigID != item.ID || health.TextStatus != "success" || health.TextMessage != "text-"+item.ModelName ||
				health.LastTextTestedAt == nil || !health.LastTextTestedAt.Equal(*tested.LastTextTestedAt) {
				t.Fatal("school text evidence followed the wrong configuration")
			}
		}
		next = item
	}
	probe.secret = replacement
	rotated := request(handler.UpdateManagedAPIConfig, http.MethodPatch, next.ID, modelgovernance.ManagedAPIConfigUpdateInput{
		CredentialOnly: true, APIKey: replacement, ClientExpectedUpdatedAt: next.UpdatedAt.Format(time.RFC3339Nano),
	}, http.StatusOK).Config
	conn, err := store.GetManagedAPIConnection(schoolCtx, school, next.ID)
	if err != nil || conn.APIKey != replacement || !rotated.IsDefault || audit.count != 7 {
		t.Fatalf("school credential rotation or platform attribution failed: audit=%d err=%v", audit.count, err)
	}
	// 两次手动文本探测和一次默认模型换密会生成用量。快速检查不写账本，平台只保留审计。
	var total, manual, update, matched int
	if err := primary.QueryRowContext(schoolCtx, `SELECT count(*),
  count(*) FILTER (WHERE metadata->>'operation'='manual'),
  count(*) FILTER (WHERE metadata->>'operation'='update'),
  count(*) FILTER (WHERE school_id IS NOT NULL AND status='succeeded' AND request_count=1 AND total_tokens=5
    AND request_id=ANY($2::text[]) AND metadata->>'http_request_id'=request_id)
FROM model_usage_event WHERE tenant_id=$1 AND feature='model_probe'`, school, requestIDs).Scan(&total, &manual, &update, &matched); err != nil {
		t.Fatal(err)
	}
	if total != 3 || manual != 2 || update != 1 || matched != 3 {
		t.Fatalf("school probe usage: total=%d manual=%d update=%d matched=%d", total, manual, update, matched)
	}
	var platformUsage int
	if err := primary.QueryRowContext(platform, `SELECT count(*) FROM model_usage_event WHERE feature='model_probe' AND request_id=ANY($1::text[])`, requestIDs).Scan(&platformUsage); err != nil || platformUsage != 0 {
		t.Fatalf("unexpected platform probe usage: count=%d err=%v", platformUsage, err)
	}
	return next.ID
}

func assertManagedRLSPreflight(t *testing.T, ctx context.Context, primary, maintenance *sql.DB, school, defaultID, other, modelID, actor string) {
	t.Helper()
	gateway := &Infrastructure{DB: primary}
	gateway.Config.Postgres.TenantRLSEnabled = true
	gateway.Config.ModelSecrets.MasterKey = managedRLSMasterKey
	gateway.Config.Service.Environment = "production"
	gateway.Config.AIService.Enabled = true
	if _, err := NewPostgresApplicationStores(gateway); err == nil || !strings.Contains(err.Error(), "maintenance database") {
		t.Fatalf("production must fail without a maintenance pool: %v", err)
	}
	gateway.MaintenanceDB = maintenance
	worker := gateway.forMaintenance()
	stores, err := NewPostgresApplicationStores(gateway)
	if err != nil {
		t.Fatalf("healthy default model blocked startup: %v", err)
	}
	requestStore := stores.AIGovernance.ModelGovernance.(*modelgovernance.PostgresStore)
	if _, err := requestStore.ListManagedAPIConfigs(db.WithTenantMaintenance(ctx), school); err == nil || !strings.Contains(err.Error(), "maintenance pool") {
		t.Fatalf("request store acquired maintenance privileges: %v", err)
	}
	assertBlocked := func(want string) {
		t.Helper()
		for role, infra := range map[string]*Infrastructure{"gateway": gateway, "worker": worker} {
			_, err := NewPostgresApplicationStores(infra)
			if !errors.Is(err, modelgovernance.ErrProductionUnsafe) || !strings.Contains(err.Error(), want) {
				t.Fatalf("%s missed unsafe model %s: %v", role, want, err)
			}
		}
	}
	// 默认模型只有文本证据；另一学校的备用模型只有绑定后才进入全局检查。
	setText := func(status string) {
		t.Helper()
		result, err := primary.ExecContext(db.WithTenant(ctx, school), `UPDATE managed_model_api_config SET last_text_status=$2 WHERE id=$1 AND is_default`, defaultID, status)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("could not set default text evidence: %v", err)
		}
	}
	setText("failed")
	assertBlocked(defaultID)
	setText("success")
	otherCtx := db.WithTenant(ctx, other)
	if _, err := primary.ExecContext(otherCtx, `INSERT INTO model_role_binding(
  tenant_id,education_stage,subject_code,agent_role,managed_model_api_config_id,prompt_version,strength_rank,status,created_by)
VALUES($1,'senior','mathematics','primary_a',$2,'synthetic-v1',1,'active',$3)`, other, modelID, actor); err != nil {
		t.Fatal(err)
	}
	assertBlocked(modelID)
	if _, err := primary.ExecContext(otherCtx, `UPDATE managed_model_api_config
SET last_capability_status='success',last_capability_probe_version=$2 WHERE id=$1`, modelID, modelgovernance.ManagedCapabilityProbeVersion); err != nil {
		t.Fatal(err)
	}
	for _, infra := range []*Infrastructure{gateway, worker} {
		if _, err := NewPostgresApplicationStores(infra); err != nil {
			t.Fatalf("valid school models blocked startup: %v", err)
		}
	}
}
