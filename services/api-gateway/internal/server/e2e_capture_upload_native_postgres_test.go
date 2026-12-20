package server

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/captureupload"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
)

func TestPostgresCaptureUploadNativeMultipartThroughAuthenticatedRoutes(t *testing.T) {
	database, _, _, fixture, _, legacyObjects := repairFixture(t)
	// 使用受行策略限制的网关覆盖旧会话续传、新会话分片、完成接管和关闭开关后的恢复。
	gateway := panelRoleRLSPostgresDB(t, database, os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	legacyRouter := e2ePostgresRouterWithFileConfig(gateway, legacyObjects, config.FileConfig{
		Bucket: "legacy-capture-e2e", MaxUploadBytes: 2 * captureupload.DefaultChunkSize, AllowedExtensions: []string{".png"},
	})
	token := e2eLoginWithTenant(t, legacyRouter, "demo", "tenant_admin", e2ePassword)
	captures := capture.NewPostgresStore(database)
	newBatch := func(t *testing.T, key string) string {
		t.Helper()
		batch, err := captures.CreateBatch(t.Context(), fixture.TenantID, fixture.ExamID, fixture.AdminID, capture.CreateBatchInput{
			Name: key, SourceType: "desktop_sync", IdempotencyKey: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		return batch.ID
	}
	initUpload := func(t *testing.T, router http.Handler, batch string, size int64, hash string) captureupload.InitResponse {
		t.Helper()
		input := captureupload.InitInput{ExamID: fixture.ExamID, BatchID: batch, Filename: "fixture.png",
			MIME: "image/png", IdempotencyKey: "fixture-capture-upload", Size: size, SHA256: hash}
		return readCaptureUploadE2EJSON[captureupload.InitResponse](t, e2eExpectStatus(t, router, http.MethodPost,
			"/api/v1/capture/uploads:init", token, story056JSON(t, input), http.StatusOK))
	}

	legacyBatch := newBatch(t, "legacy-capture")
	legacyChunk := make([]byte, captureupload.DefaultChunkSize)
	copy(legacyChunk, "\x89PNG\r\n\x1a\nold workstation fixture")
	legacyTail := []byte("last legacy block")
	legacyHash := sha256.New()
	_, _ = legacyHash.Write(legacyChunk)
	_, _ = legacyHash.Write(legacyTail)
	legacySize := int64(len(legacyChunk) + len(legacyTail))
	legacySHA := fmt.Sprintf("%x", legacyHash.Sum(nil))
	legacy := initUpload(t, legacyRouter, legacyBatch, legacySize, legacySHA)
	if legacy.ChunkSize != captureupload.DefaultChunkSize || legacy.RemoteUploadID == "" {
		t.Fatalf("legacy upload did not keep its 4 MiB chunk size: %+v", legacy)
	}
	legacyPath := "/api/v1/capture/uploads/" + legacy.RemoteUploadID
	sendCaptureUploadE2EChunk(t, legacyRouter, token, legacyPath, 0, legacyChunk, "", http.StatusOK)
	if rows := countCaptureUploadE2EChunks(t, database, fixture.TenantID, legacy.RemoteUploadID); rows != 1 {
		t.Fatalf("legacy checkpoint has %d database chunks, want 1", rows)
	}

	finishLegacy := func(t *testing.T, router http.Handler) {
		t.Helper()
		sendCaptureUploadE2EChunk(t, router, token, legacyPath, int64(len(legacyChunk)), legacyTail, "", http.StatusOK)
		receipt := readCaptureUploadE2EJSON[captureupload.Session](t, e2eExpectStatus(t, router, http.MethodPost, legacyPath+"/complete",
			token, fmt.Sprintf(`{"sha256":%q}`, legacySHA), http.StatusOK))
		if receipt.Status != "completed" || receipt.ConfirmedOffset != legacySize || receipt.CaptureFileID == "" {
			t.Fatalf("legacy completion did not produce a registration: %+v", receipt)
		}
	}
	if os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT") == "" {
		finishLegacy(t, legacyRouter)
	}
	t.Run("native private TLS MinIO", func(t *testing.T) {
		if os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT") == "" {
			t.Skip("EDUGRADE_TEST_MINIO_TLS_ENDPOINT is required for the native storage leg")
		}
		objects, bucket := e2ePrivateExportObjectStorage(t)
		const partSize = 5 * 1024 * 1024
		const partCount = 20
		const walBudget = 1024 * 1024
		tail := []byte("small final capture part")
		totalSize := int64(partSize*partCount + len(tail))
		fileConfig := config.FileConfig{
			Bucket: bucket, MaxUploadBytes: totalSize, AllowedExtensions: []string{".png"}, CaptureNativeMultipart: true,
		}
		optedInRouter := e2ePostgresRouterWithFileConfig(gateway, objects, fileConfig)
		router := optedInRouter
		fileConfig.CaptureNativeMultipart = false
		restartedRouter := e2ePostgresRouterWithFileConfig(gateway, objects, fileConfig)
		// 打开新存储后，已确认的旧会话继续使用原 4 MiB 断点和数据库分块。
		resumed := initUpload(t, router, legacyBatch, legacySize, legacySHA)
		if resumed.RemoteUploadID != legacy.RemoteUploadID || resumed.ChunkSize != legacy.ChunkSize || resumed.ConfirmedOffset != int64(len(legacyChunk)) {
			t.Fatalf("native rollout changed the existing legacy checkpoint: %+v", resumed)
		}
		finishLegacy(t, router)
		existingObjects, err := objects.List(t.Context(), bucket, "", 2)
		if err != nil || len(existingObjects) != 1 {
			t.Fatalf("legacy completion did not create its private object: %+v %v", existingObjects, err)
		}

		nativeBatch := newBatch(t, "native-capture")
		// 复用一块确定性随机数据，整份原件不驻留内存。各分片修改 PNG 标记后的第一个字节，错序无法通过完整摘要。
		part := make([]byte, partSize)
		random := rand.NewChaCha8([32]byte{17})
		_, _ = random.Read(part)
		copy(part, "\x89PNG\r\n\x1a\n")
		setPart := func(number int) { part[8] = byte(number) }
		digest := sha256.New()
		for index := range partCount {
			setPart(index)
			_, _ = digest.Write(part)
		}
		_, _ = digest.Write(tail)
		expectedSHA := fmt.Sprintf("%x", digest.Sum(nil))
		var walStart string
		if err := database.QueryRow(`SELECT pg_current_wal_insert_lsn()::text`).Scan(&walStart); err != nil {
			t.Fatal(err)
		}
		upload := initUpload(t, router, nativeBatch, totalSize, expectedSHA)
		if upload.RemoteUploadID == "" || upload.ChunkSize != partSize || upload.ConfirmedOffset != 0 {
			t.Fatalf("native upload did not negotiate 5 MiB parts: %+v", upload)
		}
		path := "/api/v1/capture/uploads/" + upload.RemoteUploadID
		setPart(0)
		sendCaptureUploadE2EChunk(t, router, "", path, 0, part, "", http.StatusUnauthorized)
		sendCaptureUploadE2EChunk(t, router, token, path, 0, part, fmt.Sprintf("%064x", 0), http.StatusUnprocessableEntity)
		sendCaptureUploadE2EChunk(t, router, token, path, partSize, part, "", http.StatusConflict)
		sendCaptureUploadE2EChunk(t, router, token, path, 0, part[:int(captureupload.DefaultChunkSize)], "", http.StatusBadRequest)
		sendCaptureUploadE2EChunk(t, router, token, path, 0, append(bytes.Clone(part), 1), "", http.StatusRequestEntityTooLarge)
		e2eExpectStatus(t, router, http.MethodPost, path+"/complete", token, `{}`, http.StatusConflict)
		// 让 MinIO 先确认分片，再由 PostgreSQL 拒绝 ETag 更新。客户端仍从零偏移重发，且只能重发同一摘要。
		bookmarkExec(t, database, `
CREATE FUNCTION native_capture_fixture_reject_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic capture receipt failure'; END;
$$;
CREATE TRIGGER native_capture_fixture_reject_part BEFORE UPDATE OF etag ON capture_upload_part
FOR EACH ROW EXECUTE FUNCTION native_capture_fixture_reject_write()`)
		sendCaptureUploadE2EChunk(t, router, token, path, 0, part, "", http.StatusInternalServerError)
		var pendingCount, confirmedBeforeRetry int64
		if err := database.QueryRow(`SELECT s.confirmed_offset,
   (SELECT count(*) FROM capture_upload_part p WHERE p.tenant_id=s.tenant_id
    AND p.capture_upload_session_id=s.id AND p.part_number=1 AND p.etag IS NULL)
FROM capture_upload_session s WHERE s.tenant_id=$1::uuid AND s.id=$2::uuid`,
			fixture.TenantID, upload.RemoteUploadID).Scan(&confirmedBeforeRetry, &pendingCount); err != nil || confirmedBeforeRetry != 0 || pendingCount != 1 {
			t.Fatalf("failed receipt should retain an unconfirmed durable reservation: offset=%d count=%d %v", confirmedBeforeRetry, pendingCount, err)
		}
		bookmarkExec(t, database, `DROP TRIGGER native_capture_fixture_reject_part ON capture_upload_part`)
		setPart(1)
		sendCaptureUploadE2EChunk(t, router, token, path, 0, part, "", http.StatusConflict)
		setPart(0)
		// 模拟工作站没有收到第一个成功回执。重新初始化应读到持久断点，原分片重传不推进两次。
		sendCaptureUploadE2EChunk(t, router, token, path, 0, part, "", http.StatusOK)
		// 新会话功能已关闭。另一套网关仍须按数据库登记恢复原生会话，不改回数据库正文分块。
		router = restartedRouter
		firstRetry := initUpload(t, router, nativeBatch, totalSize, expectedSHA)
		if firstRetry.RemoteUploadID != upload.RemoteUploadID || firstRetry.ConfirmedOffset != partSize {
			t.Fatalf("retry did not return the committed first offset: %+v", firstRetry)
		}
		ack := sendCaptureUploadE2EChunk(t, router, token, path, 0, part, "", http.StatusOK)
		if ack.ConfirmedOffset != partSize {
			t.Fatalf("first part replay advanced the checkpoint again: %+v", ack)
		}
		for index := 1; index < partCount; index++ {
			setPart(index)
			offset := int64(index * partSize)
			ack = sendCaptureUploadE2EChunk(t, router, token, path, offset, part, "", http.StatusOK)
			if ack.ConfirmedOffset != offset+partSize {
				t.Fatalf("part %d confirmed incorrect offset: %+v", index+1, ack)
			}
		}
		ack = sendCaptureUploadE2EChunk(t, router, token, path, partSize*partCount, tail, "", http.StatusOK)
		if ack.ConfirmedOffset != totalSize {
			t.Fatalf("last part confirmed incorrect offset: %+v", ack)
		}
		if rows := countCaptureUploadE2EChunks(t, database, fixture.TenantID, upload.RemoteUploadID); rows != 0 {
			t.Fatalf("native path stored %d legacy payload rows before completing", rows)
		}
		var confirmedParts int
		if err := database.QueryRow(`SELECT count(*) FROM capture_upload_part WHERE tenant_id=$1::uuid
  AND capture_upload_session_id=$2::uuid AND etag IS NOT NULL`, fixture.TenantID, upload.RemoteUploadID).Scan(&confirmedParts); err != nil || confirmedParts != partCount+1 {
			t.Fatalf("native upload did not persist all storage receipts: count=%d error=%v", confirmedParts, err)
		}
		if items, err := objects.List(t.Context(), bucket, "", 2); err != nil || len(items) != 1 || items[0].Key != existingObjects[0].Key {
			t.Fatalf("uncompleted upload exposed a new object: %+v %v", items, err)
		}
		e2eExpectStatus(t, router, http.MethodPost, path+"/complete", token, fmt.Sprintf(`{"sha256":%q}`, legacySHA), http.StatusUnprocessableEntity)

		body := fmt.Sprintf(`{"sha256":%q}`, expectedSHA)
		// 让接管发生在对象核验之后、资产激活之前。只在登记时拒绝旧令牌会留下错误的 active 资产。
		bookmarkExec(t, database, `
CREATE FUNCTION native_capture_fixture_replace_lease() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE capture_upload_session s
  SET completion_token=gen_random_uuid(), completion_lease_until=clock_timestamp()+interval '3 minutes'
  FROM capture_upload_multipart m
  WHERE s.tenant_id=NEW.tenant_id AND s.capture_batch_id=NEW.owner_id AND s.status='finalizing'
    AND m.tenant_id=s.tenant_id AND m.capture_upload_session_id=s.id
    AND m.storage_bucket=NEW.storage_bucket AND m.storage_key=NEW.storage_key;
  RETURN NEW;
END $$;
CREATE TRIGGER native_capture_fixture_replace_lease AFTER INSERT ON file_asset
FOR EACH ROW WHEN (NEW.owner_type='capture_batch' AND NEW.lifecycle_status='pending_upload')
EXECUTE FUNCTION native_capture_fixture_replace_lease()`)
		e2eExpectStatus(t, router, http.MethodPost, path+"/complete", token, body, http.StatusConflict)
		bookmarkExec(t, database, `DROP TRIGGER native_capture_fixture_replace_lease ON file_asset; DROP FUNCTION native_capture_fixture_replace_lease()`)
		uploads := captureupload.NewPostgresStore(database)
		takenOver, err := uploads.Get(t.Context(), fixture.TenantID, upload.RemoteUploadID)
		if err != nil || takenOver.Status != "finalizing" || takenOver.CompletionToken == "" || takenOver.ConfirmedOffset != totalSize {
			t.Fatalf("stale completion changed the replacement lease or upload offset: %+v %v", takenOver, err)
		}
		pending, found, err := files.NewPostgresStore(database).FindDuplicate(t.Context(), fixture.TenantID, "capture_batch", nativeBatch, expectedSHA)
		if err != nil || !found || pending.Lifecycle != files.LifecyclePendingUpload || pending.Revision != 1 {
			t.Fatalf("stale completion activated the pending asset: %+v %v", pending, err)
		}
		if items, err := objects.List(t.Context(), bucket, "", 3); err != nil || len(items) != 2 ||
			(items[0].Key != pending.StorageKey && items[1].Key != pending.StorageKey) {
			t.Fatalf("lease takeover lost the verified private object: %+v %v", items, err)
		}
		t.Log("native completion lease takeover kept the verified object pending")
		// 暂停的持有者过期后，下一请求应使用已经合并的对象和原资产继续完成。
		bookmarkExec(t, database, `UPDATE capture_upload_session SET completion_lease_until=clock_timestamp()
WHERE tenant_id=$1::uuid AND id=$2::uuid AND completion_token=$3::uuid`, fixture.TenantID, upload.RemoteUploadID, takenOver.CompletionToken)

		// 对象合并成功后，文件登记事务失败。重试须从同一私有目的键恢复，并且只登记一次。
		bookmarkExec(t, database, `
CREATE TRIGGER native_capture_fixture_reject_registration BEFORE INSERT ON capture_file
FOR EACH ROW EXECUTE FUNCTION native_capture_fixture_reject_write()`)
		e2eExpectStatus(t, router, http.MethodPost, path+"/complete", token, body, http.StatusInternalServerError)
		if items, err := objects.List(t.Context(), bucket, "", 3); err != nil || len(items) != 2 {
			t.Fatalf("registration failure did not leave the completed private object for recovery: %+v %v", items, err)
		}
		if registered, err := captures.ListFiles(t.Context(), fixture.TenantID, nativeBatch); err != nil || len(registered) != 0 {
			t.Fatalf("failed registration left a capture file: %+v %v", registered, err)
		}
		bookmarkExec(t, database, `DROP TRIGGER native_capture_fixture_reject_registration ON capture_file; DROP FUNCTION native_capture_fixture_reject_write()`)
		finished := readCaptureUploadE2EJSON[captureupload.Session](t, e2eExpectStatus(t, router, http.MethodPost, path+"/complete",
			token, body, http.StatusOK))
		if finished.Status != "completed" || finished.ConfirmedOffset != totalSize || finished.CaptureFileID == "" || finished.FileAssetID != pending.ID {
			t.Fatalf("native completion did not register the source: %+v", finished)
		}
		replay := readCaptureUploadE2EJSON[captureupload.Session](t, e2eExpectStatus(t, router, http.MethodPost, path+"/complete",
			token, body, http.StatusOK))
		if replay.FileAssetID != finished.FileAssetID || replay.CaptureFileID != finished.CaptureFileID {
			t.Fatalf("completion replay changed receipt: completed=%+v replay=%+v", finished, replay)
		}
		registered, err := captures.ListFiles(t.Context(), fixture.TenantID, nativeBatch)
		if err != nil || len(registered) != 1 || registered[0].ID != finished.CaptureFileID ||
			registered[0].FileAssetID != finished.FileAssetID || registered[0].SHA256 != expectedSHA || registered[0].ByteSize != totalSize {
			t.Fatalf("expected one capture file for the verified object: %+v %v", registered, err)
		}
		assertCaptureUploadE2ECapturedObject(t, database, objects, fixture.TenantID, finished.FileAssetID, expectedSHA, totalSize)
		var walBytes int64
		if err := database.QueryRow(`SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::pg_lsn)::bigint`, walStart).Scan(&walBytes); err != nil {
			t.Fatal(err)
		}
		t.Logf("native capture source=%d bytes PostgreSQL WAL=%d bytes", totalSize, walBytes)
		if walBytes >= walBudget {
			t.Fatalf("native capture wrote %d bytes of WAL; budget is less than %d bytes", walBytes, walBudget)
		}
		// 每个分片都能通过自身摘要，整份扫描的摘要仍可能不符。失败对象不得成为文件资产或采集记录。
		badBatch := newBatch(t, "native-bad-final-digest")
		badUpload := initUpload(t, optedInRouter, badBatch, int64(len(tail)), expectedSHA)
		badPath := "/api/v1/capture/uploads/" + badUpload.RemoteUploadID
		sendCaptureUploadE2EChunk(t, optedInRouter, token, badPath, 0, tail, "", http.StatusOK)
		e2eExpectStatus(t, optedInRouter, http.MethodPost, badPath+"/complete", token, body, http.StatusUnprocessableEntity)
		failed, err := captureupload.NewPostgresStore(database).Get(t.Context(), fixture.TenantID, badUpload.RemoteUploadID)
		if err != nil || failed.Status != "failed" || failed.ErrorCode != "final_hash_mismatch" || failed.FileAssetID != "" {
			t.Fatalf("complete accepted an object with the wrong full SHA-256: %+v %v", failed, err)
		}
		if registered, err := captures.ListFiles(t.Context(), fixture.TenantID, badBatch); err != nil || len(registered) != 0 {
			t.Fatalf("wrong final digest left a capture file: %+v %v", registered, err)
		}
	})
}

type captureUploadE2EChunkAck struct {
	ConfirmedOffset int64 `json:"confirmed_offset"`
}

func sendCaptureUploadE2EChunk(t *testing.T, router http.Handler, token, path string, offset int64, part []byte, hash string, want int) captureUploadE2EChunkAck {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, path+"/chunks", bytes.NewReader(part))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if hash == "" {
		hash = fmt.Sprintf("%x", sha256.Sum256(part))
	}
	req.Header.Set("X-Chunk-SHA256", hash)
	req.Header.Set("Upload-Offset", strconv.FormatInt(offset, 10))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("upload at offset %d: got %d want %d: %.300s", offset, rec.Code, want, rec.Body.String())
	}
	if want != http.StatusOK {
		return captureUploadE2EChunkAck{}
	}
	return readCaptureUploadE2EJSON[captureUploadE2EChunkAck](t, rec)
}

