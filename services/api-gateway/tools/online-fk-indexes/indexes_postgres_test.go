package main

import (
	"context"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func postgresIndexFixtureConfig(t *testing.T) *pgx.ConnConfig {
	t.Helper()
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("EDUGRADE_REQUIRE_PG_TESTS") == "1" {
			t.Fatal("the required PostgreSQL fixture is missing")
		}
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil || !regexp.MustCompile(`^edugrade_ci_shared_[a-f0-9]{32}_test$`).MatchString(config.Database) {
		t.Fatal("online index test requires the disposable CI database")
	}
	return config
}

func TestPostgresOnlineForeignKeyIndexes(t *testing.T) {
	config := postgresIndexFixtureConfig(t)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	connect := func() *pgx.Conn {
		t.Helper()
		conn, err := pgx.ConnectConfig(ctx, config.Copy())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		return conn
	}
	observer, runner, writer := connect(), connect(), connect()
	// 先用迁移后的业务表核对约束。建索引及写入只进入当前测试的独立 schema。
	for _, spec := range coreIndexes {
		if err := checkForeignKey(ctx, observer, "public", spec); err != nil {
			t.Fatalf("%s: %v", spec.name, err)
		}
	}
	schema := "fk_online_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	exec := func(conn *pgx.Conn, sql string) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(observer, `CREATE SCHEMA `+quoted)
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := observer.Exec(cleanupCtx, `DROP SCHEMA `+quoted+` CASCADE`); err != nil {
			t.Error(err)
		}
	})
	parent := quoted + `.parent`
	exec(observer, `CREATE TABLE `+parent+` (id int PRIMARY KEY, tenant_id int NOT NULL, UNIQUE(tenant_id,id))`)
	exec(observer, `INSERT INTO `+parent+` VALUES(1,10)`)
	for _, spec := range coreIndexes {
		first := pgx.Identifier{spec.columns[0]}.Sanitize()
		declaration := first + ` int REFERENCES ` + parent + `(id), tenant_id int`
		if len(spec.columns) == 2 {
			declaration += `, FOREIGN KEY (tenant_id, ` + first + `) REFERENCES ` + parent + `(tenant_id,id)`
		}
		exec(observer, `CREATE TABLE `+pgx.Identifier{schema, spec.table}.Sanitize()+` (`+declaration+`)`)
	}
	assertState := func(spec indexSpec, want indexState) {
		t.Helper()
		if state, err := inspectIndex(ctx, observer, schema, spec); err != nil || state != want {
			t.Fatalf("%s = %s, want %s (err=%v)", spec.name, state, want, err)
		}
	}
	first, second := coreIndexes[0], coreIndexes[1]
	if err := runBatch(ctx, observer, schema, coreIndexes, false, io.Discard); err == nil {
		t.Fatal("check accepted missing indexes")
	}
	exec(observer, `CREATE INDEX `+pgx.Identifier{second.name}.Sanitize()+` ON `+pgx.Identifier{schema, second.table}.Sanitize()+` (tenant_id)`)
	if err := runBatch(ctx, observer, schema, coreIndexes, true, io.Discard); err == nil || !strings.Contains(err.Error(), "name_conflict") {
		t.Fatalf("incorrect index should stop the entire batch: %v", err)
	}
	assertState(first, indexMissing)
	assertState(second, indexConflict)
	exec(observer, `DROP INDEX `+pgx.Identifier{schema, second.name}.Sanitize())

	// 让真正的并发建索引等待已存在的写事务。等待期间另一个连接仍能写同一张表。
	blocking, err := writer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocking.Rollback(context.Background())
	insert := `INSERT INTO ` + pgx.Identifier{schema, first.table}.Sanitize() + ` VALUES(1,10)`
	if _, err := blocking.Exec(ctx, insert); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	runnerPID := runner.PgConn().PID()
	go func() {
		defer close(result)
		result <- runBatch(ctx, runner, schema, coreIndexes, true, io.Discard)
	}()
	defer func() {
		cancel()
		<-result
	}()
	waitCtx, endWait := context.WithTimeout(ctx, 4*time.Second)
	defer endWait()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	waiting := false
	for !waiting {
		select {
		case err := <-result:
			t.Fatalf("concurrent build ended before the writer released its transaction: %v", err)
		case <-waitCtx.Done():
			t.Fatal("concurrent build did not publish its invalid in-progress index")
		case <-ticker.C:
			state, err := inspectIndex(waitCtx, observer, schema, first)
			if err != nil {
				t.Fatal(err)
			}
			waiting = state == indexInvalid
		}
	}
	if err := runBatch(ctx, observer, schema, coreIndexes, true, io.Discard); err == nil || !strings.Contains(err.Error(), "another index batch") {
		t.Fatalf("a second batch must yield to the migration lock: %v", err)
	}
	writeCtx, endWrite := context.WithTimeout(ctx, time.Second)
	defer endWrite()
	if _, err := observer.Exec(writeCtx, insert); err != nil {
		t.Fatalf("concurrent index build blocked an unrelated writer: %v", err)
	}
	var canceled bool
	if err := observer.QueryRow(ctx, `SELECT pg_cancel_backend($1)`, runnerPID).Scan(&canceled); err != nil || !canceled {
		t.Fatalf("interrupt test index build: canceled=%v %v", canceled, err)
	}
	if err := <-result; err == nil {
		t.Fatal("the interrupted batch reported success")
	}
	if err := blocking.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	assertState(first, indexInvalid)
	assertState(second, indexMissing)
	assertSuccess := func(apply bool) {
		t.Helper()
		if err := runBatch(ctx, runner, schema, coreIndexes, apply, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	assertSuccess(true)
	assertSuccess(false)
	var count int
	if err := observer.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{schema, first.table}.Sanitize()).Scan(&count); err != nil || count != 2 {
		t.Fatalf("committed writes after retry: %d, %v", count, err)
	}
	readOID := func() uint32 {
		t.Helper()
		var oid uint32
		if err := observer.QueryRow(ctx, `SELECT to_regclass($1)::oid`, pgx.Identifier{schema, first.name}.Sanitize()).Scan(&oid); err != nil {
			t.Fatal(err)
		}
		return oid
	}
	before := readOID()
	assertSuccess(true)
	if after := readOID(); after != before {
		t.Fatalf("idempotent rerun rebuilt a valid index: %d -> %d", before, after)
	}
}
