package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
)

type captureDecodeCleanupStorage struct {
	*files.MemoryObjectStorage
	beforeRemove func(context.Context, string) error
}

func (s captureDecodeCleanupStorage) Remove(ctx context.Context, bucket, key string) error {
	if err := s.beforeRemove(ctx, key); err != nil {
		return err
	}
	return s.MemoryObjectStorage.Remove(ctx, bucket, key)
}

type captureDecodeCleanupIntent struct {
	id, key string
	expires time.Time
}

func TestPostgresCaptureDecodeUploadCleanup(t *testing.T) {
	database := newWorkerUploadTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	const bucket = "capture-decode-cleanup"
	const lease, instance = "synthetic-decode-live-lease", "cleanup-worker-1"
	tenant, task, source := uuid.NewString(), uuid.NewString(), uuid.NewString()
	actor, school, exam := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO agent_worker_task(id,tenant_id,source_id,source_type,task_type,queue_name,status,
payload_schema_version,idempotency_key,attempt_count,worker_service,worker_instance_id,lease_token,lease_expires_at)
VALUES($1,$2,$3,'capture_file','capture_file_decode','page-processing','running','capture-file-decode-v1','cleanup-fixture',
2,'page-processing',$4,$5,clock_timestamp()+interval '10 minutes')`, task, tenant, source, instance, lease)
	body := []byte("synthetic decoded PNG payload")
	hash := fmt.Sprintf("%x", sha256.Sum256(body))
	objects := files.NewMemoryObjectStorage()
	put := func(key string) {
		t.Helper()
		if err := objects.Put(ctx, bucket, key, bytes.NewReader(body), int64(len(body)), "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	putIntent := func(page, attempt, ageMinutes int, state, token, asset string) captureDecodeCleanupIntent {
		t.Helper()
		id := uuid.NewString()
		key := "tenant/" + tenant + "/capture-worker-upload/" + id + ".png"
		if asset == "owned" {
			asset = id
		}
		var expires time.Time
		err := database.QueryRowContext(ctx, `
INSERT INTO capture_decode_upload_intent(id,tenant_id,capture_file_id,task_id,attempt_no,page_no,generation,worker_instance_id,
lease_sha256,school_id,exam_id,uploaded_by,storage_bucket,storage_key,size_bytes,sha256,width,height,status,file_asset_id,created_at,
expires_at,verified_at,committed_at,expired_at)
VALUES($1,$2,$3,$4,$5,$6,1,$7,$8,$9,$10,$11,$12,$13,$14,$15,1241,1560,$16,NULLIF($17,'')::uuid,
clock_timestamp()-interval '1 hour',clock_timestamp()-($18*interval '1 minute'),
CASE WHEN $16 IN ('verified','committed') THEN clock_timestamp()-interval '40 minutes' END,
CASE WHEN $16='committed' THEN clock_timestamp()-interval '30 minutes' END,
CASE WHEN $16='expired' THEN clock_timestamp()-interval '20 minutes' END)
RETURNING expires_at`, id, tenant, source, task, attempt, page, instance, fmt.Sprintf("%x", sha256.Sum256([]byte(token))),
			school, exam, actor, bucket, key, len(body), hash, state, asset, ageMinutes).Scan(&expires)
		if err != nil {
			t.Fatal(err)
		}
		put(key)
		return captureDecodeCleanupIntent{id: id, key: key, expires: expires}
	}
	putAsset := func(id, key string) {
		t.Helper()
		exec(`INSERT INTO file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,
hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
VALUES($1,$2,$3,$4,'capture_page_decoded',$5,'decoded.png','image/png',$6,$7,$8,$9,'private',$10,'active')`,
			id, tenant, school, exam, uuid.NewString(), len(body), hash, bucket, key, actor)
	}
	checkObject := func(key string, want bool) {
		t.Helper()
		_, err := objects.Stat(ctx, bucket, key)
		if want && err != nil || !want && !errors.Is(err, files.ErrObjectNotFound) {
			t.Fatalf("unexpected object existence: key=%q want=%t err=%v", key, want, err)
		}
	}
	checkState := func(intent captureDecodeCleanupIntent, state string, claimed, cleaned bool) {
		t.Helper()
		assertCaptureDecodeCleanupState(t, ctx, database, intent, state, claimed, cleaned)
	}

	active := putIntent(1, 2, 30, "verified", lease, "")
	obsolete := putIntent(2, 1, 25, "verified", lease, "")
	rotated := putIntent(3, 2, 20, "verified", "earlier-lease-token", "")
	grace := putIntent(4, 2, 2, "pending", lease, "")
	failed := putIntent(5, 2, 10, "pending", lease, "")
	protected := putIntent(6, 2, 10, "expired", lease, "")
	putAsset(uuid.NewString(), protected.key)
	owned := putIntent(7, 2, 10, "committed", lease, "owned")
	dedupAsset, dedupKey := uuid.NewString(), "tenant/"+tenant+"/files/ordinary-kept.png"
	put(dedupKey)
	putAsset(dedupAsset, dedupKey)
	dedup := putIntent(8, 2, 10, "committed", lease, dedupAsset)

	// 先占住父任务。即使扫描结果可回收，也不能在领域提交或续租持锁时领取意图。
	lock, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.ExecContext(ctx, `SELECT id FROM agent_worker_task WHERE id=$1 FOR UPDATE`, task); err != nil {
		t.Fatal(err)
	}
	storageErr := errors.New("synthetic removal failure")
	reconciler := files.NewReconciler(database, captureDecodeCleanupStorage{
		MemoryObjectStorage: objects,
		beforeRemove: func(_ context.Context, key string) error {
			if key == failed.key {
				// 调用对象存储前，失效与回收领取均已提交，回调不能再使用该意图。
				checkState(failed, "expired", true, false)
				return storageErr
			}
			return nil
		},
	})
	if removed, err := reconciler.CleanupExpiredCaptureDecodeUploads(ctx, bucket, 10); err != nil || removed != 0 {
		t.Fatalf("cleanup passed the task lock: count=%d err=%v", removed, err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	if removed, err := reconciler.CleanupExpiredCaptureDecodeUploads(ctx, bucket, 1); err != nil || removed != 1 {
		t.Fatalf("active verified intent blocked a later eligible row: count=%d err=%v", removed, err)
	}
	checkState(obsolete, "expired", false, true)
	checkObject(obsolete.key, false)
	if removed, err := reconciler.CleanupExpiredCaptureDecodeUploads(ctx, bucket, 10); !errors.Is(err, storageErr) || removed != 2 {
		t.Fatalf("cleanup failed to retain failed claim and remove other eligible keys: count=%d err=%v", removed, err)
	}
	checkState(active, "verified", false, false)
	checkState(grace, "pending", false, false)
	checkState(rotated, "expired", false, true)
	checkState(failed, "expired", true, false)
	checkState(dedup, "committed", false, true)
	for _, key := range []string{active.key, grace.key, failed.key, protected.key, owned.key, dedupKey} {
		checkObject(key, true)
	}
	for _, key := range []string{rotated.key, dedup.key} {
		checkObject(key, false)
	}

	// 让失败领取到期并模拟迟到 PUT。单连接巡检须复用持会话锁的连接开启短回收事务。
	exec(`UPDATE capture_decode_upload_intent SET cleanup_retry_after=clock_timestamp()-interval '1 second' WHERE id=$1`, failed.id)
	put(obsolete.key)
	database.SetMaxOpenConns(1)
	reconciler = files.NewReconciler(database, objects)
	if report, err := reconciler.Run(ctx, files.ReconciliationOptions{Bucket: bucket}); err != nil || report.FindingCount != 0 {
		t.Fatalf("report treated known direct objects as orphans: %+v err=%v", report, err)
	}
	checkObject(obsolete.key, true)
	if repair, err := reconciler.Run(ctx, files.ReconciliationOptions{Bucket: bucket, Repair: true}); err != nil || repair.FindingCount != 0 {
		t.Fatalf("repair could not reclaim failed/late objects: %+v err=%v", repair, err)
	}
	checkState(failed, "expired", false, true)
	checkState(obsolete, "expired", false, true)
	checkObject(failed.key, false)
	checkObject(obsolete.key, false)
	checkObject(active.key, true)
	checkObject(owned.key, true)
	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, task)
	if removed, err := reconciler.CleanupExpiredCaptureDecodeUploads(ctx, bucket, 10); err != nil || removed != 1 {
		t.Fatalf("verification remained pinned beyond the active lease: count=%d err=%v", removed, err)
	}
	checkState(active, "expired", false, true)
	checkObject(active.key, false)
	checkObject(grace.key, true)
}

func assertCaptureDecodeCleanupState(t *testing.T, ctx context.Context, db *sql.DB, intent captureDecodeCleanupIntent, want string, claimed, cleaned bool) {
	t.Helper()
	var state string
	var expires time.Time
	var hasClaim, hasCleaned bool
	err := db.QueryRowContext(ctx, `
SELECT status,expires_at,cleanup_retry_after IS NOT NULL,cleaned_at IS NOT NULL
FROM capture_decode_upload_intent WHERE id=$1`, intent.id).Scan(&state, &expires, &hasClaim, &hasCleaned)
	if err != nil || state != want || !expires.Equal(intent.expires) || hasClaim != claimed || hasCleaned != cleaned {
		t.Fatalf("intent state or fixed deadline changed: id=%q state=%q expiry=%v claimed=%t cleaned=%t err=%v",
			intent.id, state, expires, hasClaim, hasCleaned, err)
	}
}
