package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"github.com/google/uuid"
)

func TestRotateModelKeysTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin, runtimeDSN := repairPostgresFixture(t, dsn)
	const oldKey = "synthetic-rotation-key-for-retiring-models"
	const newKey = "synthetic-rotation-key-for-active-models"
	const secret = "synthetic-api-key-for-managed-models"
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY_FILE", "")
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS_FILE", "")
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY", oldKey)
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_KEYS", "v2:"+newKey)
	t.Setenv("EDUGRADE_DATABASE_URL", runtimeDSN)
	legacy, err := modelgovernance.NewCredentialCipher(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	school, other := uuid.NewString(), uuid.NewString()
	for _, tenant := range []string{school, other} {
		execRepairTestSQL(t, admin, `INSERT INTO tenant(id,tenant_id,code,name,status)
VALUES($1,$1,$2,'Synthetic rotation tenant','active')`, tenant, tenant)
		for _, archived := range []bool{false, true} {
			id := uuid.NewString()
			ciphertext, nonce, err := legacy.Encrypt(secret, tenant, id)
			if err != nil {
				t.Fatal(err)
			}
			execRepairTestSQL(t, admin, `INSERT INTO managed_model_api_config(
  id,tenant_id,provider_key,display_name,adapter_type,base_url,model_name,model_version,
  credential_ciphertext,credential_nonce,deleted_at)
VALUES($1,$2,'custom','Synthetic model','openai_compatible','https://example.invalid/v1',
  'synthetic','v1',$3,$4,CASE WHEN $5 THEN now() END)`, id, tenant, ciphertext, nonce, archived)
		}
	}
	// 受限登录没有初始作用域。分批轮换必须处理本校归档行，再次执行时不应重复写入。
	check := func(tenant, mode string, want modelgovernance.ModelCredentialRotation) {
		t.Helper()
		args := []string{"--tenant-id", tenant, "--batch-size", "1"}
		if mode == "apply" {
			args = append(args, "--apply")
		}
		var output, help bytes.Buffer
		if err := rotateModelKeys(args, &output, &help); err != nil {
			t.Fatal(err)
		}
		var got struct {
			modelgovernance.ModelCredentialRotation
			Mode     string `json:"mode"`
			TenantID string `json:"tenant_id"`
		}
		if err := json.Unmarshal(output.Bytes(), &got); err != nil || got.Mode != mode || got.TenantID != tenant ||
			got.ModelCredentialRotation != want || help.Len() != 0 || strings.Contains(output.String(), secret) {
			t.Fatalf("unexpected rotation counts for %s: got %+v, want %+v", mode, got.ModelCredentialRotation, want)
		}
	}
	pending := modelgovernance.ModelCredentialRotation{Checked: 2, Pending: 2}
	check(school, "dry-run", pending)
	check(school, "apply", modelgovernance.ModelCredentialRotation{Checked: 2, Rotated: 2})
	check(school, "apply", modelgovernance.ModelCredentialRotation{})
	check(other, "dry-run", pending)
	t.Setenv("EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY", "")
	check(school, "dry-run", modelgovernance.ModelCredentialRotation{Checked: 2})
}
