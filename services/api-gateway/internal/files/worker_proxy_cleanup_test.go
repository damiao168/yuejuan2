package files

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/jackc/pgx/v5/pgconn"
)

func workerProxyFixture() (workerruntime.Task, CreateAssetInput, []any) {
	task := workerruntime.Task{ID: workerFixtureTask, TenantID: workerFixtureTenant, SourceID: workerFixtureSource,
		TaskType: "capture_file_decode", SourceType: "capture_file", QueueName: "page-processing", WorkerService: "page-processing",
		LeaseToken: workerFixtureToken, WorkerInstanceID: workerFixtureInstance, AttemptCount: 2}
	input := CreateAssetInput{TenantID: workerFixtureTenant, OwnerType: "capture_page_decoded", OwnerID: workerFixtureSource, ContentType: "image/png"}
	args := []any{task.TenantID, task.ID, task.LeaseToken, task.WorkerService, task.WorkerInstanceID,
		int64(task.AttemptCount), task.SourceID, task.TaskType, task.SourceType, task.QueueName}
	return task, input, args
}

func TestResolveWorkerProxyUploadHonorsPersistedSource(t *testing.T) {
	task, input, args := workerProxyFixture()
	valid := workerFixtureQuery("JOIN capture_file f", args, workerFixtureSource, workerFixtureSchool, workerFixtureExam, "", workerFixtureActor)
	connectionFailure := errors.New("source lookup unavailable")
	for _, tc := range []struct {
		name  string
		input CreateAssetInput
		steps []reconciliationBatch21Step
		want  error
	}{
		{"authorized organization and author derived from source", input, []reconciliationBatch21Step{valid}, nil},
		{"caller declares another exam", CreateAssetInput{TenantID: input.TenantID, OwnerType: input.OwnerType, OwnerID: input.OwnerID, ContentType: input.ContentType, ExamID: workerFixtureRun}, []reconciliationBatch21Step{valid}, ErrForbidden},
		{"source only available through incompatible task type", CreateAssetInput{TenantID: input.TenantID, OwnerType: "import", OwnerID: input.OwnerID, ContentType: input.ContentType}, nil, ErrForbidden},
		{"tenant changed before querying", CreateAssetInput{TenantID: workerFixtureExisting, OwnerType: input.OwnerType, OwnerID: input.OwnerID, ContentType: input.ContentType}, nil, ErrForbidden},
		{"source no longer authorized", input, []reconciliationBatch21Step{workerFixtureQuery("JOIN capture_file f", args)}, ErrForbidden},
		{"database reports competing lock", input, []reconciliationBatch21Step{{kind: "query", fragment: "JOIN capture_file f", args: args, err: &pgconn.PgError{Code: "55P03"}}}, ErrConflict},
		{"source query error retained", input, []reconciliationBatch21Step{{kind: "query", fragment: "JOIN capture_file f", args: args, err: connectionFailure}}, connectionFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewPostgresStore(newReconciliationBatch21(t, tc.steps).pool)
			got, err := store.ResolveWorkerProxyUpload(t.Context(), task, tc.input)
			if !errors.Is(err, tc.want) {
				t.Fatalf("ResolveWorkerProxyUpload = %#v, %v; want %v", got, err, tc.want)
			}
			if tc.want == nil && (got.SchoolID != workerFixtureSchool || got.ExamID != workerFixtureExam || got.SubmissionID != "" || got.UploadedBy != workerFixtureActor || got.OwnerID != workerFixtureSource) {
				t.Fatalf("proxy upload changed persisted attribution: %#v", got)
			}
			if tc.want != nil && got.OwnerID != "" {
				t.Fatalf("rejected request exposed its source: %#v", got)
			}
		})
	}
}

