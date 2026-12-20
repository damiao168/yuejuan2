package auth

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresProvisionLocalWorkerPreservesRoleAndRejectsRetiredSubjectiveWorker(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil || !regexp.MustCompile(`^edugrade_ci_shared_[a-f0-9]{32}_test$`).MatchString(config.Database) {
		t.Fatal("local Worker provisioning test requires the disposable CI database")
	}
	database := stdlib.OpenDB(*config)
	t.Cleanup(func() { _ = database.Close() })
	store := NewPostgresStore(database)
	retired := LocalWorkerInput{
		Username: "fixture_subjective_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		Password: "synthetic-worker-Password-123!", RoleCode: RoleSubjectiveGradingWorker,
	}
	if err := store.ProvisionLocalWorkers(t.Context(), []LocalWorkerInput{retired}); !errors.Is(err, ErrLocalWorkerProvision) {
		t.Fatalf("the retired provider must not provision new service accounts: %v", err)
	}
	var retiredCount int
	if err := database.QueryRowContext(t.Context(), `SELECT count(*) FROM app_user WHERE tenant_id=$1 AND username=$2`,
		PlatformTenantID, retired.Username).Scan(&retiredCount); err != nil || retiredCount != 0 {
		t.Fatalf("rejected retired account was persisted: count=%d err=%v", retiredCount, err)
	}
	worker := LocalWorkerInput{
		Username: "fixture_ocr_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		Password: retired.Password, RoleCode: RoleOCRWorker,
	}
	for range 2 {
		if err := store.ProvisionLocalWorkers(t.Context(), []LocalWorkerInput{worker}); err != nil {
			t.Fatal(err)
		}
	}
	var hasExpectedRole bool
	var roleCount int
	var hash string
	if err := database.QueryRowContext(t.Context(), `SELECT u.password_hash, count(*),
  bool_and(r.code=$3 AND r.scope_type='service' AND ur.data_scope->>'scope'='service')
 FROM app_user u JOIN user_role ur ON ur.tenant_id=u.tenant_id AND ur.user_id=u.id
 JOIN role r ON r.tenant_id=ur.tenant_id AND r.id=ur.role_id
 WHERE u.tenant_id=$1 AND u.username=$2 AND u.school_id IS NULL AND ur.deleted_at IS NULL
 GROUP BY u.id`, PlatformTenantID, worker.Username, worker.RoleCode).Scan(&hash, &roleCount, &hasExpectedRole); err != nil || roleCount != 1 || !hasExpectedRole || !CheckPassword(hash, worker.Password) {
		t.Fatalf("provisioned Worker must have one service identity and its original password (roles=%d, expected=%t, err=%v)", roleCount, hasExpectedRole, err)
	}
	worker.Password = "another-synthetic-Password-456!"
	if err := store.ProvisionLocalWorkers(t.Context(), []LocalWorkerInput{worker}); !errors.Is(err, ErrLocalWorkerProvision) {
		t.Fatalf("rerun with a different password must refuse ownership change: %v", err)
	}
}
