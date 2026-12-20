package capture

import (
	"errors"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

// 用 PostgreSQL 时钟模拟签名过期及接管。末段回执故障必须同时回滚页、资产和意图消耗。
func TestPostgresCaptureDecodeUploadIntentsCommitWithResult(t *testing.T) {
	ctx, database := captureRecoveryRemediationDB(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"tenant", "exam", "file_asset", "submission_page", "submission_page_quality_run", "capture_decode_upload_intent"} {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	tenant, school, actor, exam, batch, fileID, sourceAsset := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	originalSHA := strings.Repeat("a", 64)
	exec(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'PDF direct fixture','math','mock',100,'collecting','human_review_required','manual',$4)`, exam, tenant, school, actor)
	exec(`INSERT INTO capture_batch(id,tenant_id,exam_id,name,source_type,operator_id,status)
VALUES($1,$2,$3,'PDF direct fixture','web_upload',$4,'uploading')`, batch, tenant, exam, actor)
	exec(`INSERT INTO file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,
storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
VALUES($1,$2,$3,$4,'capture_batch',$5,'source.pdf','application/pdf',200,$6,'test-bucket','source.pdf','private',$7,'active')`,
		sourceAsset, tenant, school, exam, batch, originalSHA, actor)
	exec(`INSERT INTO capture_file(id,tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,idempotency_key,uploaded_by,status)
VALUES($1,$2,$3,$4,'source.pdf','application/pdf',$5,200,'fixture',$6,'uploaded')`, fileID, tenant, batch, sourceAsset, originalSHA, actor)
	store, runtime := NewPostgresStore(database), workerruntime.NewPostgresStore(database)
	if _, err := store.QueueBatch(ctx, tenant, batch, actor); err != nil {
		t.Fatal(err)
	}
	claim := func(instance string) DecodeUploadLease {
		t.Helper()
		tasks, err := runtime.Claim(ctx, tenant, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing", WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300})
		if err != nil || len(tasks) != 1 || tasks[0].SourceID != fileID {
			t.Fatalf("claim: %+v, %v", tasks, err)
		}
		task := tasks[0]
		return DecodeUploadLease{TenantID: tenant, FileID: fileID, TaskID: task.ID, Token: task.LeaseToken, InstanceID: instance, AttemptNo: task.AttemptCount}
	}
	prepare := func(lease DecodeUploadLease, input DecodeUploadInput) DecodeUploadIntent {
		t.Helper()
		intent, err := store.PrepareDecodeUpload(ctx, lease, input)
		if err != nil {
			t.Fatal(err)
		}
		return intent
	}
	verify := func(lease DecodeUploadLease, intent DecodeUploadIntent) {
		t.Helper()
		receipt, err := store.VerifyDecodeUpload(ctx, lease, intent.Asset.ID)
		if err != nil || !receipt.Verified || receipt.Asset.ID != intent.Asset.ID {
			t.Fatalf("verify: %+v, %v", receipt, err)
		}
	}
	first := claim("decode-a")
	inputPage := DecodeUploadInput{Bucket: "test-bucket", SHA256: strings.Repeat("b", 64), SizeBytes: 90, SourceIndex: 1, Width: 100, Height: 150}
	obsolete := prepare(first, inputPage)
	wrong := first
	wrong.InstanceID = "someone-else"
	if _, err := store.ReadDecodeUpload(ctx, wrong, obsolete.Asset.ID); !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("different instance: %v", err)
	}
	exec(`UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, first.TaskID)
	current := claim("decode-b")
	if current.TaskID != first.TaskID || current.AttemptNo != 2 {
		t.Fatalf("takeover did not preserve the task: %+v", current)
	}
	if _, err := store.VerifyDecodeUpload(ctx, first, obsolete.Asset.ID); !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("obsolete attempt can verify: %v", err)
	}
	if _, err := store.VerifyDecodeUpload(ctx, current, obsolete.Asset.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("new attempt may verify another attempt's object: %v", err)
	}
	oldKey := prepare(current, inputPage)
	if again := prepare(current, inputPage); again.Asset.ID != oldKey.Asset.ID || !again.ExpiresAt.Equal(oldKey.ExpiresAt) {
		t.Fatalf("prepare replay changed the signed slot: %+v / %+v", oldKey, again)
	}
	exec(`UPDATE capture_decode_upload_intent SET created_at=clock_timestamp()-interval '3 minutes',expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, oldKey.Asset.ID)
	pageOne := prepare(current, inputPage)
	if pageOne.Asset.StorageKey == oldKey.Asset.StorageKey || pageOne.Asset.ID == oldKey.Asset.ID {
		t.Fatal("a new signing generation reused the expired object key")
	}
	if _, err := store.VerifyDecodeUpload(ctx, current, oldKey.Asset.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("replaced generation may still verify: %v", err)
	}
	verify(current, pageOne)
	exec(`UPDATE capture_decode_upload_intent SET created_at=clock_timestamp()-interval '10 minutes',expires_at=clock_timestamp()-interval '8 minutes' WHERE id=$1`, pageOne.Asset.ID)
	if again := prepare(current, inputPage); again.Asset.ID != pageOne.Asset.ID || !again.Verified {
		t.Fatal("verified page may not follow its signing window into expiration")
	}
	inputPage.SourceIndex = 2
	pageTwo := prepare(current, inputPage)
	if pageTwo.Asset.StorageKey == pageOne.Asset.StorageKey {
		t.Fatal("same digest in two slots must have independent object keys before finalization")
	}
	input := FileResultInput{TaskID: current.TaskID, LeaseToken: current.Token, ResultVersion: "synthetic-direct-1", DetectedContentType: "application/pdf", OriginalPageCount: 2,
		Pages: []DecodedPageInput{
			{SourceIndex: 1, UploadIntentID: pageOne.Asset.ID, SHA256: inputPage.SHA256, Width: inputPage.Width, Height: inputPage.Height},
			{SourceIndex: 2, UploadIntentID: pageTwo.Asset.ID, SHA256: inputPage.SHA256, Width: inputPage.Width, Height: inputPage.Height},
		}}
	submit := func(input FileResultInput) (File, bool, error) {
		return store.SubmitFileResultCommand(ctx, tenant, fileID, input, runtime, map[string]any{"capture_file_id": fileID,
			"result_version": input.ResultVersion, "pages": input.Pages, "original_page_count": input.OriginalPageCount})
	}
	assertFacts := func(want [5]int) {
		t.Helper()
		var got [5]int
		err := database.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM file_asset WHERE owner_type='capture_page_decoded' AND owner_id=$1),
 (SELECT count(*) FROM capture_page WHERE capture_file_id=$1),
 (SELECT count(*) FROM agent_worker_task WHERE tenant_id=$2 AND source_type='image_quality_run'),
 (SELECT count(*) FROM capture_decode_upload_intent WHERE task_id=$3 AND status='committed'),
 (SELECT count(*) FROM agent_worker_task WHERE id=$3 AND status='succeeded')`, fileID, tenant, current.TaskID).
			Scan(&got[0], &got[1], &got[2], &got[3], &got[4])
		if err != nil || got != want {
			t.Fatalf("asset, page, quality, intent and receipt counts = %v, want %v, err=%v", got, want, err)
		}
	}
	if _, _, err := submit(input); !errors.Is(err, ErrConflict) {
		t.Fatalf("pending page could be materialized: %v", err)
	}
	verify(current, pageTwo)
	legacy := input
	legacy.Pages = []DecodedPageInput{{SourceIndex: 1, FileAssetID: sourceAsset, SHA256: originalSHA, Width: 100, Height: 150}}
	if _, _, err := submit(legacy); !errors.Is(err, ErrConflict) {
		t.Fatalf("attempt switched to legacy after issuing direct intents: %v", err)
	}
	assertFacts([5]int{})
	exec(`CREATE FUNCTION fail_direct_decode_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'synthetic late PDF receipt failure'; END $$`)
	exec(`CREATE TRIGGER fail_direct_decode_receipt BEFORE UPDATE ON agent_worker_task_attempt
FOR EACH ROW WHEN (NEW.status='succeeded') EXECUTE FUNCTION fail_direct_decode_receipt()`)
	var pgErr *pgconn.PgError
	if _, _, err := submit(input); !errors.As(err, &pgErr) || pgErr.Message != "synthetic late PDF receipt failure" {
		t.Fatalf("did not reach the intended late error: %v", err)
	}
	assertFacts([5]int{})
	exec(`DROP TRIGGER fail_direct_decode_receipt ON agent_worker_task_attempt`)
	if file, applied, err := submit(input); err != nil || !applied || file.Status != "completed" || file.PageCount != 2 {
		t.Fatalf("direct completion failed: %+v %v %v", file, applied, err)
	}
	if _, applied, err := submit(input); err != nil || applied {
		t.Fatalf("lost receipt replay: applied=%v err=%v", applied, err)
	}
	mutated := input
	mutated.Pages = append([]DecodedPageInput(nil), input.Pages...)
	mutated.Pages[0].UploadIntentID = pageTwo.Asset.ID
	if _, _, err := submit(mutated); !errors.Is(err, workerruntime.ErrConflict) {
		t.Fatalf("changed original intent reference replayed a completed receipt: %v", err)
	}
	assertFacts([5]int{1, 2, 2, 2, 1})
	t.Log("capture PDF upload intent proof: generation fencing, replay, lease takeover, verified pin, rollback, and independent pages with one deduplicated asset")
}
