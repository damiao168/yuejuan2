package exportjob

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
)

func TestPostgresExpirationSweepProtectsPublishedAndInFlightExports(t *testing.T) {
	admin, store, _ := exportPostgres(t)
	owner := Owner{TenantID: uuid.NewString(), ActorID: uuid.NewString(), AuthorizationHash: strings.Repeat("a", 64)}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := admin.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,$1::uuid::text,'合成导出到期租户','active')`, owner.TenantID)
	exec(`INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status) VALUES($1,$2,$1::uuid::text,'合成导出到期用户','synthetic-hash','active')`, owner.ActorID, owner.TenantID)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// 跨租户领取能看到合成待处理任务，删除本测试租户的任务以隔离随后运行的用例。
		for _, table := range []string{"export_job", "agent_worker_task"} {
			if _, err := admin.ExecContext(cleanup, `DELETE FROM `+table+` WHERE tenant_id=$1`, owner.TenantID); err != nil {
				t.Errorf("clean up export fixture %s: %v", table, err)
			}
		}
	})
	newJob := func(key string) Job {
		t.Helper()
		job, err := store.Enqueue(t.Context(), EnqueueInput{Owner: owner, Kind: KindAudit, IdempotencyKey: key, Parameters: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	const bucket = "private-fixture"
	old := time.Now().Add(-25 * time.Hour)
	recent := time.Now().Add(-23 * time.Hour)
	storage := &expirationFixtureStorage{bucket: bucket, objects: map[string]files.ObjectInfo{}, restored: map[string]time.Time{}}
	add := func(jobID string, updated time.Time) (string, string) {
		file := uuid.NewString()
		key := (Job{ID: jobID, Owner: owner, Kind: KindAudit}).ArtifactObjectKey(file)
		storage.objects[key] = files.ObjectInfo{Key: key, Bucket: bucket, LastModified: updated}
		return file, key
	}
	publish := func(job Job, fileID string, remaining time.Duration) {
		t.Helper()
		exec(`UPDATE agent_worker_task SET status='succeeded' WHERE source_id=$1`, job.ID)
		exec(`UPDATE export_job SET file_id=$2,storage_bucket=$3,sha256=$4,size_bytes=10,row_count=1,
  created_at=now()-INTERVAL '2 days',expires_at=now()+($5::bigint*INTERVAL '1 minute') WHERE id=$1`,
			job.ID, fileID, bucket, strings.Repeat("a", 64), int64(remaining/time.Minute))
	}
	active := newJob("active")
	_, activeKey := add(active.ID, old)
	_, youngUnknown := add(uuid.NewString(), recent)
	// 唯一未登记的过期文件使用工作簿扩展名，验证新格式进入原有回收流程。
	oldUnknown := (Job{ID: uuid.NewString(), Owner: owner, Kind: KindFormalScoreWorkbook}).ArtifactObjectKey(uuid.NewString())
	storage.objects[oldUnknown] = files.ObjectInfo{Key: oldUnknown, Bucket: bucket, LastModified: old}
	_, unknownAge := add(uuid.NewString(), time.Time{})
	_, restoredKey := add(uuid.NewString(), old)
	storage.restored[restoredKey] = recent
	invalid := "exports/unrelated-backup.csv"
	storage.objects[invalid] = files.ObjectInfo{Key: invalid, Bucket: bucket, LastModified: old}
	valid := newJob("published")
	validFile, validKey := add(valid.ID, old)
	_, wrongAttemptKey := add(valid.ID, old)
	publish(valid, validFile, time.Hour)
	expired := newJob("expired")
	expiredFile, expiredKey := add(expired.ID, old)
	publish(expired, expiredFile, -time.Hour)

	// 用保留对象填满第一页。下一轮必须继续翻页，而不是一直停在活跃或未知年龄的对象前。
	for index := range expirationBatchSize {
		key := fmt.Sprintf("exports/!retained-%03d", index)
		storage.objects[key] = files.ObjectInfo{Key: key, Bucket: bucket, LastModified: old}
	}
	sweep, err := NewExpirationSweep(store, storage, bucket)
	if err != nil {
		t.Fatal(err)
	}
	if removed, err := sweep.RunOnce(t.Context()); err != nil || removed != 0 {
		t.Fatalf("first page removed=%d err=%v", removed, err)
	}
	if removed, err := sweep.RunOnce(t.Context()); err != nil || removed != 3 {
		t.Fatalf("second page removed=%d err=%v", removed, err)
	}
	for _, key := range []string{oldUnknown, wrongAttemptKey, expiredKey} {
		if _, exists := storage.objects[key]; exists {
			t.Fatalf("stale private object was retained: %s", key)
		}
	}
	for _, key := range []string{activeKey, youngUnknown, unknownAge, restoredKey, invalid, validKey} {
		if _, exists := storage.objects[key]; !exists {
			t.Fatalf("protected object was removed: %s", key)
		}
	}

	// 模拟上传已完成、数据库提交还未返回。清理在任务锁上等待，随后必须读到已提交的文件和到期时间。
	inFlight := newJob("unknown-commit")
	file, inFlightKey := add(inFlight.ID, old)
	publication, err := admin.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer publication.Rollback()
	if _, err = publication.ExecContext(t.Context(), `UPDATE agent_worker_task SET status='succeeded' WHERE source_id=$1`, inFlight.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = publication.ExecContext(t.Context(), `UPDATE export_job SET file_id=$2,storage_bucket=$3,sha256=$4,size_bytes=10,row_count=1,
  expires_at=now()+INTERVAL '24 hours' WHERE id=$1`, inFlight.ID, file, bucket, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		deleted, err := store.removeExpiredObject(t.Context(), storage, storage.objects[inFlightKey], time.Now().Add(-retention), owner.TenantID, inFlight.ID, file)
		if deleted && err == nil {
			err = fmt.Errorf("concurrent publication lost its object")
		}
		result <- err
	}()
	waitForExpirationLock(t, func() (bool, error) {
		var blocked bool
		err := admin.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
WHERE datname=current_database() AND wait_event_type='Lock' AND query LIKE '%FOR UPDATE OF t' AND usename LIKE 'export_test_%')`).Scan(&blocked)
		return blocked, err
	})
	if err := publication.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, exists := storage.objects[inFlightKey]; !exists {
		t.Fatal("concurrently published file was deleted")
	}
}

