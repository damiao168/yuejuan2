package processing

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

const presentationExamID = "10000000-0000-4000-8000-0000000000ab"

// 脚本驱动执行真实列表扫描路径，核对最少人员摘要的租户/学校与页号的考试边界；不替代真实 PostgreSQL 集成测试。
func TestPostgresExceptionListIncludesScopedReadableSummary(t *testing.T) {
	now := time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC)
	row := []driver.Value{"exception", presentationExamID, "page", "quality", "run", string(IssueLowImageQuality), "P1", true, "assigned", "teacher", []byte("{}"), now, now, nil, "", "", "", "张老师", "zhang", "00123", int64(2)}
	connector := exceptionPresentationConnector{t: t, row: row}
	db := sql.OpenDB(connector)
	defer db.Close()
	result, err := NewPostgresStore(db).ListExceptions(t.Context(), "tenant", ExceptionFilter{ExamID: presentationExamID})
	if err != nil || len(result.Exceptions) != 1 {
		t.Fatalf("list: %+v %v", result, err)
	}
	item := result.Exceptions[0]
	if item.AssignedToName != "张老师" || item.AssignedToUsername != "zhang" || item.CandidateNo != "00123" || item.PageNo != 2 || item.AssignedTo != "teacher" || result.ProjectedAt == nil {
		t.Fatalf("lost presentation or authority fields: %+v", result)
	}
}

type exceptionPresentationConnector struct {
	t       *testing.T
	row     []driver.Value
	summary *summaryCursorFailure
}

func (c exceptionPresentationConnector) Connect(context.Context) (driver.Conn, error) {
	return exceptionPresentationConn{c}, nil
}
func (c exceptionPresentationConnector) Driver() driver.Driver { return exceptionPresentationDriver{c} }

type exceptionPresentationDriver struct {
	config exceptionPresentationConnector
}

func (d exceptionPresentationDriver) Open(string) (driver.Conn, error) {
	return exceptionPresentationConn(d), nil
}

type exceptionPresentationConn struct {
	config exceptionPresentationConnector
}

func (exceptionPresentationConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected mutation")
}
func (exceptionPresentationConn) Close() error                             { return nil }
func (exceptionPresentationConn) CheckNamedValue(*driver.NamedValue) error { return nil }
func (c exceptionPresentationConn) Begin() (driver.Tx, error) {
	if c.config.summary != nil {
		return c.config.summary, nil
	}
	return nil, errors.New("unexpected mutation")
}
func (c exceptionPresentationConn) BeginTx(_ context.Context, options driver.TxOptions) (driver.Tx, error) {
	if !options.ReadOnly || options.Isolation != driver.IsolationLevel(sql.LevelRepeatableRead) {
		return nil, errors.New("unexpected transaction options")
	}
	return c.Begin()
}
func (c exceptionPresentationConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if len(args) < 2 || args[0].Value != "tenant" || args[1].Value != presentationExamID {
		return nil, errors.New("wrong tenant or exam arguments")
	}
	if c.config.summary != nil {
		return c.config.summary.query(query)
	}
	if strings.Contains(query, "MAX(projected_at)") {
		return &exceptionPresentationRows{rows: [][]driver.Value{{c.config.row[12]}}}, nil
	}
	for _, scope := range []string{"assignee.tenant_id=e.tenant_id", "assignee.id=e.assigned_to", "assignee.school_id=x.school_id", "assignee.deleted_at IS NULL", "page.tenant_id=e.tenant_id", "sub.tenant_id=page.tenant_id", "sub.exam_id=e.exam_id", "CASE WHEN sub.id IS NOT NULL THEN page.page_no", "WHERE e.tenant_id=$1::uuid"} {
		if !strings.Contains(query, scope) {
			return nil, fmt.Errorf("missing presentation scope %s", scope)
		}
	}
	return &exceptionPresentationRows{rows: [][]driver.Value{c.config.row}}, nil
}

type exceptionPresentationRows struct {
	rows      [][]driver.Value
	index     int
	cursorErr error
}

func (r *exceptionPresentationRows) Columns() []string {
	cols := make([]string, len(r.rows[0]))
	for i := range cols {
		cols[i] = fmt.Sprint(i)
	}
	return cols
}
func (*exceptionPresentationRows) Close() error { return nil }
func (r *exceptionPresentationRows) Next(dest []driver.Value) error {
	if r.index >= len(r.rows) {
		if r.cursorErr != nil {
			return r.cursorErr
		}
		return io.EOF
	}
	copy(dest, r.rows[r.index])
	r.index++
	return nil
}

func TestPostgresSummaryStopsAfterInterruptedStageCursor(t *testing.T) {
	failure := errors.New("stage count cursor interrupted")
	scenario := &summaryCursorFailure{err: failure}
	database := sql.OpenDB(exceptionPresentationConnector{summary: scenario})
	defer database.Close()
	result, err := NewPostgresStore(database).Summary(t.Context(), "tenant", presentationExamID)
	if !errors.Is(err, failure) || len(result.ByStage) != 0 || scenario.queries != 2 || !scenario.rolledBack {
		t.Fatalf("stage cursor failed without aborting the summary: result=%#v err=%v scenario=%#v", result, err, scenario)
	}
}

type summaryCursorFailure struct {
	err        error
	queries    int
	rolledBack bool
}

func (s *summaryCursorFailure) query(query string) (driver.Rows, error) {
	s.queries++
	if strings.Contains(query, "COUNT(*) FILTER") {
		return &exceptionPresentationRows{rows: [][]driver.Value{{int64(2), int64(1), int64(0), int64(1), time.Unix(1, 0)}}}, nil
	}
	if strings.Contains(query, "GROUP BY current_stage") {
		// 第一行可正常扫描，下一次 Next 才返回故障，刻意区分部分结果和空结果。
		return &exceptionPresentationRows{rows: [][]driver.Value{{"READY", int64(1)}}, cursorErr: s.err}, nil
	}
	return nil, errors.New("unexpected additional summary query")
}

func (s *summaryCursorFailure) Rollback() error { s.rolledBack = true; return nil }
func (*summaryCursorFailure) Commit() error     { return errors.New("incomplete summary committed") }