func readCaptureUploadE2EJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid capture upload response: %.300s: %v", rec.Body.String(), err)
	}
	return out
}

func countCaptureUploadE2EChunks(t *testing.T, database *sql.DB, tenantID, uploadID string) int {
	t.Helper()
	var count int
	if err := database.QueryRow(`SELECT count(*) FROM capture_upload_chunk WHERE tenant_id=$1::uuid AND capture_upload_session_id=$2::uuid`,
		tenantID, uploadID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func assertCaptureUploadE2ECapturedObject(t *testing.T, database *sql.DB, objects files.ObjectStorage, tenantID, assetID, expectedSHA string, expectedSize int64) {
	t.Helper()
	asset, err := files.NewPostgresStore(database).Get(t.Context(), tenantID, assetID)
	if err != nil || asset.Lifecycle != files.LifecycleActive || asset.Visibility != "private" ||
		asset.HashSHA256 != expectedSHA || asset.ContentType != "image/png" || asset.SizeBytes != expectedSize {
		t.Fatalf("invalid private active asset: %+v %v", asset, err)
	}
	reader, err := objects.Get(t.Context(), asset.StorageBucket, asset.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	hash := sha256.New()
	readSize, err := io.Copy(hash, io.LimitReader(reader, expectedSize+1))
	if err != nil || readSize != expectedSize || fmt.Sprintf("%x", hash.Sum(nil)) != expectedSHA {
		t.Fatalf("private MinIO object differed from synthetic source: bytes=%d want=%d error=%v", readSize, expectedSize, err)
	}
}
