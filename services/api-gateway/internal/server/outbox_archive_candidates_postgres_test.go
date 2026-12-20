package server

import (
	"context"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/outbox"
	"github.com/google/uuid"
)

func e2eAssertArchiveCandidateReport(t *testing.T, dsn string, fixture archiveCommandFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	admin := fixture.DB
	stateAt := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	var archiveID, restoreID, archiveAuditID, restoreAuditID string
	// 归档和恢复由业务事务写入。只调整已发布时间，保留触发器生成的关联与审计哈希。
	for _, sample := range []struct {
		action string
		age    time.Duration
		id     *string
		audit  *string
	}{{"archive", 2 * time.Minute, &archiveID, &archiveAuditID}, {"restore", time.Minute, &restoreID, &restoreAuditID}} {
		eventType := "exam.management." + sample.action
		if err := admin.QueryRowContext(ctx, `
UPDATE event_outbox SET published_at=$4 WHERE tenant_id=$1 AND aggregate_type='exam_management'
  AND aggregate_id=$2 AND event_type=$3 RETURNING id::text`,
			fixture.TenantID, fixture.Original.ID, eventType, stateAt.Add(-sample.age)).Scan(sample.id); err != nil {
			t.Fatal(err)
		}
		if err := admin.QueryRowContext(ctx, `
SELECT id::text FROM audit_log WHERE tenant_id=$1 AND target_id=$2 AND action=$3`,
			fixture.TenantID, fixture.Original.ID, eventType).Scan(sample.audit); err != nil {
			t.Fatal(err)
		}
	}
	// 比较副本而不是创建更多业务操作。每个反例只破坏候选资格的一个条件。
	if _, err := admin.ExecContext(ctx, `
INSERT INTO event_outbox(tenant_id, aggregate_type, aggregate_id, event_type, payload, occurred_at,
                        published_at, dead_lettered_at, locked_by, lock_expires_at)
SELECT e.tenant_id, sample.aggregate_type, e.aggregate_id, e.event_type, e.payload || sample.extra,
       e.occurred_at + sample.event_offset, sample.published_at, sample.dead_lettered_at,
       sample.locked_by, sample.lock_expires_at
FROM event_outbox e CROSS JOIN (VALUES
  ('exam_management', '{}'::jsonb, '0 seconds'::interval, $2::timestamptz, NULL::timestamptz, NULL::text, NULL::timestamptz),
  ('exam_management', '{}', '0 seconds', NULL, NULL, NULL, NULL),
  ('exam_management', '{}', '0 seconds', $3, $3, NULL, NULL),
  ('exam_management', '{}', '0 seconds', $3, NULL, 'owner', NULL),
  ('exam_management', '{}', '0 seconds', $3, NULL, NULL, $2),
  ('exam_management', '{"revision":999999}', '0 seconds', $3, NULL, NULL, NULL),
  ('exam_management', '{}', '1 microsecond', $3, NULL, NULL, NULL),
  ('question_bank', '{}', '0 seconds', $3, NULL, NULL, NULL)
) AS sample(aggregate_type, extra, event_offset, published_at, dead_lettered_at, locked_by, lock_expires_at)
WHERE e.id=$1`, archiveID, stateAt, stateAt.Add(-3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	otherTenant, otherActor := uuid.NewString(), uuid.NewString()
	if _, err := admin.ExecContext(ctx, `INSERT INTO tenant(id,tenant_id,name,code,status)
VALUES($1,$1,'Archive report other tenant','archive-report-other','active')`, otherTenant); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
VALUES($1,$2,'archive-report-actor','Archive report actor','synthetic','active')`, otherActor, otherTenant); err != nil {
		t.Fatal(err)
	}
	// 同一命令键可以出现在另一个租户。使用真正的回执触发器生成匹配的审计与事件。
	if _, err := admin.ExecContext(ctx, `
INSERT INTO exam_management_command(tenant_id,actor_id,command_id,kind,target_id,action,request_hash,result_json)
SELECT $1,$2,command_id,kind,target_id,action,request_hash,result_json
FROM exam_management_command WHERE tenant_id=$3 AND command_id=$4`, otherTenant, otherActor,
		fixture.TenantID, "archive-command-"+fixture.Suffix); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.ExecContext(ctx, `UPDATE event_outbox SET published_at=$2
WHERE tenant_id=$1 AND aggregate_type='exam_management'`, otherTenant, stateAt.Add(-4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	reports := outbox.NewPostgresStore(panelRoleRLSPostgresDB(t, admin, dsn))
	tenantID := uuid.MustParse(fixture.TenantID)
	first, err := reports.ReportArchiveCandidates(ctx, tenantID, stateAt, 1)
	if err != nil || !first.HasMore || len(first.Candidates) != 1 || first.Candidates[0].EventID != archiveID {
		t.Fatalf("first candidate page: %#v, error %v", first, err)
	}
	all, err := reports.ReportArchiveCandidates(ctx, tenantID, stateAt, 5)
	if err != nil || all.HasMore || len(all.Candidates) != 2 || all.Candidates[0].EventID != archiveID ||
		all.Candidates[0].AuditID != archiveAuditID || all.Candidates[1].EventID != restoreID || all.Candidates[1].AuditID != restoreAuditID {
		t.Fatalf("matched archive and restore candidates: %#v, error %v", all, err)
	}
	other, err := reports.ReportArchiveCandidates(ctx, uuid.MustParse(otherTenant), stateAt, 5)
	if err != nil || len(other.Candidates) != 1 || other.Candidates[0].AuditID == archiveAuditID {
		t.Fatalf("other tenant candidate page: %#v, error %v", other, err)
	}
	commandID := "archive-command-" + fixture.Suffix
	receipt, err := fixture.Store.RecoverManagementArchiveCommand(ctx, fixture.AccessScope, fixture.ActorID, commandID)
	if err != nil || receipt.Status != "succeeded" || receipt.Exam == nil || receipt.Exam.ArchivedAt == nil {
		t.Fatalf("archive command recovery after report: %#v, error %v", receipt, err)
	}
}
