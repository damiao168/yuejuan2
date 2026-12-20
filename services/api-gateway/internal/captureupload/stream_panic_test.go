package captureupload

import (
	"context"
	"errors"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/safego"
)

type panickingChunkStore struct{ Store }

func (s panickingChunkStore) ReadChunks(_ context.Context, _, _ string, write func([]byte) error) error {
	if err := write([]byte("partial")); err != nil {
		return err
	}
	panic("chunk reader test")
}

func TestChunkReaderPanicAbortsObjectPut(t *testing.T) {
	objects := files.NewMemoryObjectStorage()
	var reported string
	service := NewService(panickingChunkStore{}, nil, nil, objects, config.FileConfig{}).
		WithPanicReporter(func(_ context.Context, name string, _ string) { reported = name })
	asset := files.FileAsset{StorageBucket: "fixture", StorageKey: "raw.pdf", SizeBytes: 100}
	if err := service.streamToObject(t.Context(), Session{}, asset); !errors.Is(err, safego.ErrPanic) {
		t.Fatalf("stream error = %v", err)
	}
	if reported != "capture_upload_stream" {
		t.Fatalf("panic reporter received %q", reported)
	}
	object, err := objects.Get(t.Context(), asset.StorageBucket, asset.StorageKey)
	if err == nil {
		_ = object.Close()
		t.Fatal("incomplete object became readable")
	}
}
