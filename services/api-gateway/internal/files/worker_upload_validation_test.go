package files

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	workerFixtureTenant     = "00000000-0000-4000-8000-000000000001"
	workerFixtureRun        = "00000000-0000-4000-8000-000000000002"
	workerFixtureTask       = "00000000-0000-4000-8000-000000000003"
	workerFixtureActor      = "00000000-0000-4000-8000-000000000004"
	workerFixtureSubmission = "00000000-0000-4000-8000-000000000005"
	workerFixturePage       = "00000000-0000-4000-8000-000000000006"
	workerFixtureSource     = "00000000-0000-4000-8000-000000000007"
	workerFixtureExam       = "00000000-0000-4000-8000-000000000008"
	workerFixtureSchool     = "00000000-0000-4000-8000-000000000009"
	workerFixtureIntent     = "00000000-0000-4000-8000-000000000010"
	workerFixtureExisting   = "00000000-0000-4000-8000-000000000011"
	workerFixtureToken      = "test-lease"
	workerFixtureInstance   = "test-worker"
	workerFixtureBucket     = "private-assets"
	workerFixtureKey        = "tenant/fixture/worker-upload/normalized.png"
	workerFixtureHash       = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
)

func workerFixtureLease() WorkerUploadLease {
	return WorkerUploadLease{TenantID: workerFixtureTenant, RunID: workerFixtureRun, TaskID: workerFixtureTask,
		AttemptNo: 2, Token: workerFixtureToken, WorkerInstanceID: workerFixtureInstance}
}

func workerFixtureInput() WorkerUploadInput {
	return WorkerUploadInput{Bucket: workerFixtureBucket, ContentType: "image/png", SizeBytes: 3, SHA256: workerFixtureHash}
}

func workerFixtureQuery(fragment string, args []any, row ...driver.Value) reconciliationBatch21Step {
	step := reconciliationBatch21Step{kind: "query", fragment: fragment, args: args, columns: len(row)}
	if len(row) > 0 {
		step.rows = [][]driver.Value{row}
	}
	return step
}

func workerFixtureStart(now, leaseUntil time.Time) []reconciliationBatch21Step {
	return []reconciliationBatch21Step{
		{kind: "begin"},
		workerFixtureQuery("FOR UPDATE OF q", []any{workerFixtureTenant, workerFixtureRun}, workerFixtureSubmission, workerFixturePage,
			workerFixtureSource, "processing", workerFixtureToken, workerFixtureInstance, int64(2), leaseUntil),
		workerFixtureQuery("FROM agent_worker_task WHERE tenant_id = $1 AND id = $2::uuid FOR UPDATE", []any{workerFixtureTenant, workerFixtureTask},
			workerFixtureTask, workerFixtureTenant, "image_quality", "image-quality", "image_quality_run", workerFixtureRun,
			"running", int64(0), []byte(`{}`), "v1", []byte(`null`), []byte(`null`), "", "", "idempotency", "", int64(3), int64(2),
			int64(0), nil, workerFixtureToken, leaseUntil, "worker", "image-quality-worker", workerFixtureInstance,
			now, nil, nil, int64(0), "", []byte(`null`), workerFixtureActor, now, now, int64(1)),
		workerFixtureQuery("SELECT clock_timestamp()", nil, now),
		workerFixtureQuery("FOR SHARE OF s", []any{workerFixtureTenant, workerFixtureSubmission}, workerFixtureExam, workerFixtureSchool, workerFixtureActor),
		workerFixtureQuery("AND file_asset_id=$4::uuid", []any{workerFixtureTenant, workerFixtureSubmission, workerFixturePage, workerFixtureSource}, int64(1)),
	}
}

func workerFixtureIntentRow(status, activeAsset, token string, expires time.Time) []driver.Value {
	return []driver.Value{workerFixtureIntent, workerFixtureBucket, workerFixtureKey, "image/png", int64(3), workerFixtureHash,
		expires, status, activeAsset, workerFixtureSchool, workerFixtureExam, workerFixtureSubmission, workerFixturePage,
		workerFixtureActor, workerFixtureInstance, workerUploadTokenHash(token)}
}

func workerFixtureAssetRow(id, key string, now time.Time) []driver.Value {
	return []driver.Value{id, workerFixtureTenant, workerFixtureSchool, workerFixtureExam, workerFixtureSubmission, normalizedWorkerOwner,
		workerFixturePage, "normalized.png", "image/png", int64(3), workerFixtureHash, workerFixtureBucket, key,
		"private", workerFixtureActor, LifecycleActive, int64(1), "", int64(0), nil, nil, false, now, now}
}

func workerFixtureLookupAsset(visible ...driver.Value) reconciliationBatch21Step {
	return workerFixtureQuery("AND lifecycle_status='active' AND visibility='private'", []any{workerFixtureTenant,
		normalizedWorkerOwner, workerFixturePage, workerFixtureHash, workerFixtureExam, workerFixtureSubmission, workerFixtureSchool, "image/png", int64(3)}, visible...)
}

