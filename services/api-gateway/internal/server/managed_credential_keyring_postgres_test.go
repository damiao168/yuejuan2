package server

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/modelgovernance"
	"github.com/google/uuid"
)

func TestPostgresModelCredentialKeyRingRotation(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrationsThrough(t, database, "000240_review_draft_tenant_rls.sql")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var tenantID, actorID string
	if err := database.QueryRowContext(ctx, `SELECT t.id::text,u.id::text FROM tenant t
JOIN app_user u ON u.tenant_id=t.id AND u.username='tenant_admin' WHERE t.code='demo'`).Scan(&tenantID, &actorID); err != nil {
		t.Fatal(err)
	}
	const oldKey = "synthetic-old-model-credential-key-32-chars"
	const newKey = "synthetic-new-model-credential-key-32-chars"
	const apiKey = "synthetic-api-key-for-rotation"
	legacy, err := modelgovernance.NewCredentialCipher(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	activeID, archivedID := uuid.NewString(), uuid.NewString()
	// 两条密文在新增列之前写入。轮换也要覆盖归档行，才能完整退役旧密钥。
	for _, id := range []string{activeID, archivedID} {
		ciphertext, nonce, err := legacy.Encrypt(apiKey, tenantID, id)
		if err != nil {
			t.Fatal(err)
		}
		_, err = database.ExecContext(ctx, `INSERT INTO managed_model_api_config
(id,tenant_id,provider_key,display_name,adapter_type,base_url,model_name,model_version,credential_ciphertext,credential_nonce)
VALUES($1,$2,'synthetic','Key ring fixture','openai_compatible','https://example.invalid/v1',$1::uuid::text,'v1',$3,$4)`, id, tenantID, ciphertext, nonce)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.ExecContext(ctx, `UPDATE managed_model_api_config SET deleted_at=now(),deleted_by=$2 WHERE id=$1`, archivedID, actorID); err != nil {
		t.Fatal(err)
	}
	e2eApplyPostgresMigrations(t, database)
	newOnly, err := modelgovernance.NewConfiguredCredentialCipher(config.ModelSecretConfig{CredentialKeys: "v2:" + newKey})
	if err != nil {
		t.Fatal(err)
	}
	newStore := modelgovernance.NewPostgresStore(database, newOnly)
	if _, err := newStore.GetManagedAPIConnection(ctx, tenantID, activeID); !errors.Is(err, modelgovernance.ErrManagedConfigUnavailable) {
		t.Fatalf("old credential readable without its key: %v", err)
	}
	ring, err := modelgovernance.NewConfiguredCredentialCipher(config.ModelSecretConfig{CredentialKeys: "v2:" + newKey + ",legacy-v1:" + oldKey})
	if err != nil {
		t.Fatal(err)
	}
	store := modelgovernance.NewPostgresStore(database, ring)
	conn, err := store.GetManagedAPIConnection(ctx, tenantID, activeID)
	if err != nil || conn.APIKey != apiKey {
		t.Fatalf("historical model missing after applying key ring migration: %v", err)
	}
	metadata := modelgovernance.ManagedAPIConfigUpdateInput{
		DisplayName: "Updated model name", AdapterType: conn.Config.AdapterType, BaseURL: conn.Config.BaseURL,
		ModelName: conn.Config.ModelName, ModelVersion: conn.Config.ModelVersion, Region: conn.Config.Region, Status: conn.Config.Status,
	}
	updated, err := store.UpdateManagedAPIConfig(ctx, tenantID, activeID, metadata)
	if err != nil {
		t.Fatal(err)
	}
	item, err := store.CreateManagedAPIConfig(ctx, tenantID, actorID, modelgovernance.ManagedAPIConfigInput{
		ProviderKey: "synthetic", DisplayName: "New key model", AdapterType: "openai_compatible", BaseURL: "https://example.invalid/v1",
		ModelName: "new-model", ModelVersion: "v1", Status: "active", APIKey: apiKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	if conn, err := newStore.GetManagedAPIConnection(ctx, tenantID, item.ID); err != nil || conn.APIKey != apiKey {
		t.Fatalf("new model not encrypted with active key: %v", err)
	}
	if result, err := store.RotateModelCredentialKeys(ctx, tenantID, 1, false); err != nil || result.Checked != 3 || result.Pending != 2 || result.Rotated != 0 {
		t.Fatalf("dry-run did not report both historical credentials: %+v %v", result, err)
	}
	if _, err := newStore.GetManagedAPIConnection(ctx, tenantID, activeID); !errors.Is(err, modelgovernance.ErrManagedConfigUnavailable) {
		t.Fatalf("dry-run modified ciphertext: %v", err)
	}
	if result, err := store.RotateModelCredentialKeys(ctx, tenantID, 1, true); err != nil || result.Rotated != 2 {
		t.Fatalf("online batches did not rotate both historical credentials: %+v %v", result, err)
	}
	if conn, err := newStore.GetManagedAPIConnection(ctx, tenantID, activeID); err != nil || conn.APIKey != apiKey || !conn.Config.UpdatedAt.Equal(updated.UpdatedAt) {
		t.Fatalf("retirement lost credential or changed model version: %v", err)
	}
	if result, err := newStore.RotateModelCredentialKeys(ctx, tenantID, 1, false); err != nil || result.Checked != 3 || result.Pending != 0 {
		t.Fatalf("new-only read check failed after retiring old key: %+v %v", result, err)
	}
	if result, err := store.RotateModelCredentialKeys(ctx, tenantID, 1, true); err != nil || result.Rotated != 0 {
		t.Fatalf("repeat rotation modified active credentials: %+v %v", result, err)
	}
	t.Run("concurrent replacement wins", func(t *testing.T) {
		assertModelCredentialRotationPreservesConcurrentUpdate(t, database, tenantID, actorID, legacy, ring)
	})
}

func assertModelCredentialRotationPreservesConcurrentUpdate(t *testing.T, database *sql.DB, tenantID, actorID string, legacy, ring *modelgovernance.CredentialCipher) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	item, err := modelgovernance.NewPostgresStore(database, legacy).CreateManagedAPIConfig(ctx, tenantID, actorID, modelgovernance.ManagedAPIConfigInput{
		ProviderKey: "synthetic", DisplayName: "Concurrent model update", AdapterType: "openai_compatible", BaseURL: "https://example.invalid/v1",
		ModelName: "concurrent-model", ModelVersion: "v1", Status: "active", APIKey: "synthetic-original-api-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	const replacement = "synthetic-replacement-api-key"
	ciphertext, nonce, err := ring.Encrypt(replacement, tenantID, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// 新凭据尚未提交时，轮换会看到旧 ID 并等待行锁。提交后 PostgreSQL 重新检查筛选条件。
	if _, err = tx.ExecContext(ctx, `UPDATE managed_model_api_config SET encryption_key_id='v2',credential_ciphertext=$2,credential_nonce=$3 WHERE id=$1`, item.ID, ciphertext, nonce); err != nil {
		t.Fatal(err)
	}
	store := modelgovernance.NewPostgresStore(database, ring)
	finished := make(chan error, 1)
	go func() {
		result, err := store.RotateModelCredentialKeys(ctx, tenantID, 1, true)
		if err == nil && result.Rotated != 0 {
			err = errors.New("rotation rewrote concurrently replaced credential")
		}
		finished <- err
	}()
	clock := time.NewTicker(15 * time.Millisecond)
	defer clock.Stop()
	for {
		var lockWait bool
		if err := database.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE 'SELECT id::text,encryption_key_id,credential_ciphertext,credential_nonce%')`).Scan(&lockWait); err != nil {
			t.Fatal(err)
		}
		if lockWait {
			break
		}
		select {
		case err := <-finished:
			t.Fatalf("rotation returned before taking the row lock: %v", err)
		case <-ctx.Done():
			t.Fatal("rotation did not wait for concurrent credential update")
		case <-clock.C:
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetManagedAPIConnection(ctx, tenantID, item.ID); err != nil || got.APIKey != replacement {
		t.Fatalf("concurrent credential was overwritten: %v", err)
	}
}
