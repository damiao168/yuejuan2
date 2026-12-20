package files_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresCaptureUploadAssetTransitionFencesStaleLease(t *testing.T) {
	dsn := os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL test DSN required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	defer admin.Close()
	schema := "capture_asset_lease_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg.RuntimeParams["search_path"] = schema + ",public"
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for _, table := range []string{"file_asset", "capture_upload_session"} {
		if _, err := db.ExecContext(ctx, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}

	const size = 20
	const contentType = "image/png"
	tenant, exam, batch, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	upload, oldToken, newToken := uuid.NewString(), uuid.NewString(), uuid.NewString()
	digest := strings.Repeat("a", 64)
	if _, err := db.ExecContext(ctx, `
INSERT INTO capture_upload_session (id, tenant_id, exam_id, capture_batch_id, idempotency_key,
 original_name, content_type, expected_sha256, total_size, chunk_size, confirmed_offset, status,
 completion_token, completion_lease_until)
VALUES ($1,$2,$3,$4,'synthetic-upload','scan.png',$5,$6,$7,$7,$7,'finalizing',$8,clock_timestamp()+interval '3 minutes')`,
		upload, tenant, exam, batch, contentType, digest, size, oldToken); err != nil {
		t.Fatal(err)
	}
	assetID, otherAssetID := uuid.NewString(), uuid.NewString()
	for id, owner := range map[string]string{assetID: batch, otherAssetID: uuid.NewString()} {
		if _, err := db.ExecContext(ctx, `
INSERT INTO file_asset (id, tenant_id, exam_id, owner_type, owner_id, original_name, content_type,
 size_bytes, hash_sha256, storage_bucket, storage_key, visibility, uploaded_by, lifecycle_status)
VALUES ($1,$2,$3,'capture_batch',$4,'scan.png',$5,$6,$7,'test-files',$8,'private',$9,'pending_upload')`,
			id, tenant, exam, owner, contentType, size, digest, "synthetic/"+id, actor); err != nil {
			t.Fatal(err)
		}
	}
	store := files.NewPostgresStore(db)
	requireLeaseConflict := func(err error) {
		t.Helper()
		if !errors.Is(err, files.ErrCaptureUploadLeaseConflict) {
			t.Fatalf("expected capture upload lease conflict, got %v", err)
		}
	}

	// 在预检查后暂停旧请求。接管事务先持有会话锁，提交后才让新令牌可见。
	var precheckedToken string
	if err := db.QueryRowContext(ctx, `SELECT completion_token::text FROM capture_upload_session WHERE id=$1`, upload).Scan(&precheckedToken); err != nil || precheckedToken != oldToken {
		t.Fatalf("preflight token=%s error=%v", precheckedToken, err)
	}
	takeover, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer takeover.Rollback()
	if _, err := takeover.ExecContext(ctx, `UPDATE capture_upload_session
SET completion_token=$2, completion_lease_until=clock_timestamp()+interval '3 minutes' WHERE id=$1`, upload, newToken); err != nil {
		t.Fatal(err)
	}
	busy, stop := context.WithTimeout(ctx, time.Second)
	_, err = store.ActivateCaptureUpload(busy, tenant, assetID, 1, upload, oldToken)
	stop()
	requireLeaseConflict(err)
	if err := takeover.Commit(); err != nil {
		t.Fatal(err)
	}
	_, err = store.ActivateCaptureUpload(ctx, tenant, assetID, 1, upload, oldToken)
	requireLeaseConflict(err)
	_, err = store.MarkCaptureUploadFailed(ctx, tenant, assetID, 1, upload, oldToken, "old failure")
	requireLeaseConflict(err)
	_, err = store.ActivateCaptureUpload(ctx, tenant, otherAssetID, 1, upload, newToken)
	requireLeaseConflict(err)

	// 其他文件操作可能先锁对象键。完成请求须在取得会话和资产行锁之前返回冲突。
	objectOwner, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer objectOwner.Rollback()
	if _, err := objectOwner.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,81701))`, "test-files:synthetic/"+assetID); err != nil {
		t.Fatal(err)
	}
	busy, stop = context.WithTimeout(ctx, time.Second)
	_, err = store.ActivateCaptureUpload(busy, tenant, assetID, 1, upload, newToken)
	stop()
	requireLeaseConflict(err)
	if err := objectOwner.Commit(); err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(ctx, `UPDATE capture_upload_session SET completion_lease_until=clock_timestamp() WHERE id=$1`, upload); err != nil {
		t.Fatal(err)
	}
	_, err = store.ActivateCaptureUpload(ctx, tenant, assetID, 1, upload, newToken)
	requireLeaseConflict(err)
	if _, err := db.ExecContext(ctx, `UPDATE capture_upload_session SET completion_lease_until=clock_timestamp()+interval '3 minutes' WHERE id=$1`, upload); err != nil {
		t.Fatal(err)
	}
	failed, err := store.MarkCaptureUploadFailed(ctx, tenant, assetID, 1, upload, newToken, "new failure")
	if err != nil || failed.Lifecycle != files.LifecycleUploadFailed || failed.Revision != 2 || failed.LastError != "new failure" {
		t.Fatalf("replacement lease could not update original pending revision: %+v error=%v", failed, err)
	}
	active, err := store.ActivateCaptureUpload(ctx, tenant, assetID, failed.Revision, upload, newToken)
	if err != nil || active.ID != assetID || active.Lifecycle != files.LifecycleActive || active.Revision != 3 || active.LastError != "" {
		t.Fatalf("replacement lease could not activate retained asset: %+v error=%v", active, err)
	}
}
