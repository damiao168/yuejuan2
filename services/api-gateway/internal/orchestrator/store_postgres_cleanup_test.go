package orchestrator

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
)

func TestOrchestrationRollbackRetainsOriginalFailure(t *testing.T) {
	cleanupErr := errors.New("database connection lost during rollback")
	storage := openCleanupTestDB(t, cleanupTestConn{cleanupErr: cleanupErr})
	tx, err := storage.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	resultErr := ErrInvalidTransition
	rollbackOrchestrationTx(tx, &resultErr)
	if !errors.Is(resultErr, ErrInvalidTransition) || !errors.Is(resultErr, cleanupErr) {
		t.Fatalf("expected both the business error and the rollback failure, got %v", resultErr)
	}

	tx, err = storage.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	resultErr = nil
	rollbackOrchestrationTx(tx, &resultErr)
	if resultErr != nil {
		t.Fatalf("completed transaction produced a cleanup error: %v", resultErr)
	}
}

func TestOrchestrationRowsCloseRetainsScanFailure(t *testing.T) {
	cleanupErr := errors.New("database connection lost while closing rows")
	storage := openCleanupTestDB(t, cleanupTestConn{cleanupErr: cleanupErr})
	rows, err := storage.QueryContext(t.Context(), "SELECT status FROM agent_task")
	if err != nil {
		t.Fatal(err)
	}
	// 模拟在遍历结束前遇到扫描错误。驱动仍需关闭游标，两种错误都应可追查。
	scanErr := errors.New("cannot decode task status")
	resultErr := scanErr
	closeOrchestrationRows(rows, &resultErr)
	if !errors.Is(resultErr, scanErr) || !errors.Is(resultErr, cleanupErr) {
		t.Fatalf("expected both the scan error and the close failure, got %v", resultErr)
	}
}

func openCleanupTestDB(t *testing.T, connection cleanupTestConn) *sql.DB {
	t.Helper()
	storage := sql.OpenDB(cleanupTestConnector{connection: &connection})
	t.Cleanup(func() {
		if err := storage.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	return storage
}

type cleanupTestConnector struct {
	driver.Connector
	connection *cleanupTestConn
}

func (connector cleanupTestConnector) Connect(context.Context) (driver.Conn, error) {
	return connector.connection, nil
}

type cleanupTestConn struct {
	driver.Conn
	cleanupErr error
}

func (connection *cleanupTestConn) Begin() (driver.Tx, error) {
	return cleanupTestTx{connection.cleanupErr}, nil
}

func (*cleanupTestConn) Close() error { return nil }

func (connection *cleanupTestConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return cleanupTestRows{cleanupErr: connection.cleanupErr}, nil
}

type cleanupTestTx struct{ cleanupErr error }

func (cleanupTestTx) Commit() error               { return nil }
func (transaction cleanupTestTx) Rollback() error { return transaction.cleanupErr }

type cleanupTestRows struct {
	driver.Rows
	cleanupErr error
}

func (rows cleanupTestRows) Close() error { return rows.cleanupErr }
