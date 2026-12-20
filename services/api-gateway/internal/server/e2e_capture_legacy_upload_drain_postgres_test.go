package server

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/captureupload"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresCaptureLegacyUploadDrainChecksEveryRemainingDependency(t *testing.T) {
	database, _, _, fixture, _, _ := repairFixture(t)
	ctx := t.Context()
	store := captureupload.NewPostgresStore(database)
	batch, err := capture.NewPostgresStore(database).CreateBatch(ctx, fixture.TenantID, fixture.ExamID, fixture.AdminID, capture.CreateBatchInput{
		Name: "legacy upload drain", SourceType: "desktop_sync", IdempotencyKey: "legacy-drain-fixture",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 用不能绕过 RLS 的运行角色检查，并给连接预设无作用域，验证维护事务能识别 MinIO 登记。
	runtimeConfig, err := pgx.ParseConfig(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRowContext(ctx, `SELECT current_database()`).Scan(&runtimeConfig.Database); err != nil {
		t.Fatal(err)
	}
	runtimeConfig.RuntimeParams["role"] = "edugrade_tenant_runtime"
	runtimeConfig.RuntimeParams["edugrade.tenant_id"] = "unscoped"
	runtimeDB := stdlib.OpenDB(*runtimeConfig)
	defer runtimeDB.Close()
	runtimeDB.SetMaxOpenConns(1)
	runtimeStore := captureupload.NewPostgresStore(runtimeDB)
	assertStatus := func(want captureupload.LegacyUploadDrainStatus) {
		t.Helper()
		got, err := runtimeStore.LegacyUploadDrainStatus(ctx)
		if err != nil || got != want {
			t.Fatalf("capture upload drain status = %+v, want %+v, error %v", got, want, err)
		}
	}
	payload := []byte("legacy test chunk")
	input := captureupload.InitInput{
		BatchID: batch.ID, ExamID: fixture.ExamID, Filename: "fixture.png", MIME: "image/png",
		SHA256: fmt.Sprintf("%x", sha256.Sum256(payload)), Size: int64(len(payload)), IdempotencyKey: "native-in-flight",
	}
	if _, _, err := store.InitNative(ctx, fixture.TenantID, fixture.AdminID, input, captureupload.NativeMultipartChunkSize,
		files.MultipartUploadRef{Bucket: "capture-drain-fixture", Key: "tenant/" + fixture.TenantID + "/files/native"}); err != nil {
		t.Fatal(err)
	}
	assertStatus(captureupload.LegacyUploadDrainStatus{})
	var tenantScope string
	if err := runtimeDB.QueryRowContext(ctx, `SELECT current_setting('edugrade.tenant_id')`).Scan(&tenantScope); err != nil || tenantScope != "unscoped" {
		t.Fatalf("maintenance scope leaked into pooled connection: scope=%q error=%v", tenantScope, err)
	}

	input.IdempotencyKey = "legacy-in-flight"
	legacy, _, err := store.Init(ctx, fixture.TenantID, fixture.AdminID, input, captureupload.DefaultChunkSize)
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(captureupload.LegacyUploadDrainStatus{UploadingSessions: 1})
	if _, err := store.AppendChunk(ctx, fixture.TenantID, legacy.ID, captureupload.ChunkInput{SHA256: input.SHA256, Data: payload}); err != nil {
		t.Fatal(err)
	}
	if _, owns, err := store.BeginComplete(ctx, fixture.TenantID, legacy.ID); err != nil || !owns {
		t.Fatalf("failed to acquire completion lease: owns=%v error=%v", owns, err)
	}
	assertStatus(captureupload.LegacyUploadDrainStatus{FinalizingSessions: 1, ChunkRows: 1, PayloadBytes: int64(len(payload))})
	bookmarkExec(t, database, `UPDATE capture_upload_session SET completion_lease_until=now()-interval '1 minute' WHERE id=$1`, legacy.ID)
	assertStatus(captureupload.LegacyUploadDrainStatus{FinalizingSessions: 1, ChunkRows: 1, PayloadBytes: int64(len(payload))})

	// 模拟历史终态留下正文，排空检查必须继续报错并保留字节，供维护人员查明来源。
	bookmarkExec(t, database, `UPDATE capture_upload_session SET status='failed' WHERE id=$1`, legacy.ID)
	assertStatus(captureupload.LegacyUploadDrainStatus{ChunkRows: 1, PayloadBytes: int64(len(payload))})
	var storedPayload []byte
	if err := database.QueryRowContext(ctx, `SELECT payload FROM capture_upload_chunk WHERE capture_upload_session_id=$1`, legacy.ID).
		Scan(&storedPayload); err != nil || !bytes.Equal(storedPayload, payload) {
		t.Fatalf("read-only drain check changed legacy chunk: error=%v", err)
	}
}
