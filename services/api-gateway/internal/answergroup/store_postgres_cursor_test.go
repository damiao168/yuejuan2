package answergroup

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

	"github.com/google/uuid"
)

type groupCursorStep struct {
	kind, fragment string
	columns        int
	rows           [][]driver.Value
	rowErr         error
}

// 在若干有效行之后注入 Next 错误，并记录是否继续写入或提交；不模拟真实数据库锁竞争。
type groupCursorScript struct {
	steps                 []groupCursorStep
	next, openRows        int
	committed, rolledBack bool
	unmatched             error
}

type groupCursorConnector struct{ script *groupCursorScript }

func (c groupCursorConnector) Connect(context.Context) (driver.Conn, error) {
	return &groupCursorConn{script: c.script}, nil
}
func (groupCursorConnector) Driver() driver.Driver { return groupCursorDriver{} }

type groupCursorDriver struct{}

func (groupCursorDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("use cursor test connector")
}

type groupCursorConn struct{ script *groupCursorScript }

func (*groupCursorConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepared statement")
}
func (*groupCursorConn) Close() error                { return nil }
func (c *groupCursorConn) Begin() (driver.Tx, error) { return c, nil }
func (c *groupCursorConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return c.Begin()
}
func (c *groupCursorConn) Commit() error   { c.script.committed = true; return nil }
func (c *groupCursorConn) Rollback() error { c.script.rolledBack = true; return nil }

func (c *groupCursorConn) take(kind, query string) (groupCursorStep, error) {
	s := c.script
	if s.openRows != 0 || s.next >= len(s.steps) {
		s.unmatched = fmt.Errorf("unexpected %s with %d open rows: %s", kind, s.openRows, query)
		return groupCursorStep{}, s.unmatched
	}
	step := s.steps[s.next]
	s.next++
	if step.kind != kind || !strings.Contains(query, step.fragment) {
		s.unmatched = fmt.Errorf("unexpected %s at step %d: %s", kind, s.next, query)
		return step, s.unmatched
	}
	return step, nil
}

func (c *groupCursorConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	step, err := c.take("query", query)
	if err != nil {
		return nil, err
	}
	c.script.openRows++
	return &groupCursorRows{script: c.script, step: step}, nil
}
func (c *groupCursorConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	_, err := c.take("exec", query)
	return driver.RowsAffected(1), err
}

type groupCursorRows struct {
	script *groupCursorScript
	step   groupCursorStep
	next   int
	closed bool
}

func (r *groupCursorRows) Columns() []string { return make([]string, r.step.columns) }
func (r *groupCursorRows) Close() error {
	if !r.closed {
		r.closed = true
		r.script.openRows--
	}
	return nil
}
func (r *groupCursorRows) Next(dest []driver.Value) error {
	if r.next == len(r.step.rows) {
		if r.step.rowErr != nil {
			return r.step.rowErr
		}
		return io.EOF
	}
	copy(dest, r.step.rows[r.next])
	r.next++
	return nil
}

func openGroupCursorStore(t *testing.T, steps []groupCursorStep) (*PostgresStore, *groupCursorScript) {
	t.Helper()
	script := &groupCursorScript{steps: steps}
	database := sql.OpenDB(groupCursorConnector{script: script})
	t.Cleanup(func() { _ = database.Close() })
	return NewPostgresStore(database, nil, DefaultPolicy()), script
}

func assertGroupCursorStopped(t *testing.T, script *groupCursorScript, rollback bool) {
	t.Helper()
	if script.unmatched != nil || script.next != len(script.steps) || script.openRows != 0 || script.committed || script.rolledBack != rollback {
		t.Fatalf("cursor failure did not stop subsequent work: %#v", script)
	}
}