func TestActivateWorkerProxyUploadRechecksSourceAndRevision(t *testing.T) {
	task, input, args := workerProxyFixture()
	input.SchoolID, input.ExamID, input.UploadedBy = workerFixtureSchool, workerFixtureExam, workerFixtureActor
	input.SizeBytes, input.HashSHA256 = 3, workerFixtureHash
	asset := FileAsset{ID: workerFixtureIntent, TenantID: workerFixtureTenant, SchoolID: workerFixtureSchool, ExamID: workerFixtureExam,
		UploadedBy: workerFixtureActor, OwnerType: input.OwnerType, OwnerID: input.OwnerID, ContentType: input.ContentType, SizeBytes: input.SizeBytes,
		HashSHA256: workerFixtureHash, Lifecycle: LifecyclePendingUpload, Revision: 1}
	now := time.Unix(1000, 0).UTC()
	active := workerFixtureAssetRow(workerFixtureIntent, workerFixtureKey, now)
	active[4], active[5], active[6], active[16] = "", input.OwnerType, input.OwnerID, int64(2)
	transitionArgs := []any{workerFixtureTenant, workerFixtureIntent, int64(1), LifecycleActive, "", false, LifecyclePendingUpload, LifecycleUploadFailed}
	for _, tc := range []struct {
		name  string
		steps []reconciliationBatch21Step
		want  error
	}{
		{"renewal locks task during activation", []reconciliationBatch21Step{
			workerFixtureQuery("FOR UPDATE OF t NOWAIT", args, workerFixtureSource, workerFixtureSchool, workerFixtureExam, "", workerFixtureActor),
			workerFixtureQuery("AND revision=$3 AND deleted_at IS NULL", transitionArgs, active...), {kind: "commit"},
		}, nil},
		{"changed uploader rolls back before activation", []reconciliationBatch21Step{
			workerFixtureQuery("FOR UPDATE OF t NOWAIT", args, workerFixtureSource, workerFixtureSchool, workerFixtureExam, "", workerFixtureExisting), {kind: "rollback"},
		}, ErrForbidden},
		{"another transaction changed the asset revision", []reconciliationBatch21Step{
			workerFixtureQuery("FOR UPDATE OF t NOWAIT", args, workerFixtureSource, workerFixtureSchool, workerFixtureExam, "", workerFixtureActor),
			workerFixtureQuery("AND revision=$3 AND deleted_at IS NULL", transitionArgs), workerFixtureQuery("SELECT EXISTS(SELECT 1 FROM file_asset", []any{workerFixtureTenant, workerFixtureIntent}, true),
			{kind: "rollback"},
		}, ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewPostgresStore(newReconciliationBatch21(t, append([]reconciliationBatch21Step{{kind: "begin"}}, tc.steps...)).pool)
			got, err := store.ActivateWorkerProxyUpload(t.Context(), task, input, asset)
			if !errors.Is(err, tc.want) || (tc.want == nil && (got.ID != asset.ID || got.Lifecycle != LifecycleActive || got.Revision != 2)) || (tc.want != nil && got.ID != "") {
				t.Fatalf("activate = %#v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

type workerCleanupObjects struct{ reconciliationBatch21Objects }

func (o workerCleanupObjects) Remove(ctx context.Context, bucket, key string) error {
	_, err := o.script.take(ctx, "remove", "", []driver.NamedValue{{Value: bucket}, {Value: key}})
	return err
}

func newWorkerCleanupTrace(t *testing.T, steps []reconciliationBatch21Step) *Reconciler {
	t.Helper()
	r := newReconciliationBatch21(t, steps)
	r.objects = workerCleanupObjects{r.objects.(reconciliationBatch21Objects)}
	return r
}

func TestWorkerUploadCleanupContinuesAfterDeleteFailureAndUsesClaimBoundary(t *testing.T) {
	deadline := time.Unix(2000, 0).UTC()
	const otherKey = "tenant/fixture/worker-upload/second.png"
	const lateKey = "tenant/fixture/worker-upload/reappeared.png"
	removeFailure := errors.New("object removal unavailable")
	r := newWorkerCleanupTrace(t, []reconciliationBatch21Step{
		{kind: "query", fragment: "FOR UPDATE OF wi SKIP LOCKED", args: []any{workerFixtureBucket, "", int64(maxWorkerUploadCleanup), workerUploadCleanupGrace.Milliseconds(), workerUploadCleanupRetry.Milliseconds()},
			columns: 4, rows: [][]driver.Value{{workerFixtureIntent, workerFixtureTenant, workerFixtureKey, deadline},
				{workerFixtureExisting, workerFixtureTenant, otherKey, deadline}, {workerFixtureSource, workerFixtureTenant, lateKey, deadline}}},
		{kind: "remove", args: []any{workerFixtureBucket, workerFixtureKey}, err: removeFailure},
		{kind: "remove", args: []any{workerFixtureBucket, otherKey}, err: ErrObjectNotFound},
		{kind: "exec", fragment: "AND cleanup_retry_after=$3", args: []any{workerFixtureTenant, workerFixtureExisting, deadline}, affected: 1},
		{kind: "remove", args: []any{workerFixtureBucket, lateKey}},
		// 新回收者已经领取。旧回收者删除的是幂等对象键，但不再取得完成计数。
		{kind: "exec", fragment: "AND cleanup_retry_after=$3", args: []any{workerFixtureTenant, workerFixtureSource, deadline}},
	})
	if n, err := r.CleanupExpiredWorkerUploads(t.Context(), workerFixtureBucket, 0); n != 1 || !errors.Is(err, removeFailure) {
		t.Fatalf("cleanup count=%d error=%v; want one finished and retained removal failure", n, err)
	}
	if n, err := r.CleanupExpiredWorkerUploads(t.Context(), "", 1); n != 0 || !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("empty bucket cleanup = %d, %v", n, err)
	}
}

func TestRegistrationCleanupSkipsBusyClaimAndRemovesOnlyAfterCommit(t *testing.T) {
	deadline := time.Unix(2000, 0).UTC()
	const claimedKey = "tenant/fixture/registration-worker-upload/output.png"
	r := newWorkerCleanupTrace(t, []reconciliationBatch21Step{
		{kind: "query", fragment: "FROM registration_upload_intent wi", args: []any{workerFixtureBucket, "", workerUploadCleanupGrace.Milliseconds(), int64(10)},
			columns: 3, rows: [][]driver.Value{{workerFixtureTenant, workerFixtureTask, workerFixtureIntent}, {workerFixtureTenant, workerFixtureTask, workerFixtureExisting}}},
		{kind: "begin"}, workerFixtureQuery("FOR UPDATE OF wi SKIP LOCKED", []any{workerFixtureTenant, workerFixtureTask, workerFixtureIntent}), {kind: "rollback"},
		{kind: "begin"}, workerFixtureQuery("FOR UPDATE OF wi SKIP LOCKED", []any{workerFixtureTenant, workerFixtureTask, workerFixtureExisting}, workerFixtureExisting),
		workerFixtureQuery("UPDATE registration_upload_intent wi", []any{workerFixtureBucket, "", workerUploadCleanupGrace.Milliseconds(), workerFixtureExisting, workerUploadCleanupRetry.Milliseconds()},
			workerFixtureExisting, workerFixtureTenant, claimedKey, deadline), {kind: "commit"},
		{kind: "remove", args: []any{workerFixtureBucket, claimedKey}},
		{kind: "exec", fragment: "UPDATE registration_upload_intent SET cleaned_at=clock_timestamp()", args: []any{workerFixtureTenant, workerFixtureExisting, deadline}, affected: 1},
	})
	if n, err := r.CleanupExpiredRegistrationUploads(t.Context(), workerFixtureBucket, 10); n != 1 || err != nil {
		t.Fatalf("registration cleanup count=%d error=%v; want one committed claim", n, err)
	}
}

func TestCaptureObjectTransitionChecksCompletionLeaseAndObjectOrder(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	id, uploadID, token := workerFixtureIntent, workerFixtureRun, workerFixtureTask
	objectArgs := []any{workerFixtureTenant, id}
	leaseArgs := []any{workerFixtureTenant, id, uploadID, token, workerFixtureBucket, workerFixtureKey}
	objectLock := workerFixtureQuery("pg_try_advisory_xact_lock", objectArgs, workerFixtureBucket, workerFixtureKey, true)
	leaseLock := workerFixtureQuery("FOR UPDATE OF s NOWAIT FOR NO KEY UPDATE OF f NOWAIT", leaseArgs, int64(1))
	busyObject := workerFixtureQuery("pg_try_advisory_xact_lock", objectArgs, workerFixtureBucket, workerFixtureKey, false)
	busyLease := reconciliationBatch21Step{kind: "query", fragment: "FOR UPDATE OF s NOWAIT", args: leaseArgs, err: &pgconn.PgError{Code: "55P03"}}
	staleLease := workerFixtureQuery("AND s.completion_lease_until>clock_timestamp()", leaseArgs)
	committed := workerFixtureAssetRow(id, workerFixtureKey, now)
	committed[5], committed[6], committed[16] = "capture_batch", workerFixtureSource, int64(2)
	failure := append([]driver.Value(nil), committed...)
	failure[15], failure[17] = LifecycleUploadFailed, "object unavailable"
	activate := workerFixtureQuery("AND revision=$3 AND deleted_at IS NULL", []any{workerFixtureTenant, id, int64(1), LifecycleActive, "", false,
		LifecyclePendingUpload, LifecycleUploadFailed}, committed...)
	markFailed := workerFixtureQuery("AND revision=$3 AND deleted_at IS NULL", []any{workerFixtureTenant, id, int64(1), LifecycleUploadFailed, "object unavailable", false,
		LifecyclePendingUpload}, failure...)
	for _, tc := range []struct {
		name, wantLifecycle string
		markFailed          bool
		steps               []reconciliationBatch21Step
		want                error
	}{
		{"object busy stops before session lookup", "", false, []reconciliationBatch21Step{busyObject, {kind: "rollback"}}, ErrCaptureUploadLeaseConflict},
		{"session lock busy rolls back", "", false, []reconciliationBatch21Step{objectLock, busyLease, {kind: "rollback"}}, ErrCaptureUploadLeaseConflict},
		{"expired completion lease cannot mark failure", "", true, []reconciliationBatch21Step{objectLock, staleLease, {kind: "rollback"}}, ErrCaptureUploadLeaseConflict},
		{"current lease activates validated asset", LifecycleActive, false, []reconciliationBatch21Step{objectLock, leaseLock, activate, {kind: "commit"}}, nil},
		{"current lease records only its pending asset failure", LifecycleUploadFailed, true, []reconciliationBatch21Step{objectLock, leaseLock, markFailed, {kind: "commit"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := NewPostgresStore(newReconciliationBatch21(t, append([]reconciliationBatch21Step{{kind: "begin"}}, tc.steps...)).pool)
			var asset FileAsset
			var err error
			if tc.markFailed {
				asset, err = store.MarkCaptureUploadFailed(t.Context(), workerFixtureTenant, id, 1, uploadID, token, "object unavailable")
			} else {
				asset, err = store.ActivateCaptureUpload(t.Context(), workerFixtureTenant, id, 1, uploadID, token)
			}
			if !errors.Is(err, tc.want) || asset.Lifecycle != tc.wantLifecycle || (tc.want == nil && (asset.Revision != 2 || asset.ID != id)) {
				t.Fatalf("capture transition = %#v, %v; want lifecycle %q, error %v", asset, err, tc.wantLifecycle, tc.want)
			}
		})
	}
	store := NewPostgresStore(nil)
	if _, err := store.ActivateCaptureUpload(t.Context(), workerFixtureTenant, id, 1, uploadID, "invalid-token"); !errors.Is(err, ErrCaptureUploadLeaseConflict) {
		t.Fatalf("malformed lease token = %v", err)
	}
}
