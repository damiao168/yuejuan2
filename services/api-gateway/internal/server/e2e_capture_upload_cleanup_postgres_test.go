package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/captureupload"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
)

type captureCleanupAborter func(context.Context, files.MultipartUploadRef) error

func (a captureCleanupAborter) AbortMultipart(ctx context.Context, ref files.MultipartUploadRef) error {
	return a(ctx, ref)
}

func TestPostgresCaptureUploadNativeMigrationRetainsLegacyChunks(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is not set")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrationsThrough(t, database, "000246_durable_export_job.sql")
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin", "grader"})
	fixture, assertMigratedSession := seedHistoricalMigrationExam(t, database)
	seedReviewRepairAnswers(t, database, fixture)
	ctx := t.Context()
	batch, err := capture.NewPostgresStore(database).CreateBatch(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID, capture.CreateBatchInput{
		Name: "before multipart rollout", SourceType: "desktop_sync", IdempotencyKey: "legacy-checkpoint-before-000247",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldID := uuid.NewString()
	partial := []byte("legacy checkpoint")
	tail := []byte(" after upgrade")
	complete := append(append([]byte(nil), partial...), tail...)
	hash := func(payload []byte) string { return fmt.Sprintf("%x", sha256.Sum256(payload)) }
	// 迁移前的会话来自旧数据库结构，写入在升级停机前已经确认的实际分块。
	bookmarkExec(t, database, `
INSERT INTO capture_upload_session (
  id, tenant_id, exam_id, capture_batch_id, idempotency_key, original_name, content_type, expected_sha256, total_size, chunk_size, confirmed_offset
) VALUES ($1,$2,$3,$4,'legacy-in-flight','legacy.pdf','application/pdf',$5,$6,$7,$8)
`, oldID, fixture.TenantID, fixture.ExamID, batch.ID, hash(complete), len(complete), captureupload.DefaultChunkSize, len(partial))
	bookmarkExec(t, database, `
INSERT INTO capture_upload_chunk (tenant_id,capture_upload_session_id,offset_bytes,size_bytes,chunk_sha256,payload)
VALUES ($1,$2,0,$3,$4,$5)
`, fixture.TenantID, oldID, len(partial), hash(partial), partial)

	e2eApplyPostgresMigrations(t, database)
	assertMigratedSession()
	runtimeDB := panelRoleRLSPostgresDB(t, database, dsn)
	store := captureupload.NewPostgresStore(runtimeDB)
	maintenance := captureupload.NewPostgresStore(maintenanceRLSFixturePool(t, database, dsn))
	maintenanceCtx := db.WithTenantMaintenance(ctx)
	tenantCtx := db.WithTenant(ctx, fixture.TenantID)
	saved, err := store.Get(tenantCtx, fixture.TenantID, oldID)
	if err != nil || saved.Multipart.Key != "" || saved.ChunkSize != captureupload.DefaultChunkSize ||
		saved.ConfirmedOffset != int64(len(partial)) {
		t.Fatalf("migration changed legacy checkpoint: %+v %v", saved, err)
	}
	saved, err = store.AppendChunk(tenantCtx, fixture.TenantID, oldID,
		captureupload.ChunkInput{Offset: int64(len(partial)), SHA256: hash(tail), Data: tail})
	if err != nil || saved.ConfirmedOffset != int64(len(complete)) {
		t.Fatalf("legacy upload cannot resume after upgrade: %+v %v", saved, err)
	}
	var reconstructed []byte
	if err := store.ReadChunks(tenantCtx, fixture.TenantID, oldID, func(chunk []byte) error {
		reconstructed = append(reconstructed, chunk...)
		return nil
	}); err != nil || hash(complete) != hash(reconstructed) {
		t.Fatalf("legacy bytes changed after upgrade: got %d bytes, error=%v", len(reconstructed), err)
	}
	// 使用同一池按 ID 查询，确保没有 SQL 租户条件时也看不到其他租户的检查点或分块。
	for _, scope := range []string{"", auth.PlatformTenantID, fixture.TenantID} {
		wantSessions, wantChunks := 0, 0
		if scope == fixture.TenantID {
			wantSessions, wantChunks = 1, 2
		}
		var sessions, chunks int
		err := runtimeDB.QueryRowContext(db.WithTenant(ctx, scope), `
SELECT (SELECT count(*) FROM capture_upload_session WHERE id=$1),
       (SELECT count(*) FROM capture_upload_chunk WHERE capture_upload_session_id=$1)`, oldID).Scan(&sessions, &chunks)
		if err != nil || sessions != wantSessions || chunks != wantChunks {
			t.Fatalf("scope %q sees %d uploads and %d chunks, want %d and %d: %v", scope, sessions, chunks, wantSessions, wantChunks, err)
		}
	}
	if removed, err := maintenance.CleanupLegacyUploads(maintenanceCtx, 10); err != nil || removed != 0 {
		t.Fatalf("cleaner touched a recent checkpoint: removed=%d error=%v", removed, err)
	}
	bookmarkExec(t, database, `UPDATE capture_upload_session SET updated_at=now()-interval '8 days' WHERE id=$1`, oldID)
	if removed, err := maintenance.CleanupLegacyUploads(maintenanceCtx, 10); err != nil || removed != 2 {
		t.Fatalf("cleaner did not remove both abandoned legacy chunks: removed=%d error=%v", removed, err)
	}
	saved, err = store.Get(tenantCtx, fixture.TenantID, oldID)
	if err != nil || saved.Status != "failed" || saved.ErrorCode != "upload_expired" || saved.ConfirmedOffset != int64(len(complete)) {
		t.Fatalf("cleanup changed the legacy session facts: %+v %v", saved, err)
	}
}

func TestPostgresCaptureNativeCleanupPreservesSessionFacts(t *testing.T) {
	database, _, _, fixture, _, _ := repairFixture(t)
	ctx := t.Context()
	store := captureupload.NewPostgresStore(database)
	// 回收使用生产的维护池，普通租户连接仅可读取本租户结果。
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	maintenance := captureupload.NewPostgresStore(maintenanceRLSFixturePool(t, database, dsn))
	maintenanceCtx := db.WithTenantMaintenance(ctx)
	tenantStore := captureupload.NewPostgresStore(panelRoleRLSPostgresDB(t, database, dsn))
	batch, err := capture.NewPostgresStore(database).CreateBatch(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID, capture.CreateBatchInput{
		Name: "abandoned native capture", SourceType: "desktop_sync", IdempotencyKey: "native-cleanup-fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	seed := func(id string) captureupload.Session {
		t.Helper()
		const partSize = 5 * 1024 * 1024
		upload, _, err := store.InitNative(ctx, fixture.TenantID, fixture.AdminID, captureupload.InitInput{
			SHA256: strings.Repeat("a", 64), Size: 1, MIME: "image/png", ExamID: fixture.ExamID, BatchID: batch.ID,
			IdempotencyKey: id, Filename: "fixture.png",
		}, partSize, files.MultipartUploadRef{Bucket: "fixture-capture-multipart", Key: "tenant/" + fixture.TenantID + "/files/" + id})
		if err != nil {
			t.Fatal(err)
		}
		upload, err = store.BindNativeUpload(ctx, fixture.TenantID, upload.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		part := files.MultipartPartReceipt{Number: 1, SizeBytes: 1, SHA256: strings.Repeat("b", 64)}
		if _, put, err := store.ReserveNativePart(ctx, fixture.TenantID, upload.ID, 0, part); err != nil || !put {
			t.Fatalf("reserve terminal part for %s: put=%v error=%v", id, put, err)
		}
		part.ETag = "verified-etag"
		upload, err = store.ConfirmNativePart(ctx, fixture.TenantID, upload.ID, 0, part)
		if err != nil {
			t.Fatal(err)
		}
		return upload
	}
	expired, busy, recent := seed("expired"), seed("busy"), seed("recent")
	for _, id := range []string{expired.ID, busy.ID} {
		bookmarkExec(t, database, `
UPDATE capture_upload_multipart SET created_at=now()-interval '8 days' WHERE capture_upload_session_id=$1::uuid
`, id)
	}
	active, owns, err := store.BeginComplete(ctx, fixture.TenantID, busy.ID)
	if err != nil || !owns || active.CompletionToken == "" {
		t.Fatalf("could not create current completing lease: owns=%v error=%v", owns, err)
	}

	// 模拟存储暂不可用，确认已过期会话先保留业务失败记录，下一批仍可重试物理清理。
	storageErr := errors.New("synthetic abort error")
	var aborted []string
	aborter := captureCleanupAborter(func(_ context.Context, ref files.MultipartUploadRef) error {
		aborted = append(aborted, ref.ID)
		if len(aborted) == 1 {
			return storageErr
		}
		return nil
	})
	if cleaned, err := maintenance.CleanupNativeUploads(maintenanceCtx, aborter, 5); cleaned != 0 || !errors.Is(err, storageErr) {
		t.Fatalf("first cleanup result: cleaned=%d err=%v", cleaned, err)
	}
	if saved, err := tenantStore.Get(db.WithTenant(ctx, fixture.TenantID), fixture.TenantID, expired.ID); err != nil || saved.Status != "failed" || saved.ErrorCode != "multipart_expired" || saved.ConfirmedOffset != 1 {
		t.Fatalf("expiry must preserve the session fact: %+v %v", saved, err)
	}
	if cleaned, err := maintenance.CleanupNativeUploads(maintenanceCtx, aborter, 5); cleaned != 0 || err != nil || len(aborted) != 1 {
		t.Fatalf("immediate cleanup retried or touched a live lease: cleaned=%d calls=%v err=%v", cleaned, aborted, err)
	}
	bookmarkExec(t, database, `
UPDATE capture_upload_multipart SET cleanup_retry_after=now()-interval '1 second' WHERE capture_upload_session_id=$1::uuid
`, expired.ID)
	if cleaned, err := maintenance.CleanupNativeUploads(maintenanceCtx, aborter, 5); cleaned != 1 || err != nil || strings.Join(aborted, ",") != "expired,expired" {
		t.Fatalf("cleanup did not retry only the abandoned object: cleaned=%d calls=%v err=%v", cleaned, aborted, err)
	}
	for _, marked := range []struct {
		id      string
		parts   int
		retired bool
	}{{expired.ID, 0, true}, {busy.ID, 1, false}, {recent.ID, 1, false}} {
		var count int
		var retired bool
		if err := database.QueryRow(`
SELECT m.retired_at IS NOT NULL,
    (SELECT count(*) FROM capture_upload_part p WHERE p.tenant_id=m.tenant_id AND p.capture_upload_session_id=m.capture_upload_session_id)
FROM capture_upload_multipart m WHERE m.capture_upload_session_id=$1::uuid
`, marked.id).Scan(&retired, &count); err != nil || count != marked.parts || retired != marked.retired {
			t.Fatalf("unexpected residual part state for %s: retired=%v parts=%d error=%v", marked.id, retired, count, err)
		}
	}

	// 使用真实运行角色核对新表的租户边界，测试数据库管理员自身会绕过 RLS。
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE edugrade_tenant_runtime"); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []struct {
		id   string
		want int
	}{{uuid.NewString(), 0}, {fixture.TenantID, 2}} {
		if _, err := tx.ExecContext(ctx, "SELECT set_config('edugrade.tenant_id',$1,true)", scope.id); err != nil {
			t.Fatal(err)
		}
		var parts int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM capture_upload_part").Scan(&parts); err != nil || parts != scope.want {
			t.Fatalf("expected %d visible receipts under tenant scope: got %d error=%v", scope.want, parts, err)
		}
	}
}
