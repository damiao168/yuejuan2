package grading

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

type scoringRunDatabase interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *PostgresStore) scoringRunDB() scoringRunDatabase {
	if s.recoveryConn != nil {
		return s.recoveryConn
	}
	return s.db
}

// 规则恢复和投影共用一条持锁连接。单连接池也能执行，失去持锁会话后不能换另一条连接继续写。
// 按租户和评分运行争用，实际读写仍使用原有事务和父运行行锁。
func (s *PostgresStore) withScoringRecoveryLock(ctx context.Context, tenantID, runID string, recoverRun func(*PostgresStore) error) (err error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	lockKey := "scoring-pending-recovery:" + tenantID + ":" + runID
	var acquired bool
	if err = conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1,0))`, lockKey).Scan(&acquired); err != nil {
		// 请求失败时可能已加锁。丢弃不能确认状态的连接，防止带锁会话回到池中。
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		return fmt.Errorf("acquire scoring recovery lock: %w", err)
	}
	if !acquired {
		return nil
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		var unlocked bool
		unlockErr := conn.QueryRowContext(cleanupCtx, `SELECT pg_advisory_unlock(hashtextextended($1,0))`, lockKey).Scan(&unlocked)
		if unlockErr == nil && !unlocked {
			unlockErr = errors.New("scoring recovery lock was no longer held")
		}
		if unlockErr != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, fmt.Errorf("release scoring recovery lock: %w", unlockErr))
		}
	}()

	scoped := *s
	scoped.recoveryConn = conn
	return recoverRun(&scoped)
}