func TestGuardWorkerReceiptRejectsBusyOrDeletedObject(t *testing.T) {
	const selectedObject = "SELECT storage_bucket,storage_key FROM file_asset WHERE tenant_id=$1::uuid AND id=$2::uuid"
	args := []any{workerFixtureTenant, workerFixtureIntent}
	lock := func(value bool) reconciliationBatch21Step {
		return workerFixtureQuery("FROM ("+selectedObject+") objects", args, value)
	}
	alias := func(value bool) reconciliationBatch21Step {
		return workerFixtureQuery("WHERE alias.tenant_id=$1::uuid", args, value)
	}
	writeFailure := errors.New("query connection lost")
	for _, tc := range []struct {
		name  string
		steps []reconciliationBatch21Step
		want  error
	}{
		{"busy stops before alias read", []reconciliationBatch21Step{lock(false)}, ErrUploadReceiptObjectBusy},
		{"same-tenant alias entered deletion", []reconciliationBatch21Step{lock(true), alias(true)}, ErrUploadReceiptObjectBusy},
		{"available after both checks", []reconciliationBatch21Step{lock(true), alias(false)}, nil},
		{"database failure while locking", []reconciliationBatch21Step{{kind: "query", fragment: "pg_try_advisory_xact_lock", args: args, err: writeFailure}}, writeFailure},
		{"database failure reading aliases", []reconciliationBatch21Step{lock(true), {kind: "query", fragment: "JOIN file_asset alias", args: args, err: writeFailure}}, writeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := append([]reconciliationBatch21Step{{kind: "begin"}}, tc.steps...)
			database := newReconciliationBatch21(t, append(steps, reconciliationBatch21Step{kind: "rollback"})).pool
			tx, err := database.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := GuardUploadReceiptObjects(t.Context(), tx, selectedObject, args...); !errors.Is(err, tc.want) {
				t.Fatalf("guard error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestMapUploadReceiptObjectWriteErrorPreservesUnrelatedDatabaseFailures(t *testing.T) {
	for _, tc := range []struct {
		name, code, constraint string
		retry                  bool
	}{
		{"object lock busy", "55P03", "file_object_guard", true},
		{"object unavailable", "23514", "file_object_guard", true},
		{"another row is locked", "55P03", "", false},
		{"other file consistency check", "23514", "file_asset_size_positive", false},
		{"constraint classified as a configuration error", "42501", "file_object_guard", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			postgres := &pgconn.PgError{Code: tc.code, ConstraintName: tc.constraint}
			got := MapUploadReceiptObjectWriteError(postgres)
			want := error(postgres)
			if tc.retry {
				want = ErrUploadReceiptObjectBusy
			}
			if !errors.Is(got, want) {
				t.Fatalf("mapped error = %v, want %v", got, want)
			}
		})
	}
}

func TestPrepareWorkerUploadReusesOnlyCurrentLeaseIntent(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	leaseUntil := now.Add(time.Minute)
	intentExpiry := now.Add(10 * time.Second)
	for _, tc := range []struct {
		name, status, token, bucket string
		want                        error
	}{
		{"same lease and content", "pending", workerFixtureToken, workerFixtureBucket, nil},
		{"token replaced", "pending", "old-lease", workerFixtureBucket, ErrConflict},
		{"bucket changed", "pending", workerFixtureToken, "other-bucket", ErrConflict},
		{"committed without matching asset", "committed", workerFixtureToken, workerFixtureBucket, ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := workerFixtureStart(now, leaseUntil)
			steps = append(steps, workerFixtureLookupAsset(),
				workerFixtureQuery("AND status<>'expired' FOR UPDATE", []any{workerFixtureTenant, workerFixtureTask, int64(2), workerFixtureRun},
					workerFixtureIntentRow(tc.status, "", tc.token, intentExpiry)...), workerFixtureQuery("SELECT clock_timestamp()", nil, now))
			finish := "commit"
			if tc.want != nil {
				finish = "rollback"
			}
			store := NewPostgresStore(newReconciliationBatch21(t, append(steps, reconciliationBatch21Step{kind: finish})).pool)
			input := workerFixtureInput()
			input.Bucket = tc.bucket
			intent, err := store.PrepareWorkerUpload(t.Context(), workerFixtureLease(), input)
			if !errors.Is(err, tc.want) {
				t.Fatalf("prepare = %#v, %v; want error %v", intent, err, tc.want)
			}
			if tc.want == nil && (intent.ID != workerFixtureIntent || intent.Key != workerFixtureKey || intent.Asset != nil || !intent.ExpiresAt.Equal(intentExpiry)) {
				t.Fatalf("retry changed key, deadline or returned an uncommitted asset: %#v", intent)
			}
			if tc.want != nil && intent.ID != "" {
				t.Fatalf("conflict exposed upload coordinates: %#v", intent)
			}
		})
	}
}

func TestWorkerUploadRejectsInvalidOrStaleLease(t *testing.T) {
	store := NewPostgresStore(nil)
	lease := workerFixtureLease()
	for _, bad := range []WorkerUploadInput{
		{Bucket: "", ContentType: "image/png", SizeBytes: 3, SHA256: workerFixtureHash},
		{Bucket: workerFixtureBucket, ContentType: "application/pdf", SizeBytes: 3, SHA256: workerFixtureHash},
		{Bucket: workerFixtureBucket, ContentType: "image/png", SizeBytes: maxSinglePutBytes + 1, SHA256: workerFixtureHash},
		{Bucket: workerFixtureBucket, ContentType: "image/png", SizeBytes: 3, SHA256: strings.ToUpper(workerFixtureHash)},
	} {
		if intent, err := store.PrepareWorkerUpload(t.Context(), lease, bad); !errors.Is(err, ErrInvalidFile) || intent.ID != "" {
			t.Fatalf("invalid prepare exposed coordinates: %#v, %v", intent, err)
		}
	}
	if _, err := store.GetWorkerUpload(t.Context(), lease, "noncanonical"); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("noncanonical intent read: %v", err)
	}
	badLease := lease
	badLease.AttemptNo = 0
	if _, err := store.CommitWorkerUpload(t.Context(), badLease, workerFixtureIntent); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("invalid attempt commit: %v", err)
	}

	now := time.Unix(1000, 0).UTC()
	steps := workerFixtureStart(now, now.Add(time.Minute))
	// 一旦质检来源发现租约已被替换，禁止读取任务或任何对象意图坐标。
	steps[1].rows[0][4] = "replaced-token"
	stale := NewPostgresStore(newReconciliationBatch21(t, append(steps[:2], reconciliationBatch21Step{kind: "rollback"})).pool)
	if intent, err := stale.GetWorkerUpload(t.Context(), lease, workerFixtureIntent); !errors.Is(err, ErrConflict) || intent.ID != "" {
		t.Fatalf("stale worker received coordinates: %#v, %v", intent, err)
	}
}

