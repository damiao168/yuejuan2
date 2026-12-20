package files_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresWorkerDirectUploadIntent(t *testing.T) {
	database := newWorkerUploadTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	store := files.NewPostgresStore(database)
	tenant, actor, school, exam := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	submission, page, source := uuid.NewString(), uuid.NewString(), uuid.NewString()
	const bucket = "worker-upload-fixture"
	const contentType = "image/png"
	sourceBytes := []byte("synthetic original page")
	sourceSHA := fmt.Sprintf("%x", sha256.Sum256(sourceBytes))
	sourceKey := "tenant/" + tenant + "/files/original.png"
	execute := func(statement string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	execute(`INSERT INTO tenant(id,tenant_id,code,name,status) VALUES($1,$1,'worker-upload-fixture','synthetic','active')`, tenant)
	execute(`INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
VALUES($1,$2,'worker-upload-fixture','synthetic','synthetic-local-fixture','active')`, actor, tenant)
	execute(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'synthetic','math','mock',100,'collecting','human_review_required','manual',$4)`, exam, tenant, school, actor)
	execute(`INSERT INTO submission(id,tenant_id,exam_id,source_type,status,collected_by)
VALUES($1,$2,$3,'scanner_upload','created',$4)`, submission, tenant, exam, actor)
	execute(`INSERT INTO file_asset(id,tenant_id,school_id,exam_id,submission_id,owner_type,owner_id,
original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by)
VALUES($1,$2,$3,$4,$5,'submission_page_original',$6,'original.png',$7,$8,$9,$10,$11,'private',$12)`,
		source, tenant, school, exam, submission, page, contentType, len(sourceBytes), sourceSHA, bucket, sourceKey, actor)
	execute(`INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,page_no,status)
VALUES($1,$2,$3,$4,1,'uploaded')`, page, tenant, submission, source)
	lease := func(label string, creator string) files.WorkerUploadLease {
		t.Helper()
		out := files.WorkerUploadLease{TenantID: tenant, RunID: uuid.NewString(), TaskID: uuid.NewString(),
			Token: uuid.NewString(), WorkerInstanceID: label, AttemptNo: 1}
		execute(`INSERT INTO submission_page_quality_run(id,tenant_id,submission_id,submission_page_id,source_file_asset_id,source_sha256,
processing_status,profile_name,profile_version,profile_config_hash,metric_schema_version,report_schema_version,worker_service,
worker_instance_id,attempt_no,lease_token,lease_expires_at)
VALUES($1,$2,$3,$4,$5,$6,'processing','synthetic','v1',$7,'v1','v1','image-quality-worker',$7,1,$8,clock_timestamp()+interval '10 minutes')`,
			out.RunID, tenant, submission, page, source, sourceSHA, label, out.Token)
		execute(`INSERT INTO agent_worker_task(id,tenant_id,task_type,queue_name,source_type,source_id,status,payload_schema_version,
idempotency_key,attempt_count,lease_token,lease_expires_at,worker_service,worker_instance_id,created_by)
VALUES($1,$2,'image_quality','image-quality','image_quality_run',$3,'running','image-quality.v1',
$4,1,$5,clock_timestamp()+interval '10 minutes','image-quality-worker',$4,NULLIF($6,'')::uuid)`,
			out.TaskID, tenant, out.RunID, label, out.Token, creator)
		return out
	}
	first, second := lease("fixture-one", actor), lease("fixture-two", "")
	objects := files.NewMemoryObjectStorage()
	put := func(key string, body []byte) files.WorkerUploadInput {
		t.Helper()
		if err := objects.Put(ctx, bucket, key, bytes.NewReader(body), int64(len(body)), contentType); err != nil {
			t.Fatal(err)
		}
		return files.WorkerUploadInput{Bucket: bucket, ContentType: contentType,
			SizeBytes: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}
	}
	put(sourceKey, sourceBytes)
	output := []byte("synthetic normalized page")
	input := files.WorkerUploadInput{Bucket: bucket, ContentType: contentType, SizeBytes: int64(len(output)),
		SHA256: fmt.Sprintf("%x", sha256.Sum256(output))}
	prepare := func(owner files.WorkerUploadLease, input files.WorkerUploadInput) files.WorkerUploadIntent {
		t.Helper()
		out, err := store.PrepareWorkerUpload(ctx, owner, input)
		if err != nil || out.ID == "" || out.Asset != nil {
			t.Fatalf("expected pending intent: %+v %v", out, err)
		}
		return out
	}
	intentFirst, intentSecond := prepare(first, input), prepare(second, input)
	repeated := prepare(first, input)
	if repeated.ID != intentFirst.ID || !repeated.ExpiresAt.Equal(intentFirst.ExpiresAt) ||
		intentFirst.Key == intentSecond.Key || time.Until(intentFirst.ExpiresAt) > 120*time.Second {
		t.Fatalf("unexpected retry or distinct task target: %+v / %+v / %+v", intentFirst, repeated, intentSecond)
	}
	put(intentFirst.Key, output)
	put(intentSecond.Key, output)

	// 普通文件读写和修复巡检都在真实直传对象已落盘时运行；未提交的意图仍不能变为文件。
	reconciler := files.NewReconciler(database, objects)
	if report, err := reconciler.Run(ctx, files.ReconciliationOptions{Bucket: bucket, Repair: true}); err != nil || report.FindingCount != 0 {
		t.Fatalf("pending direct objects were treated as repairable files or orphans: %+v %v", report, err)
	}
	if _, err := store.Activate(ctx, tenant, intentFirst.ID, 1); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("ordinary activation accepted intent: %v", err)
	}
	if _, err := store.CommitWorkerUpload(ctx, second, intentFirst.ID); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("different task committed the first intent: %v", err)
	}

	// 两个任务分别完成同一页的相同内容。唯一键决定只有一个资产，另一个意图仍有独立回执。
	type completion struct {
		asset files.FileAsset
		err   error
	}
	done := make(chan completion, 2)
	go func() {
		asset, err := store.CommitWorkerUpload(ctx, first, intentFirst.ID)
		done <- completion{asset, err}
	}()
	go func() {
		asset, err := store.CommitWorkerUpload(ctx, second, intentSecond.ID)
		done <- completion{asset, err}
	}()
	one, two := <-done, <-done
	if one.err != nil || two.err != nil || one.asset.ID == "" || one.asset.ID != two.asset.ID ||
		one.asset.Lifecycle != files.LifecycleActive || one.asset.UploadedBy != actor || one.asset.SchoolID != school {
		t.Fatalf("commit race produced inconsistent assets: %+v / %+v", one, two)
	}
	replay, err := store.GetWorkerUpload(ctx, first, intentFirst.ID)
	if err != nil || replay.Asset == nil || replay.Asset.ID != one.asset.ID {
		t.Fatalf("committed receipt was not retained: %+v %v", replay, err)
	}
	existing, err := store.PrepareWorkerUpload(ctx, first, input)
	if err != nil || existing.Asset == nil || existing.Asset.ID != one.asset.ID {
		t.Fatalf("prepare did not deduplicate active content: %+v %v", existing, err)
	}

	// 模拟 HEAD 结束后发生接管，随后旧对象落盘。旧令牌不能提交，新尝试也不能接管旧对象键。
	staleBody := []byte("synthetic stale result")
	staleInput := files.WorkerUploadInput{Bucket: bucket, ContentType: contentType,
		SizeBytes: int64(len(staleBody)), SHA256: fmt.Sprintf("%x", sha256.Sum256(staleBody))}
	if _, err := store.PrepareWorkerUpload(ctx, first, staleInput); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("completed attempt requested a second output: %v", err)
	}
	interrupted := lease("fixture-interrupted", "")
	stale := prepare(interrupted, staleInput)
	if _, err := store.GetWorkerUpload(ctx, interrupted, stale.ID); err != nil {
		t.Fatalf("preflight: %v", err)
	}
	next := interrupted
	next.AttemptNo++
	next.Token = uuid.NewString()
	execute(`UPDATE submission_page_quality_run SET lease_token=$2,attempt_no=2 WHERE id=$1`, next.RunID, next.Token)
	execute(`UPDATE agent_worker_task SET lease_token=$2,attempt_count=2 WHERE id=$1`, next.TaskID, next.Token)
	if _, err := store.CommitWorkerUpload(ctx, interrupted, stale.ID); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("old lease committed after takeover: %v", err)
	}
	if _, err := store.GetWorkerUpload(ctx, next, stale.ID); !errors.Is(err, files.ErrNotFound) {
		t.Fatalf("replacement attempted old object key: %v", err)
	}
	replacement := prepare(next, staleInput)
	if replacement.ID == stale.ID || replacement.Key == stale.Key {
		t.Fatalf("replacement reused a signed stale key: %+v", replacement)
	}
	put(stale.Key, staleBody)
	put(replacement.Key, staleBody)
	execute(`UPDATE worker_file_upload_intent SET expires_at=clock_timestamp()-interval '2 minutes'
WHERE id IN($1,$2,$3)`, stale.ID, intentFirst.ID, intentSecond.ID)
	if n, err := reconciler.CleanupExpiredWorkerUploads(ctx, bucket, 10); err != nil || n != 0 {
		t.Fatalf("cleanup ignored in-flight grace: count=%d %v", n, err)
	}
	if _, err := store.GetWorkerUpload(ctx, next, replacement.ID); err != nil {
		t.Fatalf("replacement failed preflight before the expiry race: %v", err)
	}
	execute(`UPDATE worker_file_upload_intent SET expires_at=clock_timestamp()-interval '10 minutes'
WHERE id IN($1,$2,$3,$4)`, stale.ID, intentFirst.ID, intentSecond.ID, replacement.ID)
	// HEAD 返回前意图过期，即使任务仍持有租约，回收与提交也不能同时成功。
	type cleanupResult struct {
		count int
		err   error
	}
	cleaned := make(chan cleanupResult, 1)
	go func() {
		count, err := reconciler.CleanupExpiredWorkerUploads(ctx, bucket, 10)
		cleaned <- cleanupResult{count, err}
	}()
	if _, err := store.CommitWorkerUpload(ctx, next, replacement.ID); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("commit activated an expired intent during cleanup: %v", err)
	}
	if result := <-cleaned; result.err != nil || result.count != 3 {
		t.Fatalf("cleanup did not remove expired and redundant keys: %+v", result)
	}
	if _, err := objects.Stat(ctx, bucket, one.asset.StorageKey); err != nil {
		t.Fatalf("cleanup removed the committed object: %v", err)
	}
	if _, err := objects.Stat(ctx, bucket, stale.Key); !errors.Is(err, files.ErrObjectNotFound) {
		t.Fatalf("expired object retained: %v", err)
	}
	put(stale.Key, staleBody)
	if _, err := reconciler.Run(ctx, files.ReconciliationOptions{Bucket: bucket, Repair: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.Stat(ctx, bucket, stale.Key); !errors.Is(err, files.ErrObjectNotFound) {
		t.Fatalf("repair did not reclaim the late PUT: %v", err)
	}
	var status string
	if err := database.QueryRowContext(ctx, `SELECT status FROM worker_file_upload_intent WHERE id=$1 AND cleaned_at IS NOT NULL`, stale.ID).Scan(&status); err != nil || status != "expired" {
		t.Fatalf("cleanup lost the expired audit record: %s %v", status, err)
	}
	t.Log("PostgreSQL verified independent intent keys, single committed asset, lost-receipt retry, takeover, grace and late-object cleanup")
}

func newWorkerUploadTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("EDUGRADE_WORKER_UPLOAD_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated PostgreSQL test DSN required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	schema := "worker_upload_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema + ",public"
	database := stdlib.OpenDB(*cfg)
	database.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = database.Close() })
	for _, table := range []string{"tenant", "app_user", "exam", "submission", "submission_page", "file_asset",
		"submission_page_quality_run", "agent_worker_task", "worker_file_upload_intent", "capture_decode_upload_intent", "file_reconciliation_run", "file_reconciliation_finding"} {
		if _, err := database.Exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	return database
}
