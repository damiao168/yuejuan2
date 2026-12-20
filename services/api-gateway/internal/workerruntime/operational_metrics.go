package workerruntime

import (
	"context"
	"slices"
	"time"
)

type OperationalQueueMetrics struct {
	Queue          string
	Queued         int64
	Leased         int64
	Running        int64
	DeadLetter     int64
	OldestReadyAge float64
}

type OperationalHeartbeatMetrics struct {
	Service string
	Stale   int64
}

type OperationalMetrics struct {
	CollectedAt time.Time
	Queues      []OperationalQueueMetrics
	Heartbeats  []OperationalHeartbeatMetrics
}

// ReadOperationalMetrics 只供进程级采集使用，调用方须提供维护上下文。
// 两条聚合查询仅输出活动租户的计数，不读取任务载荷，也不导出实例或租户标识。
func (s *PostgresStore) ReadOperationalMetrics(ctx context.Context) (OperationalMetrics, error) {
	queues := []string{"paper-parse", "scoring-coordinator"}
	services := []string{"api-gateway-paper-parser", "api-gateway-scoring"}
	for queue, identity := range queueIdentities {
		queues = append(queues, queue)
		if !slices.Contains(services, identity.service) {
			services = append(services, identity.service)
		}
	}
	collectedAt := time.Now()
	depths, err := s.readOperationalQueueDepths(ctx, queues)
	if err != nil {
		return OperationalMetrics{}, err
	}
	heartbeats, err := s.readOperationalHeartbeats(ctx, services)
	if err != nil {
		return OperationalMetrics{}, err
	}
	return OperationalMetrics{CollectedAt: collectedAt, Queues: depths, Heartbeats: heartbeats}, nil
}

func (s *PostgresStore) readOperationalQueueDepths(ctx context.Context, queues []string) ([]OperationalQueueMetrics, error) {
	rows, err := s.db.QueryContext(ctx, `
WITH depths AS (
  SELECT CASE WHEN t.queue_name = ANY($1::text[]) THEN t.queue_name ELSE 'other' END AS queue,
         count(*) FILTER (WHERE t.status = 'queued') AS queued,
         count(*) FILTER (WHERE t.status = 'leased') AS leased,
         count(*) FILTER (WHERE t.status = 'running') AS running,
         count(*) FILTER (WHERE t.status = 'dead_letter') AS dead_letter,
         min(GREATEST(t.created_at, t.not_before)) FILTER (
           WHERE t.status = 'queued' AND (t.not_before IS NULL OR t.not_before <= now())
         ) AS oldest_ready
  FROM agent_worker_task t
  JOIN tenant ON tenant.id = t.tenant_id AND tenant.status = 'active' AND tenant.deleted_at IS NULL
  WHERE t.status IN ('queued','leased','running','dead_letter')
  GROUP BY 1
)
SELECT q.queue, COALESCE(d.queued, 0), COALESCE(d.leased, 0), COALESCE(d.running, 0), COALESCE(d.dead_letter, 0),
       GREATEST(EXTRACT(epoch FROM now() - d.oldest_ready), 0)::float8
FROM unnest(array_append($1::text[], 'other')) AS q(queue)
LEFT JOIN depths d USING (queue)`, queues)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []OperationalQueueMetrics
	for rows.Next() {
		var value OperationalQueueMetrics
		if err := rows.Scan(&value.Queue, &value.Queued, &value.Leased, &value.Running, &value.DeadLetter, &value.OldestReadyAge); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (s *PostgresStore) readOperationalHeartbeats(ctx context.Context, services []string) ([]OperationalHeartbeatMetrics, error) {
	// 仅统计仍持有任务的实例。容器缩容后的历史心跳不会告警，同一实例的多个任务只计一次。
	// 上报 polling 不会掩盖单个卡住的任务。租约最近一次更新就是对应任务的执行心跳。
	rows, err := s.db.QueryContext(ctx, `
WITH stale AS (
  SELECT CASE WHEN t.worker_service = ANY($1::text[]) THEN t.worker_service ELSE 'other' END AS service,
         count(DISTINCT (t.worker_service, t.worker_instance_id)) AS instances
  FROM agent_worker_task t
  JOIN tenant ON tenant.id = t.tenant_id AND tenant.status = 'active' AND tenant.deleted_at IS NULL
  WHERE t.status IN ('leased','running')
    AND NULLIF(t.worker_service, '') IS NOT NULL AND NULLIF(t.worker_instance_id, '') IS NOT NULL
    AND t.updated_at < now() - interval '2 minutes'
  GROUP BY 1
)
SELECT s.service, COALESCE(stale.instances, 0)
FROM unnest(array_append($1::text[], 'other')) AS s(service)
LEFT JOIN stale USING (service)`, services)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []OperationalHeartbeatMetrics
	for rows.Next() {
		var value OperationalHeartbeatMetrics
		if err := rows.Scan(&value.Service, &value.Stale); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
