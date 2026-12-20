package idempotency

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type PostgresStore struct{ db *sql.DB }

func NewPostgresStore(db *sql.DB) *PostgresStore { return &PostgresStore{db: db} }

func (s *PostgresStore) Begin(ctx context.Context, input BeginInput) (Record, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Record{}, false, err
	}
	defer tx.Rollback()
	if !input.replayOnly {
		reservationID, err := reserveRequest(ctx, tx, input)
		if err == nil {
			if err = tx.Commit(); err != nil {
				return Record{}, false, err
			}
			return Record{State: "processing", RequestHash: input.RequestHash, reservationID: reservationID}, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Record{}, false, err
		}
	}
	var record Record
	var headersRaw []byte
	err = tx.QueryRowContext(ctx, `
SELECT state,request_hash,COALESCE(request_body,''::bytea),COALESCE(response_status,0),response_headers,COALESCE(response_body,''::bytea),updated_at
FROM idempotency_record
WHERE tenant_id=$1 AND actor_id=$2 AND method=$3 AND route=$4 AND idempotency_key=$5
  AND (NOT $6::boolean OR expires_at>=now() OR state='processing')
FOR UPDATE`, input.TenantID, input.ActorID, input.Method, input.Route, input.Key, input.replayOnly).Scan(
		&record.State, &record.RequestHash, &record.RequestBody, &record.ResponseStatus, &headersRaw, &record.ResponseBody, &record.UpdatedAt,
	)
	if input.replayOnly && errors.Is(err, sql.ErrNoRows) {
		return Record{}, false, errReplayUnavailable
	}
	if err != nil {
		return Record{}, false, err
	}
	if err = input.checkRequestHash(record.RequestHash); err != nil {
		return Record{}, false, err
	}
	if record.State == "processing" {
		if !input.replayOnly && input.AllowTakeover && !input.StaleBefore.IsZero() && record.UpdatedAt.Before(input.StaleBefore) {
			// 接管保留指纹和请求正文，换用新的行 ID。晚到的旧执行者只能匹配原 ID。
			var reservationID string
			updateErr := tx.QueryRowContext(ctx, `
UPDATE idempotency_record SET id=DEFAULT,updated_at=clock_timestamp(),expires_at=$7
WHERE tenant_id=$1 AND actor_id=$2 AND method=$3 AND route=$4 AND idempotency_key=$5
  AND request_hash=$6 AND state='processing' AND updated_at<$8
RETURNING id::text`, input.TenantID, input.ActorID, input.Method, input.Route, input.Key, record.RequestHash, input.ExpiresAt, input.StaleBefore).Scan(&reservationID)
			if updateErr == nil {
				if updateErr = tx.Commit(); updateErr != nil {
					return Record{}, false, updateErr
				}
				return Record{State: "processing", RequestHash: record.RequestHash, reservationID: reservationID}, true, nil
			}
			if !errors.Is(updateErr, sql.ErrNoRows) {
				return Record{}, false, updateErr
			}
		}
		return Record{}, false, ErrInProgress
	}
	if err = json.Unmarshal(headersRaw, &record.ResponseHeaders); err != nil {
		return Record{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return Record{}, false, err
	}
	return record, false, nil
}

func reserveRequest(ctx context.Context, tx *sql.Tx, input BeginInput) (string, error) {
	// 请求只替换自己的过期键。可恢复命令的处理中记录保留原指纹和载荷，超过 TTL 也只能按原命令接管。
	// ON CONFLICT 锁住已有记录，后续读取和接管期间后台清理会跳过它。
	// 复用过期键等同于新建预留，查询须清空上一轮的响应和资源关联。
	var reservationID string
	err := tx.QueryRowContext(ctx, `
INSERT INTO idempotency_record(tenant_id,actor_id,method,route,idempotency_key,request_hash,request_body,expires_at)
VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,''::bytea),$8)
ON CONFLICT (tenant_id,actor_id,method,route,idempotency_key) DO UPDATE
SET id=EXCLUDED.id,request_hash=EXCLUDED.request_hash,request_body=EXCLUDED.request_body,
    state=EXCLUDED.state,response_status=NULL,response_headers=EXCLUDED.response_headers,response_body=NULL,
    resource_type=NULL,resource_id=NULL,created_at=EXCLUDED.created_at,updated_at=EXCLUDED.updated_at,
    expires_at=EXCLUDED.expires_at
WHERE idempotency_record.expires_at<now() AND (idempotency_record.state='completed' OR NOT $9::boolean)
RETURNING id::text`, input.TenantID, input.ActorID, input.Method, input.Route, input.Key, input.RequestHash, input.RequestBody, input.ExpiresAt, input.AllowTakeover).Scan(&reservationID)
	return reservationID, err
}

// DeleteExpiredCompleted 删除一批过期 HTTP 响应。调用方使用数据库维护上下文运行跨租户清理。
// 正在读取或接管的记录本轮跳过。处理中命令的请求正文可能是业务恢复的最后一份输入。
func (s *PostgresStore) DeleteExpiredCompleted(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
WITH expired AS (
  SELECT id FROM idempotency_record
  WHERE state='completed' AND expires_at<now()
  ORDER BY expires_at,id
  LIMIT 1000
  FOR UPDATE SKIP LOCKED
)
DELETE FROM idempotency_record r USING expired WHERE r.id=expired.id`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *PostgresStore) Complete(ctx context.Context, input BeginInput, status int, headers map[string]string, body []byte) error {
	if input.reservationID == "" {
		return ErrKeyConflict
	}
	headersRaw, err := json.Marshal(headers)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE idempotency_record
SET state='completed',response_status=$7,response_headers=$8,response_body=$9,updated_at=now()
WHERE tenant_id=$1 AND actor_id=$2 AND method=$3 AND route=$4 AND idempotency_key=$5
  AND request_hash=$6 AND state='processing' AND id=$10::uuid`, input.TenantID, input.ActorID, input.Method, input.Route, input.Key, input.RequestHash, status, headersRaw, body, input.reservationID)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrKeyConflict
	}
	return nil
}

func (s *PostgresStore) Abort(ctx context.Context, input BeginInput) error {
	if input.reservationID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
DELETE FROM idempotency_record
WHERE tenant_id=$1 AND actor_id=$2 AND method=$3 AND route=$4 AND idempotency_key=$5
  AND request_hash=$6 AND state='processing' AND id=$7::uuid`, input.TenantID, input.ActorID, input.Method, input.Route, input.Key, input.RequestHash, input.reservationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