func groupCursorLoadSteps(status, rollbackReference string) []groupCursorStep {
	now := time.Unix(1, 0).UTC()
	var confirmedAt any
	if status == StatusConfirmed {
		confirmedAt = now
	}
	return []groupCursorStep{
		{kind: "query", fragment: "FROM answer_group WHERE", columns: 14, rows: [][]driver.Value{{"group", "tenant", "exam", "question", "snapshot", DefaultAlgorithmVersion, "text-v1", int64(2), "submission", float64(1), status, int64(1), now, now}}},
		{kind: "query", fragment: "FROM answer_group_member member", columns: 11, rows: [][]driver.Value{{"submission", "segment", float64(1), float64(0), true, false, false, "hash", SampleAccepted, "actor", now}}},
		{kind: "query", fragment: "FROM answer_group_decision WHERE", columns: 12, rows: [][]driver.Value{{"decision", []byte(`{"score":2}`), []byte(`{}`), int64(1), int64(1), "actor", confirmedAt, int64(1), rollbackReference, nil, nil, ""}}},
	}
}

func TestPostgresGroupMemberCursorFailureStopsReadAndConfirmation(t *testing.T) {
	failure := errors.New("group members interrupted")
	for _, confirm := range []bool{false, true} {
		t.Run(fmt.Sprint(confirm), func(t *testing.T) {
			steps := groupCursorLoadSteps(StatusSampling, "")[:2]
			steps[1].rowErr = failure
			store, script := openGroupCursorStore(t, steps)
			var group Group
			var err error
			if confirm {
				group, _, err = store.Confirm(t.Context(), uuid.NewString(), uuid.NewString(), uuid.NewString(), ConfirmInput{ExpectedRevision: 1})
			} else {
				group, err = store.Get(t.Context(), uuid.NewString(), uuid.NewString())
			}
			if !errors.Is(err, failure) || group.ID != "" || len(group.Members) != 0 {
				t.Fatalf("partial group escaped: group=%#v err=%v", group, err)
			}
			assertGroupCursorStopped(t, script, confirm)
		})
	}
}

func TestPostgresGroupBuildLookupCursorFailureDoesNotReuseOrCreateGroups(t *testing.T) {
	failure := errors.New("existing groups interrupted")
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprint(partial), func(t *testing.T) {
			lookup := groupCursorStep{kind: "query", fragment: "AND build_input_hash=$4", columns: 1, rowErr: failure}
			if partial {
				lookup.rows = [][]driver.Value{{"existing-group"}}
			}
			steps := []groupCursorStep{
				{kind: "query", fragment: "FROM answer_segment segment", columns: 7, rows: [][]driver.Value{{"submission", "segment", "snapshot", ArchetypeExactText, "ATP", "manual_entry", nil}}},
				{kind: "exec", fragment: "SELECT pg_advisory_xact_lock"}, lookup,
			}
			store, script := openGroupCursorStore(t, steps)
			groups, err := store.Build(t.Context(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), BuildInput{})
			if !errors.Is(err, failure) || len(groups) != 0 {
				t.Fatalf("partial build lookup escaped: groups=%#v err=%v", groups, err)
			}
			assertGroupCursorStopped(t, script, true)
		})
	}
}

func TestPostgresGroupRollbackCursorFailureDoesNotPublishPartialResult(t *testing.T) {
	failure := errors.New("rollback candidates interrupted")
	reference := uuid.NewString()
	steps := groupCursorLoadSteps(StatusConfirmed, reference)
	steps = append(steps, groupCursorStep{kind: "query", fragment: "UPDATE answer_group_automation_candidate", columns: 9, rows: [][]driver.Value{{"candidate", "submission", "segment", int64(1), CandidateGroupScore, []byte(`{"score":2}`), []byte(`{}`), DefaultAlgorithmVersion, time.Unix(1, 0).UTC()}}, rowErr: failure})
	store, script := openGroupCursorStore(t, steps)
	group, candidates, err := store.Rollback(t.Context(), uuid.NewString(), uuid.NewString(), uuid.NewString(), RollbackInput{RollbackReference: reference, Reason: "operator correction"})
	if !errors.Is(err, failure) || group.ID != "" || len(candidates) != 0 {
		t.Fatalf("partial rollback escaped: group=%#v candidates=%#v err=%v", group, candidates, err)
	}
	assertGroupCursorStopped(t, script, true)
}
