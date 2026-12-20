package workerruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func (s *PostgresStore) Metrics(ctx context.Context, tenantID string) (Metrics, error) {
	return readWorkerMetrics(ctx, s.db, tenantID, false)
}

func (s *PostgresStore) MetricsAcrossTenants(ctx context.Context, platformTenantID string) (Metrics, error) {
	if s.maintenanceRequired {
		user, ok := auth.UserFromContext(ctx)
		if !ok || user.TenantID != auth.PlatformTenantID || platformTenantID != user.TenantID {
			return Metrics{}, ErrInvalidInput
		}
	}
	pool, ctx, err := s.crossTenantDB(ctx)
	if err != nil {
		return Metrics{}, err
	}
	return readWorkerMetrics(ctx, pool, platformTenantID, true)
}

// OCRWorkerHeartbeats 只供状态页读取固定 OCR 队列的心跳时间，不查询各校任务或心跳元数据。
func (s *PostgresStore) OCRWorkerHeartbeats(ctx context.Context) ([]WorkerHeartbeat, error) {
	pool, ctx, err := s.crossTenantDB(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := pool.QueryContext(ctx, `
SELECT last_seen_at FROM agent_worker_heartbeat
WHERE worker_service='ocr-worker' AND queue_name='ocr'
  AND tenant_id IN (SELECT id FROM tenant WHERE status='active' AND deleted_at IS NULL)
ORDER BY last_seen_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []WorkerHeartbeat{}
	for rows.Next() {
		item := WorkerHeartbeat{WorkerService: "ocr-worker", QueueName: "ocr"}
		if err := rows.Scan(&item.LastSeenAt); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func readWorkerMetrics(ctx context.Context, pool *sql.DB, tenantID string, acrossTenants bool) (Metrics, error) {
	// 重试次数先按队列聚合，再与任务聚合关联。每个队列只返回一行，
	// 同一任务的多次失败既不会重复计入任务深度，也不再逐队列占用连接。
	rows, err := pool.QueryContext(ctx, `
WITH active_tenants AS (
  SELECT id FROM tenant WHERE status = 'active' AND deleted_at IS NULL
), depths AS (
  SELECT queue_name,
    count(*) FILTER (WHERE status = 'queued') AS queued,
    count(*) FILTER (WHERE status = 'leased') AS leased,
    count(*) FILTER (WHERE status = 'running') AS running,
    count(*) FILTER (WHERE status = 'succeeded') AS succeeded,
    count(*) FILTER (WHERE status = 'failed') AS failed,
    count(*) FILTER (WHERE status = 'dead_letter') AS dead_letter,
    count(*) FILTER (WHERE status = 'cancelled') AS cancelled,
    count(*) FILTER (WHERE status IN ('failed', 'dead_letter') AND updated_at >= now() - interval '1 hour') AS failed_last_hour,
    COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms) FILTER (WHERE duration_ms IS NOT NULL), 0)::int AS p95_duration_ms
  FROM agent_worker_task
  WHERE ($2 OR tenant_id = $1) AND (NOT $2 OR tenant_id IN (SELECT id FROM active_tenants))
  GROUP BY queue_name
), retries AS (
  SELECT t.queue_name, count(*) AS retry_last_hour
  FROM agent_worker_task_attempt a
  JOIN agent_worker_task t ON t.tenant_id = a.tenant_id AND t.id = a.task_id
  WHERE ($2 OR a.tenant_id = $1) AND (NOT $2 OR a.tenant_id IN (SELECT id FROM active_tenants))
    AND a.status = 'failed' AND a.completed_at >= now() - interval '1 hour' AND a.attempt_no < t.max_attempts
  GROUP BY t.queue_name
)
SELECT queue_name, queued, leased, running, succeeded, failed, dead_letter, cancelled, failed_last_hour,
       p95_duration_ms, COALESCE(retry_last_hour, 0)
FROM depths LEFT JOIN retries USING (queue_name)
ORDER BY queue_name
`, tenantID, acrossTenants)
	if err != nil {
		return Metrics{}, err
	}
	defer rows.Close()
	out := Metrics{Queues: []QueueMetrics{}, Workers: []WorkerHeartbeat{}}
	for rows.Next() {
		var metric QueueMetrics
		if err := rows.Scan(&metric.QueueName, &metric.Queued, &metric.Leased, &metric.Running, &metric.Succeeded,
			&metric.Failed, &metric.DeadLetter, &metric.Cancelled, &metric.FailedLastHour, &metric.P95DurationMS, &metric.RetryLastHour); err != nil {
			return Metrics{}, err
		}
		out.Queues = append(out.Queues, metric)
	}
	if err = rows.Err(); err != nil {
		return Metrics{}, err
	}
	if err := rows.Close(); err != nil {
		return Metrics{}, err
	}
	workerRows, err := pool.QueryContext(ctx, `
SELECT tenant_id::text, worker_service, worker_instance_id, queue_name, last_seen_at, metadata
FROM agent_worker_heartbeat
WHERE ($2 OR tenant_id = $1)
  AND (NOT $2 OR tenant_id IN (
    SELECT id FROM tenant WHERE status = 'active' AND deleted_at IS NULL
  ))
ORDER BY last_seen_at DESC
`, tenantID, acrossTenants)
	if err != nil {
		return Metrics{}, err
	}
	defer workerRows.Close()
	for workerRows.Next() {
		var worker WorkerHeartbeat
		var metadata []byte
		if err := workerRows.Scan(&worker.TenantID, &worker.WorkerService, &worker.WorkerInstanceID, &worker.QueueName, &worker.LastSeenAt, &metadata); err != nil {
			return Metrics{}, err
		}
		// 无法回读的心跳不能作为正常指标返回，避免把损坏数据误报为空元数据。
		if err := json.Unmarshal(metadata, &worker.Metadata); err != nil {
			return Metrics{}, fmt.Errorf("decode worker heartbeat metadata for %s/%s: %w", worker.WorkerService, worker.WorkerInstanceID, err)
		}
		out.Workers = append(out.Workers, worker)
	}
	return out, workerRows.Err()
}