func TestCommitWorkerUploadGuardsDeduplicatedObjectAndRollsBackOnExpiry(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	expires := now.Add(30 * time.Second)
	const reusedKey = "tenant/fixture/worker-upload/other.png"
	for _, tc := range []struct {
		name      string
		lock      bool
		finalTime time.Time
		want      error
	}{
		{"busy reused object prevents commit", false, now, ErrUploadReceiptObjectBusy},
		{"lease expires while insertion waits", true, expires, ErrConflict},
		{"reused asset committed", true, now, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := append(workerFixtureStart(now, now.Add(time.Minute)),
				workerFixtureQuery("AND attempt_no=$5 FOR UPDATE", []any{workerFixtureTenant, workerFixtureIntent, workerFixtureRun, workerFixtureTask, int64(2)}, workerFixtureIntentRow("pending", "", workerFixtureToken, expires)...),
				workerFixtureQuery("SELECT clock_timestamp()", nil, now),
				workerFixtureQuery("ON CONFLICT DO NOTHING", []any{workerFixtureIntent, workerFixtureTenant, workerFixtureSchool, workerFixtureExam, workerFixtureSubmission, normalizedWorkerOwner,
					workerFixturePage, "image/png", int64(3), workerFixtureHash, workerFixtureBucket, workerFixtureKey, workerFixtureActor}),
				workerFixtureLookupAsset(true), workerFixtureQuery("FROM file_asset WHERE tenant_id=$1::uuid AND owner_type=$2", []any{workerFixtureTenant, normalizedWorkerOwner, workerFixturePage, workerFixtureHash},
					workerFixtureAssetRow(workerFixtureExisting, reusedKey, now)...),
				workerFixtureQuery("pg_try_advisory_xact_lock", []any{workerFixtureTenant, workerFixtureExisting}, tc.lock))
			if tc.lock {
				steps = append(steps, workerFixtureQuery("JOIN file_asset alias USING", []any{workerFixtureTenant, workerFixtureExisting}, false),
					workerFixtureQuery("SELECT clock_timestamp()", nil, tc.finalTime))
			}
			if tc.want == nil {
				steps = append(steps, reconciliationBatch21Step{kind: "exec", fragment: "SET status='committed',file_asset_id=$3::uuid", affected: 1,
					args: []any{workerFixtureTenant, workerFixtureIntent, workerFixtureExisting}}, reconciliationBatch21Step{kind: "commit"})
			} else {
				steps = append(steps, reconciliationBatch21Step{kind: "rollback"})
			}
			store := NewPostgresStore(newReconciliationBatch21(t, steps).pool)
			asset, err := store.CommitWorkerUpload(t.Context(), workerFixtureLease(), workerFixtureIntent)
			if !errors.Is(err, tc.want) || (tc.want == nil && (asset.ID != workerFixtureExisting || asset.StorageKey != reusedKey)) || (tc.want != nil && asset.ID != "") {
				t.Fatalf("commit = %#v, %v; want error %v", asset, err, tc.want)
			}
		})
	}
}
