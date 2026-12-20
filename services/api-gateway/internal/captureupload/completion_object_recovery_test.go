package captureupload

import (
	"context"
	"errors"
	"io"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/files"
)

type completionObjectProbe struct {
	files.ObjectStorage
	puts, checks int
	verify       func(context.Context, files.FileAsset) (bool, error)
}

func (s *completionObjectProbe) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	s.puts++
	if err := s.ObjectStorage.Put(ctx, bucket, key, body, size, contentType); err != nil {
		return err
	}
	if s.puts == 1 {
		return errors.New("stored object but response was lost")
	}
	return nil
}

func (s *completionObjectProbe) VerifyExistingUpload(ctx context.Context, asset files.FileAsset) (bool, error) {
	s.checks++
	return s.verify(ctx, asset)
}

func TestCompletionReconcilesAmbiguousObjectWrite(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mismatch  bool
		verifyErr error
		takeover  bool
		wantErr   error
		wantPuts  int
	}{
		{name: "matching object avoids another put", wantPuts: 1},
		{name: "mismatched object uses saved chunks", mismatch: true, wantPuts: 2},
		{name: "unavailable storage leaves retry possible", verifyErr: errors.New("head denied"), wantErr: ErrStorage, wantPuts: 1},
		{name: "resumed completion rejects stale verifier", takeover: true, wantErr: ErrConflict, wantPuts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, service, captures, _, objects, batch := newTestService(t)
			id, input := readyCompletion(t, service, batch)
			probe := &completionObjectProbe{ObjectStorage: objects}
			service.objects = probe
			complete := CompleteInput{SHA256: input.SHA256}
			if _, err := service.Complete(ctx, testTenant, testActor, id, complete); !errors.Is(err, ErrStorage) || probe.checks != 0 {
				t.Fatalf("initial ambiguous write: checks=%d err=%v", probe.checks, err)
			}
			pending, found, err := service.fileStore.FindDuplicate(ctx, testTenant, "capture_batch", batch, input.SHA256)
			if err != nil || !found || pending.Lifecycle != files.LifecycleUploadFailed {
				t.Fatalf("first write should leave a retryable asset: %+v %v", pending, err)
			}
			if tc.mismatch {
				if err := objects.Remove(ctx, pending.StorageBucket, pending.StorageKey); err != nil {
					t.Fatal(err)
				}
			}
			probe.verify = func(ctx context.Context, asset files.FileAsset) (bool, error) {
				if asset.ID != pending.ID || asset.StorageKey != pending.StorageKey ||
					asset.SizeBytes != input.Size || asset.HashSHA256 != input.SHA256 {
					t.Fatalf("verification used an unexpected asset: %+v", asset)
				}
				if tc.takeover {
					current, err := service.store.Get(ctx, testTenant, id)
					if err != nil {
						t.Fatal(err)
					}
					// 模拟核验期间由当前持有者恢复会话。旧请求返回后不得激活文件。
					if err := service.store.Resume(ctx, testTenant, id, "synthetic_resume", current.CompletionToken); err != nil {
						t.Fatal(err)
					}
				}
				if tc.verifyErr != nil || tc.mismatch {
					return false, tc.verifyErr
				}
				stored, err := objects.Get(ctx, asset.StorageBucket, asset.StorageKey)
				if err != nil {
					return false, err
				}
				defer stored.Close()
				raw, err := io.ReadAll(stored)
				return err == nil && int64(len(raw)) == asset.SizeBytes && sha256Hex(raw) == asset.HashSHA256, err
			}
			result, err := service.Complete(ctx, testTenant, testActor, id, complete)
			if !errors.Is(err, tc.wantErr) || probe.puts != tc.wantPuts || probe.checks != 1 {
				t.Fatalf("retry: result=%+v puts=%d checks=%d err=%v", result, probe.puts, probe.checks, err)
			}
			registered, listErr := captures.ListFiles(ctx, testTenant, batch)
			if listErr != nil {
				t.Fatal(listErr)
			}
			if tc.wantErr != nil {
				current, err := service.store.Get(ctx, testTenant, id)
				if len(registered) != 0 || err != nil || current.Status != "uploading" || current.ConfirmedOffset != input.Size {
					t.Fatalf("failed check changed resumable state: %+v files=%+v err=%v", current, registered, err)
				}
				retained, found, err := service.fileStore.FindDuplicate(ctx, testTenant, "capture_batch", batch, input.SHA256)
				if err != nil || !found || retained.ID != pending.ID || retained.Lifecycle != files.LifecycleUploadFailed {
					t.Fatalf("failed check activated or replaced the asset: %+v %v", retained, err)
				}
				return
			}
			if result.Status != "completed" || result.FileAssetID != pending.ID || len(registered) != 1 {
				t.Fatalf("completed retry did not retain a single asset: %+v files=%+v", result, registered)
			}
		})
	}
}

type completionPutProbe struct {
	files.ObjectStorage
	afterPut func(context.Context) error
}

func (s completionPutProbe) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, contentType string) error {
	if err := s.ObjectStorage.Put(ctx, bucket, key, body, size, contentType); err != nil {
		return err
	}
	return s.afterPut(ctx)
}

