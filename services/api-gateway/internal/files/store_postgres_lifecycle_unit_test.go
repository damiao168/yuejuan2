package files

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

const (
	lifecycleTenant = "aaaaaaaa-0000-4000-8000-000000000001"
	lifecycleAsset  = "bbbbbbbb-0000-4000-8000-000000000001"
	lifecycleActor  = "cccccccc-0000-4000-8000-000000000001"
	lifecycleSchool = "dddddddd-0000-4000-8000-000000000001"
)

func lifecycleFixtureAsset() FileAsset {
	return FileAsset{ID: lifecycleAsset, TenantID: lifecycleTenant, OwnerType: "generic", OriginalName: "source.pdf",
		ContentType: "application/pdf", SizeBytes: 10, HashSHA256: "fixture-hash", StorageBucket: "private-files",
		StorageKey: "tenant/" + lifecycleTenant + "/source.pdf", Visibility: "private", UploadedBy: lifecycleActor,
		Lifecycle: LifecycleActive, Revision: 7, CreatedAt: time.Unix(1, 0).UTC()}
}

func lifecycleAssetRow(a FileAsset, includeStudent bool) []driver.Value {
	row := []driver.Value{a.ID, a.TenantID, a.SchoolID, a.ExamID, a.SubmissionID, a.OwnerType, a.OwnerID, a.OriginalName,
		a.ContentType, a.SizeBytes, a.HashSHA256, a.StorageBucket, a.StorageKey, a.Visibility, a.UploadedBy, a.Lifecycle,
		a.Revision, a.LastError, int64(a.DeleteAttempts), a.LastErrorAt, a.RetentionUntil, a.LegalHold, a.VerifiedAt, a.CreatedAt}
	if includeStudent {
		return append(row, a.StudentID)
	}
	return row
}

func TestPostgresAssetCreationKeepsDuplicateAndPendingSemantics(t *testing.T) {
	asset := lifecycleFixtureAsset()
	input := CreateAssetInput{TenantID: asset.TenantID, OwnerType: asset.OwnerType, OriginalName: asset.OriginalName,
		ContentType: asset.ContentType, SizeBytes: asset.SizeBytes, HashSHA256: asset.HashSHA256, StorageBucket: asset.StorageBucket,
		StorageKey: asset.StorageKey, Visibility: asset.Visibility, UploadedBy: asset.UploadedBy}
	lookup := reconciliationBatch21Step{kind: "query", fragment: "AND hash_sha256 = $4", columns: 25,
		args: []any{asset.TenantID, asset.OwnerType, nil, asset.HashSHA256}}
	t.Run("existing object is returned without insert", func(t *testing.T) {
		duplicate := lookup
		duplicate.rows = [][]driver.Value{lifecycleAssetRow(asset, true)}
		store := NewPostgresStore(newReconciliationBatch21(t, []reconciliationBatch21Step{duplicate}).pool)
		got, err := store.Create(t.Context(), input)
		if !errors.Is(err, ErrDuplicateFile) || got.ID != asset.ID || got.StorageKey != asset.StorageKey {
			t.Fatalf("duplicate creation got=%#v err=%v", got, err)
		}
	})
	t.Run("lookup failure prevents a write", func(t *testing.T) {
		fault := errors.New("duplicate lookup unavailable")
		broken := lookup
		broken.err = fault
		store := NewPostgresStore(newReconciliationBatch21(t, []reconciliationBatch21Step{broken}).pool)
		if got, err := store.Create(t.Context(), input); !errors.Is(err, fault) || got.ID != "" {
			t.Fatalf("failed duplicate lookup got=%#v err=%v", got, err)
		}
	})
	t.Run("new upload remains pending", func(t *testing.T) {
		pending := asset
		pending.Lifecycle = LifecyclePendingUpload
		store := NewPostgresStore(newReconciliationBatch21(t, []reconciliationBatch21Step{lookup, {
			kind: "query", fragment: "INSERT INTO file_asset", columns: 24, rows: [][]driver.Value{lifecycleAssetRow(pending, false)},
			args: []any{asset.TenantID, "", "", "", asset.OwnerType, "", asset.OriginalName, asset.ContentType, asset.SizeBytes,
				asset.HashSHA256, asset.StorageBucket, asset.StorageKey, asset.Visibility, asset.UploadedBy, LifecyclePendingUpload},
		}}).pool)
		got, err := store.CreatePending(t.Context(), input)
		if err != nil || got.ID != asset.ID || got.Lifecycle != LifecyclePendingUpload {
			t.Fatalf("new upload got=%#v err=%v", got, err)
		}
	})
}

