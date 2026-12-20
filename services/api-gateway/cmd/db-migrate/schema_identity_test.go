package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"testing/fstest"
)

func TestSchemaIdentityUsesLatestMigrationBytes(t *testing.T) {
	const filename = "000102_add_column.sql"
	sql := []byte("ALTER TABLE fixture ADD COLUMN detail text;\r\n")
	files := fstest.MapFS{
		"000101_prepare.sql": {Data: []byte("CREATE TABLE fixture(id integer);\n")},
		filename:             {Data: sql},
	}
	var output bytes.Buffer
	if err := printSchemaIdentity(&output, files, true); err != nil {
		t.Fatal(err)
	}
	var receipt map[string]string
	if err := json.Unmarshal(output.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	// 回执对实际嵌入字节计算摘要，换行也属于 SQL 文件的一部分。
	if len(receipt) != 2 || receipt["filename"] != filename || receipt["sha256"] != fmt.Sprintf("%x", sha256.Sum256(sql)) {
		t.Fatalf("unexpected schema identity: %s", output.Bytes())
	}
	output.Reset()
	if err := printSchemaIdentity(&output, files, false); err != nil {
		t.Fatal(err)
	}
	if output.String() != "000102\n" {
		t.Fatalf("unexpected legacy schema version: %q", output.String())
	}
}

func TestSchemaIdentityRejectsAmbiguousMigrationPlan(t *testing.T) {
	files := fstest.MapFS{
		"000101_first.sql":  {},
		"000101_second.sql": {},
		"000102_latest.sql": {},
	}
	if err := printSchemaIdentity(io.Discard, files, true); err == nil {
		t.Fatal("migration receipt accepted two files in an earlier schema version")
	}
}
