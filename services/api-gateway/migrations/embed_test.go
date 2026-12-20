package migrations

import (
	"bytes"
	"io/fs"
	"os"
	"slices"
	"testing"
)

func TestEmbeddedReleaseIncludesEveryMigrationAndBaseline(t *testing.T) {
	// PostgreSQL 测试执行嵌入的计划。与磁盘迁移清单核对，才能发现计划本身漏掉的文件。
	source := os.DirFS(".")
	disk, err := fs.Glob(source, "*.sql")
	if err != nil || len(disk) == 0 {
		t.Fatalf("could not discover source migrations: %v", err)
	}
	embedded, err := fs.Glob(Files, "*.sql")
	if err != nil || !slices.Equal(embedded, disk) {
		t.Fatalf("embedded and source migration lists differ: embedded=%v source=%v error=%v", embedded, disk, err)
	}

	const baseline = "baseline/000020_fingerprint.sql"
	want, err := fs.ReadFile(source, baseline)
	if err != nil || len(want) == 0 {
		t.Fatalf("could not read source baseline fingerprint: %v", err)
	}
	got, err := fs.ReadFile(Files, baseline)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("embedded baseline fingerprint differs from the source: %v", err)
	}
}