func TestPostgresFileScopedReadCombinesAssetAndQuestionBankAuthorization(t *testing.T) {
	asset := lifecycleFixtureAsset()
	scope := auth.AccessScope{TenantID: asset.TenantID, ActorID: asset.UploadedBy, TenantWide: true}
	assetRead := reconciliationBatch21Step{kind: "query", fragment: "WHERE tenant_id=$1 AND id=$2::uuid", columns: 25,
		args: []any{asset.TenantID, asset.ID}, rows: [][]driver.Value{lifecycleAssetRow(asset, true)}}
	bankRead := reconciliationBatch21Step{kind: "query", fragment: "question_bank_actor_has_action", columns: 1,
		args: []any{scope.TenantID, asset.ID, scope.ActorID}}
	t.Run("bank denial overrides tenant scope", func(t *testing.T) {
		denied := bankRead
		denied.rows = [][]driver.Value{{false}}
		store := NewPostgresStore(newReconciliationBatch21(t, []reconciliationBatch21Step{assetRead, denied}).pool)
		if got, err := store.GetScoped(t.Context(), scope, asset.ID); !errors.Is(err, ErrForbidden) || got.ID != "" {
			t.Fatalf("denied scoped read got=%#v err=%v", got, err)
		}
	})
	t.Run("another student's restricted file", func(t *testing.T) {
		studentScope := auth.AccessScope{TenantID: asset.TenantID, StudentID: "different-student"}
		restricted := asset
		restricted.StudentID = "asset-student"
		row := assetRead
		row.rows = [][]driver.Value{lifecycleAssetRow(restricted, true)}
		store := NewPostgresStore(newReconciliationBatch21(t, []reconciliationBatch21Step{row}).pool)
		if _, err := store.GetScoped(t.Context(), studentScope, asset.ID); !errors.Is(err, ErrForbidden) {
			t.Fatalf("foreign student file returned %v", err)
		}
	})
	t.Run("ACL and shared lock use one connection", func(t *testing.T) {
		locked := assetRead
		locked.fragment = "FOR SHARE"
		allowed := bankRead
		allowed.rows = [][]driver.Value{{true}}
		pool := newReconciliationBatch21(t, []reconciliationBatch21Step{{kind: "begin"}, locked, allowed, {kind: "commit"}}).pool
		pool.SetMaxOpenConns(1)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		got, err := NewPostgresStore(pool).GetScopedTx(ctx, tx, scope, asset.ID)
		if err != nil || got.ID != asset.ID || got.Revision != asset.Revision {
			t.Fatalf("scoped transaction read got=%#v err=%v", got, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPostgresFileBeginDeleteChecksProtectionInsideObjectLock(t *testing.T) {
	asset := lifecycleFixtureAsset()
	scope := auth.AccessScope{TenantID: asset.TenantID, ActorID: lifecycleActor, TenantWide: true}
	boundScope := auth.AccessScope{TenantID: asset.TenantID, ActorID: lifecycleActor, FileIDs: []string{asset.ID}}
	const pinnedSQL = "OR edugrade_file_asset_referenced"
	commitFault := errors.New("commit refused")
	future := time.Date(9999, time.January, 1, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name      string
		change    func(*FileAsset)
		needed    int64
		bound     bool
		checkPin  bool
		pinned    bool
		commit    bool
		commitErr error
		wantErr   error
	}{
		{name: "stale revision", needed: 6, wantErr: ErrConflict},
		{name: "protected exam evidence", needed: 7, change: func(a *FileAsset) { a.OwnerType = "capture_batch" }, wantErr: ErrForbidden},
		{name: "reader lacks school management", needed: 7, change: func(a *FileAsset) { a.SchoolID = lifecycleSchool }, bound: true, wantErr: ErrForbidden},
		{name: "reference pinned", needed: 7, checkPin: true, pinned: true, wantErr: ErrForbidden},
		{name: "legal hold", needed: 7, change: func(a *FileAsset) { a.LegalHold = true }, checkPin: true, wantErr: ErrForbidden},
		{name: "active retention period", needed: 7, change: func(a *FileAsset) { a.RetentionUntil = &future }, checkPin: true, wantErr: ErrForbidden},
		{name: "pending delete confirmed", needed: 7, checkPin: true, commit: true},
		{name: "pending delete commit failure", needed: 7, checkPin: true, commit: true, commitErr: commitFault, wantErr: commitFault},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := asset
			if test.change != nil {
				test.change(&candidate)
			}
			caller := scope
			if test.bound {
				caller = boundScope
			}
			steps := []reconciliationBatch21Step{
				{kind: "begin"},
				{kind: "query", fragment: "SELECT storage_bucket,storage_key", args: []any{asset.TenantID, asset.ID},
					columns: 2, rows: [][]driver.Value{{asset.StorageBucket, asset.StorageKey}}},
				{kind: "exec", fragment: "pg_advisory_xact_lock", args: []any{asset.StorageBucket + ":" + asset.StorageKey}},
				{kind: "query", fragment: "FOR UPDATE", args: []any{asset.TenantID, asset.ID}, columns: 25,
					rows: [][]driver.Value{lifecycleAssetRow(candidate, true)}},
				{kind: "query", fragment: "question_bank_actor_has_action", args: []any{asset.TenantID, asset.ID, caller.ActorID},
					columns: 1, rows: [][]driver.Value{{true}}},
			}
			if test.checkPin {
				steps = append(steps, reconciliationBatch21Step{kind: "query", fragment: pinnedSQL, columns: 1,
					args: []any{asset.TenantID, asset.ID, asset.StorageBucket, asset.StorageKey}, rows: [][]driver.Value{{test.pinned}}})
			}
			if test.commit {
				pending := asset
				pending.Lifecycle, pending.Revision = LifecyclePendingDelete, asset.Revision+1
				steps = append(steps, reconciliationBatch21Step{kind: "query", fragment: "SET lifecycle_status='pending_delete'",
					args: []any{asset.TenantID, asset.ID, test.needed}, columns: 24, rows: [][]driver.Value{lifecycleAssetRow(pending, false)}},
					reconciliationBatch21Step{kind: "commit", err: test.commitErr})
			} else {
				steps = append(steps, reconciliationBatch21Step{kind: "rollback"})
			}
			got, err := NewPostgresStore(newReconciliationBatch21(t, steps).pool).BeginDelete(t.Context(), caller, asset.ID, test.needed)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("begin delete got=%#v err=%v, want %v", got, err, test.wantErr)
			}
			if test.wantErr == nil {
				if got.ID != asset.ID || got.Lifecycle != LifecyclePendingDelete || got.Revision != asset.Revision+1 {
					t.Fatalf("unexpected pending deletion %#v", got)
				}
			} else if got.ID != "" {
				t.Fatalf("rejected deletion returned changed asset %#v", got)
			}
		})
	}
}

func TestPostgresFileTransitionsCompareRevisionAndSourceState(t *testing.T) {
	asset := lifecycleFixtureAsset()
	for _, test := range []struct {
		name    string
		to      string
		from    []string
		detail  string
		deleted bool
		apply   func(*PostgresStore, context.Context) (FileAsset, error)
	}{
		{"activate verified upload", LifecycleActive, []string{LifecyclePendingUpload, LifecycleUploadFailed}, "", false,
			func(s *PostgresStore, ctx context.Context) (FileAsset, error) {
				return s.Activate(ctx, asset.TenantID, asset.ID, asset.Revision)
			}},
		{"recover missing", LifecycleActive, []string{LifecycleMissingObject}, "", false,
			func(s *PostgresStore, ctx context.Context) (FileAsset, error) {
				return s.RecoverMissing(ctx, asset.TenantID, asset.ID, asset.Revision)
			}},
		{"mark missing", LifecycleMissingObject, []string{LifecycleActive}, "object_missing", false,
			func(s *PostgresStore, ctx context.Context) (FileAsset, error) {
				return s.MarkMissing(ctx, asset.TenantID, asset.ID, asset.Revision)
			}},
		{"mark upload failed", LifecycleUploadFailed, []string{LifecyclePendingUpload}, "upload failed", false,
			func(s *PostgresStore, ctx context.Context) (FileAsset, error) {
				return s.MarkUploadFailed(ctx, asset.TenantID, asset.ID, asset.Revision, "upload failed")
			}},
		{"complete delete", LifecycleDeleted, []string{LifecyclePendingDelete}, "", true,
			func(s *PostgresStore, ctx context.Context) (FileAsset, error) {
				return s.CompleteDelete(ctx, asset.TenantID, asset.ID, asset.Revision)
			}},
		{"mark delete failed", LifecycleDeleteFailed, []string{LifecyclePendingDelete}, "delete failed", false,
			func(s *PostgresStore, ctx context.Context) (FileAsset, error) {
				return s.MarkDeleteFailed(ctx, asset.TenantID, asset.ID, asset.Revision, "delete failed")
			}},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := asset
			changed.Lifecycle, changed.Revision, changed.LastError = test.to, asset.Revision+1, test.detail
			args := []any{asset.TenantID, asset.ID, asset.Revision, test.to, test.detail, test.deleted}
			for _, state := range test.from {
				args = append(args, state)
			}
			step := reconciliationBatch21Step{kind: "query", fragment: "AND lifecycle_status IN ($7", args: args,
				columns: 24, rows: [][]driver.Value{lifecycleAssetRow(changed, false)}}
			got, err := test.apply(NewPostgresStore(newReconciliationBatch21(t, []reconciliationBatch21Step{step}).pool), t.Context())
			if err != nil || got.ID != changed.ID || got.Lifecycle != changed.Lifecycle || got.Revision != changed.Revision || got.LastError != changed.LastError {
				t.Fatalf("transition got=%#v err=%v", got, err)
			}
		})
	}
	for _, exists := range []bool{false, true} {
		store := NewPostgresStore(newReconciliationBatch21(t, []reconciliationBatch21Step{
			{kind: "query", fragment: "AND lifecycle_status IN ($7", columns: 24},
			{kind: "query", fragment: "SELECT EXISTS", args: []any{asset.TenantID, asset.ID}, columns: 1, rows: [][]driver.Value{{exists}}},
		}).pool)
		want := ErrNotFound
		if exists {
			want = ErrConflict
		}
		got, err := store.CompleteDelete(t.Context(), asset.TenantID, asset.ID, asset.Revision-1)
		if !errors.Is(err, want) || got.ID != "" {
			t.Fatalf("transition conflict exists=%v got=%#v err=%v, want %v", exists, got, err, want)
		}
	}
}