func TestLegacyCompletionDoesNotChangeAssetAfterPutLeaseTakeover(t *testing.T) {
	for _, tc := range []struct {
		name   string
		putErr error
	}{
		{name: "object write acknowledged"},
		{name: "object response lost", putErr: errors.New("stored object response was lost")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, service, captures, assets, objects, batchID := newTestService(t)
			uploadID, input := readyCompletion(t, service, batchID)
			var replacement Session
			service.objects = completionPutProbe{ObjectStorage: objects, afterPut: func(ctx context.Context) error {
				// 对象已落盘，旧请求尚未得到写入结果，此时让另一个完成请求接管。
				current, err := service.store.Get(ctx, testTenant, uploadID)
				if err != nil || current.Status != "finalizing" || current.CompletionToken == "" {
					t.Fatalf("read original completion lease: %+v err=%v", current, err)
				}
				if err := service.store.Resume(ctx, testTenant, uploadID, "simulated_takeover", current.CompletionToken); err != nil {
					t.Fatalf("release original lease: %v", err)
				}
				var acquired bool
				replacement, acquired, err = service.store.BeginComplete(ctx, testTenant, uploadID)
				if err != nil || !acquired || replacement.CompletionToken == "" || replacement.CompletionToken == current.CompletionToken {
					t.Fatalf("replace completion lease: %+v acquired=%v err=%v", replacement, acquired, err)
				}
				return tc.putErr
			}}

			_, err := service.Complete(ctx, testTenant, testActor, uploadID, CompleteInput{SHA256: input.SHA256})
			if !errors.Is(err, ErrConflict) || (tc.putErr != nil && (!errors.Is(err, ErrStorage) || !errors.Is(err, tc.putErr))) {
				t.Errorf("stale completion error=%v want conflict preserving object write error %v", err, tc.putErr)
			}
			current, err := service.Get(ctx, testTenant, uploadID)
			if err != nil || current.Status != "finalizing" || current.CompletionToken != replacement.CompletionToken || current.ConfirmedOffset != input.Size {
				t.Errorf("stale completion changed the replacement session: %+v err=%v", current, err)
			}
			pending, found, err := assets.FindDuplicate(ctx, testTenant, "capture_batch", batchID, input.SHA256)
			if err != nil || !found || pending.Lifecycle != files.LifecyclePendingUpload {
				t.Errorf("stale completion changed the pending asset: %+v err=%v", pending, err)
			}
			if found {
				body, err := objects.Get(ctx, pending.StorageBucket, pending.StorageKey)
				if err != nil {
					t.Fatal(err)
				}
				stored, readErr := io.ReadAll(body)
				closeErr := body.Close()
				if readErr != nil || closeErr != nil || int64(len(stored)) != input.Size || sha256Hex(stored) != input.SHA256 {
					t.Errorf("replacement lease lost the stored object: read=%v close=%v", readErr, closeErr)
				}
			}
			registered, err := captures.ListFiles(ctx, testTenant, batchID)
			if err != nil || len(registered) != 0 {
				t.Errorf("stale completion registered a capture file: %+v err=%v", registered, err)
			}
		})
	}
}

type uploadFailureAssetStore struct {
	files.LifecycleStore
	err error
}

func (s uploadFailureAssetStore) MarkUploadFailed(context.Context, string, string, int64, string) (files.FileAsset, error) {
	return files.FileAsset{}, s.err
}

type uploadFailureResumeStore struct {
	Store
	err error
}

func (s uploadFailureResumeStore) Resume(ctx context.Context, tenantID, id, code, token string) error {
	if code == "object_put_failed" {
		return s.err
	}
	return s.Store.Resume(ctx, tenantID, id, code, token)
}

func TestLegacyCompletionPreservesObjectAndRecoveryErrors(t *testing.T) {
	ctx, service, captures, assets, objects, batchID := newTestService(t)
	uploadID, input := readyCompletion(t, service, batchID)
	putErr := errors.New("stored object response was lost")
	assetErr := errors.New("failed to record asset failure")
	resumeErr := errors.New("failed to release completion lease")
	service.objects = completionPutProbe{ObjectStorage: objects, afterPut: func(context.Context) error { return putErr }}
	service.fileStore = uploadFailureAssetStore{LifecycleStore: assets, err: assetErr}
	service.store = uploadFailureResumeStore{Store: service.store, err: resumeErr}

	_, err := service.Complete(ctx, testTenant, testActor, uploadID, CompleteInput{SHA256: input.SHA256})
	for _, want := range []error{ErrStorage, putErr, assetErr, resumeErr} {
		if !errors.Is(err, want) {
			t.Errorf("complete error=%v did not preserve %v", err, want)
		}
	}
	// 显式失败记录不可用时，原有退出恢复仍可用自己的令牌保留已确认分块。
	current, err := service.Get(ctx, testTenant, uploadID)
	if err != nil || current.Status != "uploading" || current.ConfirmedOffset != input.Size {
		t.Fatalf("deferred recovery did not retain the confirmed upload: %+v err=%v", current, err)
	}
	registered, err := captures.ListFiles(ctx, testTenant, batchID)
	if err != nil || len(registered) != 0 {
		t.Fatalf("object write failure registered a capture file: %+v err=%v", registered, err)
	}
}
