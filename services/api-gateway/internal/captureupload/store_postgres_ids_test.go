package captureupload

import (
	"errors"
	"testing"
)

func TestPostgresUploadFiltersPreserveCanonicalIDBoundaries(t *testing.T) {
	const canonical = "19adb5ac-ea39-485e-91df-67d1a10e8392"
	if !isCanonicalUploadID(canonical) {
		t.Fatal("a canonical UUID must reach the indexed lookup")
	}
	// 使用空数据库验证无匹配的 ID 在打开事务、读取分块或写入回执之前被拦截。
	store := NewPostgresStore(nil)
	ctx := t.Context()
	for _, id := range []string{
		"", "not-a-uuid", "19ADB5AC-EA39-485E-91DF-67D1A10E8392", "19adb5acea39485e91df67d1a10e8392",
	} {
		t.Run(id, func(t *testing.T) {
			if _, _, err := store.Init(ctx, canonical, "", InitInput{BatchID: id, ExamID: canonical}, 1); !errors.Is(err, ErrNotFound) {
				t.Fatalf("malformed batch ID: %v", err)
			}
			if _, _, err := store.Init(ctx, canonical, "", InitInput{BatchID: canonical, ExamID: id}, 1); !errors.Is(err, ErrNotFound) {
				t.Fatalf("malformed exam ID: %v", err)
			}
			if _, err := store.Get(ctx, canonical, id); !errors.Is(err, ErrNotFound) {
				t.Fatalf("get: %v", err)
			}
			if _, err := store.AppendChunk(ctx, canonical, id, ChunkInput{}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("append: %v", err)
			}
			if _, _, err := store.BeginComplete(ctx, canonical, id); !errors.Is(err, ErrNotFound) {
				t.Fatalf("begin complete: %v", err)
			}
			if err := store.ReadChunks(ctx, canonical, id, func([]byte) error {
				t.Fatal("invalid ID reached the chunk consumer")
				return nil
			}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("read: %v", err)
			}
			if _, err := store.Complete(ctx, canonical, id, canonical, canonical, canonical); !errors.Is(err, ErrConflict) {
				t.Fatalf("complete: %v", err)
			}
			if err := store.Fail(ctx, canonical, id, "fixture", canonical); !errors.Is(err, ErrConflict) {
				t.Fatalf("fail: %v", err)
			}
			if err := store.Resume(ctx, canonical, id, "fixture", canonical); !errors.Is(err, ErrConflict) {
				t.Fatalf("resume: %v", err)
			}
		})
	}
}