func waitForExpirationLock(t *testing.T, waiting func() (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		blocked, err := waiting()
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("expiration did not wait for the runtime task lock")
}

type expirationFixtureStorage struct {
	bucket   string
	objects  map[string]files.ObjectInfo
	restored map[string]time.Time
}

func (s *expirationFixtureStorage) ListAfter(_ context.Context, bucket, prefix, after string, limit int) ([]files.ObjectInfo, error) {
	if bucket != s.bucket || prefix != "exports/" || limit != expirationBatchSize {
		return nil, ErrInvalidInput
	}
	var keys []string
	for key := range s.objects {
		if key > after && strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	objects := make([]files.ObjectInfo, 0, limit)
	for _, key := range keys[:min(limit, len(keys))] {
		objects = append(objects, s.objects[key])
	}
	return objects, nil
}

func (s *expirationFixtureStorage) Stat(_ context.Context, bucket, key string) (files.ObjectInfo, error) {
	object, exists := s.objects[key]
	if !exists || object.Bucket != bucket {
		return files.ObjectInfo{}, files.ErrObjectNotFound
	}
	if restoredAt, found := s.restored[key]; found {
		object.LastModified = restoredAt
	}
	return object, nil
}

func (s *expirationFixtureStorage) Remove(_ context.Context, bucket, key string) error {
	if bucket != s.bucket || !strings.HasPrefix(key, "exports/") {
		return ErrInvalidInput
	}
	delete(s.objects, key)
	return nil
}
