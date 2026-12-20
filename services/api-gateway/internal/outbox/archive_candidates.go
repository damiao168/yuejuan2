package outbox

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

const MaxArchiveCandidateLimit = 500

type ArchiveCandidate struct {
	EventID     string    `json:"event_id"`
	EventType   string    `json:"event_type"`
	TargetID    string    `json:"target_id"`
	AuditID     string    `json:"audit_id"`
	PublishedAt time.Time `json:"published_at"`
}

type ArchiveCandidateReport struct {
	TenantID        uuid.UUID          `json:"tenant_id"`
	PublishedBefore time.Time          `json:"published_before"`
	Limit           int                `json:"limit"`
	HasMore         bool               `json:"has_more"`
	Candidates      []ArchiveCandidate `json:"candidates"`
}

// ReportArchiveCandidates 核对一个租户的已发布归档事件副本。结果来自只读快照，不能作为删除许可。
// 归档触发器在同一事务写入回执、审计和事件。用同一事务的时间戳与完整事实排除相似的独立事件。
func (s *PostgresStore) ReportArchiveCandidates(ctx context.Context, tenantID uuid.UUID, before time.Time, limit int) (ArchiveCandidateReport, error) {
	if tenantID == uuid.Nil || before.IsZero() || limit < 1 || limit > MaxArchiveCandidateLimit {
		return ArchiveCandidateReport{}, errors.New("invalid outbox archive candidate scope, cutoff or limit")
	}
	ctx = db.WithTenant(ctx, tenantID.String())
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ArchiveCandidateReport{}, err
	}
	defer tx.Rollback()
	report := ArchiveCandidateReport{TenantID: tenantID, PublishedBefore: before.UTC(), Limit: limit, Candidates: []ArchiveCandidate{}}
	rows, err := tx.QueryContext(ctx, archiveCandidatesSQL, tenantID.String(), before.UTC(), limit+1)
	if err != nil {
		return ArchiveCandidateReport{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var candidate ArchiveCandidate
		if err := rows.Scan(&candidate.EventID, &candidate.EventType, &candidate.TargetID, &candidate.AuditID, &candidate.PublishedAt); err != nil {
			return ArchiveCandidateReport{}, err
		}
		if len(report.Candidates) == limit {
			report.HasMore = true
			continue
		}
		candidate.PublishedAt = candidate.PublishedAt.UTC()
		report.Candidates = append(report.Candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return ArchiveCandidateReport{}, err
	}
	if err := tx.Commit(); err != nil {
		return ArchiveCandidateReport{}, err
	}
	return report, nil
}

// 000183 和 000238 以相同载荷写入归档审计与事件。回执的操作者取自审计，命令 ID 可在不同操作者间重复。
// 已有租约记录、死信、历史事实对不上的事件均留待核对。报告只投影定位所需的字段。
const archiveCandidatesSQL = `
SELECT e.id::text, e.event_type, e.aggregate_id::text, matched.audit_id, e.published_at
FROM event_outbox e
JOIN LATERAL (
  SELECT a.id::text AS audit_id
  FROM audit_log a
  JOIN exam_management_command c ON c.tenant_id = a.tenant_id AND c.actor_id = a.actor_id
    AND c.command_id = e.payload->>'command_id'
  WHERE a.tenant_id = e.tenant_id AND a.action = e.event_type AND a.target_id = e.aggregate_id
    AND a.target_type = CASE c.kind WHEN 'session' THEN 'exam_session' ELSE 'exam' END
    AND a.created_at = e.occurred_at AND a.after_value = e.payload
    AND c.created_at = e.occurred_at AND c.target_id = e.aggregate_id
    AND 'exam.management.' || c.action = e.event_type
    AND a.reason IS NOT DISTINCT FROM c.result_json->>'archive_reason'
    AND jsonb_typeof(c.result_json->'exams') = 'array'
    AND e.payload = jsonb_build_object(
      'command_id', c.command_id, 'kind', c.kind,
      'revision', c.result_json->'revision', 'archived_at', c.result_json->'archived_at',
      'subject_ids', (
        SELECT jsonb_agg(subject.value->'id' ORDER BY subject.ordinality)
        FROM jsonb_array_elements(CASE WHEN jsonb_typeof(c.result_json->'exams') = 'array'
             THEN c.result_json->'exams' ELSE '[]'::jsonb END) WITH ORDINALITY AS subject(value, ordinality)
      )
    )
  ORDER BY a.id
  LIMIT 1
) matched ON true
WHERE e.tenant_id = $1::uuid AND e.aggregate_type = 'exam_management'
  AND e.event_type IN ('exam.management.archive', 'exam.management.restore')
  AND e.published_at < $2 AND e.dead_lettered_at IS NULL
  AND e.locked_by IS NULL AND e.lock_expires_at IS NULL
ORDER BY e.published_at, e.id
LIMIT $3`
