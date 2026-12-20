package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
)

func TestPostgresRegistrationUploadCleanup(t *testing.T) {
	database := newWorkerUploadTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"registration_upload_intent", "page_registration_run"} {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	const bucket = "registration-cleanup"
	const lease, instance = "synthetic-registration-lease", "registration-cleanup-worker"
	tenant, school, exam, submission, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	type registration struct{ task, run string }
	newRegistration := func(taskType, sourceType, status string, bound bool) registration {
		t.Helper()
		fixture := registration{task: uuid.NewString(), run: uuid.NewString()}
		exec(`INSERT INTO agent_worker_task(id,tenant_id,source_id,source_type,task_type,queue_name,status,
payload_schema_version,idempotency_key,attempt_count,worker_service,worker_instance_id,lease_token,lease_expires_at)
VALUES($1,$2,$3,$4,$5,'page-processing','running','registration-cleanup-fixture',$1::uuid::text,
2,'page-processing',$6,$7,clock_timestamp()+interval '10 minutes')`, fixture.task, tenant, fixture.run, sourceType, taskType, instance, lease)
		boundTask := fixture.task
		if !bound {
			boundTask = uuid.NewString()
		}
		exec(`INSERT INTO page_registration_run(id,tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,
template_id,template_content_hash,page_no,profile_version,processing_status,runtime_task_id)
VALUES($1,$2,$3,$4,$5,repeat('a',64),$6,repeat('b',64),1,'fixture',$7,$8)`, fixture.run, tenant, uuid.NewString(),
			uuid.NewString(), uuid.NewString(), uuid.NewString(), status, boundTask)
		return fixture
	}
	active := newRegistration("page_registration", "page_registration_run", "processing", true)
	retryable := newRegistration("page_registration", "page_registration_run", "retryable_error", true)
	invalidated := newRegistration("page_registration", "page_registration_run", "processing", true)
	rebound := newRegistration("page_registration", "page_registration_run", "processing", false)
	wrongType := newRegistration("capture_file_decode", "page_registration_run", "processing", true)
	wrongSource := newRegistration("page_registration", "capture_file", "processing", true)
	wrongRun := newRegistration("page_registration", "page_registration_run", "processing", true)
	exec(`UPDATE agent_worker_task SET source_id=$2 WHERE id=$1`, wrongRun.task, active.run)
	deleted := newRegistration("page_registration", "page_registration_run", "processing", true)
	exec(`UPDATE page_registration_run SET deleted_at=clock_timestamp() WHERE id=$1`, deleted.run)

	body := []byte("synthetic registration crop")
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	objects := files.NewMemoryObjectStorage()
	put := func(key string) {
		t.Helper()
		if err := objects.Put(ctx, bucket, key, bytes.NewReader(body), int64(len(body)), "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	putIntent := func(fixture registration, attempt, ageMinutes int, state, token, asset string) (id, key string) {
		t.Helper()
		id = uuid.NewString()
		key = "tenant/" + tenant + "/registration-worker-upload/" + id + ".png"
		if asset == "owned" {
			asset = id
		}
		exec(`INSERT INTO registration_upload_intent(id,tenant_id,registration_run_id,task_id,attempt_no,slot_kind,slot_key,generation,
worker_instance_id,lease_sha256,school_id,exam_id,submission_id,uploaded_by,storage_bucket,storage_key,size_bytes,sha256,status,file_asset_id,
created_at,expires_at,verified_at,committed_at,expired_at)
VALUES($1,$2,$3,$4,$5,'question_crop',$6,1,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,NULLIF($18,'')::uuid,
clock_timestamp()-interval '1 hour',clock_timestamp()-($19*interval '1 minute'),
CASE WHEN $17 IN ('verified','committed') THEN clock_timestamp()-interval '45 minutes' END,
CASE WHEN $17='committed' THEN clock_timestamp()-interval '35 minutes' END,
CASE WHEN $17='expired' THEN clock_timestamp()-interval '20 minutes' END)`, id, tenant, fixture.run, fixture.task, attempt, uuid.NewString(),
			instance, fmt.Sprintf("%x", sha256.Sum256([]byte(token))), school, exam, submission, actor, bucket, key, len(body), digest, state, asset, ageMinutes)
		put(key)
		return id, key
	}
	putAsset := func(id, key string) {
		t.Helper()
		exec(`INSERT INTO file_asset(id,tenant_id,school_id,exam_id,submission_id,owner_type,owner_id,original_name,content_type,size_bytes,
hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
VALUES($1,$2,$3,$4,$5,'answer_segment_crop',$6,'crop.png','image/png',$7,$8,$9,$10,'private',$11,'active')`,
			id, tenant, school, exam, submission, uuid.NewString(), len(body), digest, bucket, key, actor)
	}
	checkObject := func(key string, want bool) {
		t.Helper()
		_, err := objects.Stat(ctx, bucket, key)
		if want && err != nil || !want && !errors.Is(err, files.ErrObjectNotFound) {
			t.Fatalf("unexpected object existence: key=%q want=%t err=%v", key, want, err)
		}
	}
	checkState := func(id, want string, cleaned bool) {
		t.Helper()
		var state string
		var actualCleaned, claimed bool
		err := database.QueryRowContext(ctx, `SELECT status,cleaned_at IS NOT NULL,cleanup_retry_after IS NOT NULL
FROM registration_upload_intent WHERE id=$1`, id).Scan(&state, &actualCleaned, &claimed)
		if err != nil || state != want || actualCleaned != cleaned || claimed {
			t.Fatalf("unexpected intent state: id=%s status=%s cleaned=%v claimed=%v err=%v", id, state, actualCleaned, claimed, err)
		}
	}
	activeID, activeKey := putIntent(active, 2, 32, "verified", lease, "")
	retryableID, retryableKey := putIntent(retryable, 2, 32, "verified", lease, "")
	invalidatedID, invalidatedKey := putIntent(invalidated, 2, 32, "verified", lease, "")
	// 人工修正使原运行失效但保留绑定和租约。撤销仍可能让这次尝试提交已核验对象。
	exec(`UPDATE page_registration_run SET processing_status='invalidated' WHERE id=$1`, invalidated.run)
	graceID, graceKey := putIntent(active, 2, 2, "pending", lease, "")
	obsoleteID, obsoleteKey := putIntent(active, 1, 30, "verified", lease, "")
	rotatedID, rotatedKey := putIntent(active, 2, 26, "verified", "old-lease", "")
	ownedID, ownedKey := putIntent(active, 2, 10, "committed", lease, "owned")
	putAsset(ownedID, ownedKey)
	protectedID, protectedKey := putIntent(active, 2, 10, "expired", lease, "")
	putAsset(uuid.NewString(), protectedKey)
	dedupAsset, dedupKey := uuid.NewString(), "tenant/"+tenant+"/files/shared-kept.png"
	put(dedupKey)
	putAsset(dedupAsset, dedupKey)
	dedupID, unusedKey := putIntent(active, 2, 10, "committed", lease, dedupAsset)
	reclaimed := map[string]string{obsoleteID: obsoleteKey, rotatedID: rotatedKey}
	for _, fixture := range []registration{rebound, wrongType, wrongSource, wrongRun, deleted} {
		id, key := putIntent(fixture, 2, 24, "verified", lease, "")
		reclaimed[id] = key
	}

	// 回收持任务锁后只读取运行。持有配准运行锁时，回收不能反向等待运行或误删已核验对象。
	lock, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.ExecContext(ctx, `SELECT id FROM page_registration_run WHERE id=$1 FOR UPDATE`, active.run); err != nil {
		t.Fatal(err)
	}
	reconciler := files.NewReconciler(database, objects)
	if count, err := reconciler.CleanupExpiredRegistrationUploads(ctx, bucket, 1); err != nil || count != 1 {
		t.Fatalf("valid old registration intent could block an eligible key: count=%d err=%v", count, err)
	}
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	checkState(obsoleteID, "expired", true)
	checkObject(activeKey, true)
	if count, err := reconciler.CleanupExpiredRegistrationUploads(ctx, bucket, 20); err != nil || count != len(reclaimed) {
		t.Fatalf("source-aware registration cleanup: count=%d want=%d err=%v", count, len(reclaimed), err)
	}
	for id, key := range reclaimed {
		checkState(id, "expired", true)
		checkObject(key, false)
	}
	checkState(activeID, "verified", false)
	checkState(retryableID, "verified", false)
	checkState(invalidatedID, "verified", false)
	checkState(graceID, "pending", false)
	checkState(ownedID, "committed", false)
	checkState(protectedID, "expired", false)
	checkState(dedupID, "committed", true)
	checkObject(unusedKey, false)
	for _, key := range []string{activeKey, retryableKey, invalidatedKey, graceKey, ownedKey, protectedKey, dedupKey} {
		checkObject(key, true)
	}

	// 模拟清理后迟到的 PUT。只报告不修改对象，修复通过对应前缀重新领取已失效的独占键。
	put(obsoleteKey)
	database.SetMaxOpenConns(1)
	if report, err := reconciler.Run(ctx, files.ReconciliationOptions{Bucket: bucket}); err != nil || report.FindingCount != 0 {
		t.Fatalf("known registration intents were reported as ordinary orphans: %+v %v", report, err)
	}
	checkObject(obsoleteKey, true)
	if report, err := reconciler.Run(ctx, files.ReconciliationOptions{Bucket: bucket, Repair: true}); err != nil || report.FindingCount != 0 {
		t.Fatalf("repair did not recognize late registration upload: %+v %v", report, err)
	}
	checkObject(obsoleteKey, false)
	checkObject(activeKey, true)
	checkObject(invalidatedKey, true)
	checkObject(ownedKey, true)
	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id IN ($1,$2)`, active.task, invalidated.task)
	if count, err := reconciler.CleanupExpiredRegistrationUploads(ctx, bucket, 10); err != nil || count != 2 {
		t.Fatalf("registration verification remained pinned after lease loss: count=%d err=%v", count, err)
	}
	checkState(activeID, "expired", true)
	checkState(invalidatedID, "expired", true)
	checkObject(activeKey, false)
	checkObject(invalidatedKey, false)
	checkObject(retryableKey, true)
	t.Log("registration cleanup preserved reversible invalidation under the live lease and reclaimed it after expiry")
}
