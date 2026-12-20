package workerruntime

import (
	"database/sql/driver"
	"errors"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
)

func TestPostgresCrossTenantWorkerOperationsUseMaintenancePool(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 2, 3, 0, time.UTC)
	const taskID, token, service, instance = "task", "lease", "page-processing", "instance"
	platform := auth.User{TenantID: auth.PlatformTenantID, Roles: []string{auth.RolePageProcessingWorker}}
	ctx := auth.WithUser(t.Context(), platform)

	input := ClaimInput{QueueName: "page-processing", WorkerService: service, WorkerInstanceID: instance, Limit: 2, LeaseSeconds: 60}
	claimArgs := []driver.Value{auth.PlatformTenantID, input.QueueName, int64(2), now, true, RubricDraftTaskType, RubricDraftSourceType}
	leaseRow := batch48RuntimeTaskRow(StatusRunning, now, now.Add(time.Minute))
	completedRow := batch48RuntimeTaskRow(StatusSucceeded, now, now.Add(time.Minute))
	primary := &batch48RuntimeSQL{steps: []batch48RuntimeStep{
		{kind: "query", fragment: "lease_expires_at > clock_timestamp()", args: []driver.Value{
			taskID, token, service, instance, RubricDraftTaskType, RubricDraftQueue, RubricDraftSourceType}, columns: len(leaseRow)},
	}}
	maintenance := &batch48RuntimeSQL{steps: []batch48RuntimeStep{
		{kind: "query", fragment: "clock_timestamp()", args: []driver.Value{}, columns: 1, rows: [][]driver.Value{{now}}},
		{kind: "exec", fragment: "INSERT INTO agent_worker_heartbeat", args: []driver.Value{
			auth.PlatformTenantID, service, instance, input.QueueName, now, []byte(`{"state":"polling"}`)}},
		{kind: "query", fragment: "attempt_count >= max_attempts", args: claimArgs, columns: 3},
		{kind: "query", fragment: "attempt_count < max_attempts", args: claimArgs, columns: 3},
		{kind: "query", fragment: "lease_expires_at > clock_timestamp()", args: []driver.Value{
			taskID, token, service, instance, RubricDraftTaskType, RubricDraftQueue, RubricDraftSourceType}, columns: len(leaseRow), rows: [][]driver.Value{leaseRow}},
		{kind: "query", fragment: "status='succeeded' AND attempt_count>0", args: []driver.Value{
			taskID, token, service, instance}, columns: len(completedRow), rows: [][]driver.Value{completedRow}},
	}}
	store := NewPostgresStore(batch48RuntimeDB(t, primary)).WithMaintenancePool(batch48RuntimeDB(t, maintenance))
	// 错误队列与非平台服务账号应在取得数据库连接前拒绝。
	wrongQueue := input
	wrongQueue.QueueName = "ocr"
	if _, err := store.ClaimAcrossTenants(ctx, platform.TenantID, wrongQueue); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("cross-queue claim err=%v", err)
	}
	if _, err := store.ClaimAcrossTenants(auth.WithUser(t.Context(), auth.User{TenantID: "school", Roles: platform.Roles}), platform.TenantID, input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("school cross-tenant claim err=%v", err)
	}
	if tasks, err := store.ClaimAcrossTenants(ctx, platform.TenantID, input); err != nil || tasks == nil || len(tasks) != 0 {
		t.Fatalf("platform claim tasks=%v err=%v", tasks, err)
	}
	active, err := store.AuthorizeLease(ctx, taskID, token, service, instance)
	if err != nil || active.Status != StatusRunning || active.TenantID != "tenant" {
		t.Fatalf("active lease authorization task=%+v err=%v", active, err)
	}
	completed, err := store.AuthorizeCompletedLease(ctx, taskID, token, service, instance)
	if err != nil || completed.Status != StatusSucceeded || completed.TenantID != active.TenantID {
		t.Fatalf("completed replay authorization task=%+v err=%v", completed, err)
	}
	if len(primary.events) != 0 || maintenance.next != len(maintenance.steps) {
		t.Fatalf("unexpected connection choice: primary=%v maintenance=%v", primary.events, maintenance.events)
	}
	if tenant, ok := db.TenantFromContext(ctx); !ok || tenant != platform.TenantID {
		t.Fatalf("query preparation changed the original request context: %q", tenant)
	}
	// 本校身份只通过普通池核对租约。即使知道完整凭据，查不到的外校任务仍会被拒绝。
	school := auth.WithUser(t.Context(), auth.User{TenantID: "school", Roles: platform.Roles})
	if _, err := store.AuthorizeLease(school, taskID, token, service, instance); !errors.Is(err, ErrLeaseMismatch) || primary.next != 1 {
		t.Fatalf("school lease lookup steps=%d err=%v", primary.next, err)
	}
}

func TestPostgresWorkerMetricsKeepPlatformCountsAndSchoolOCRHeartbeatSeparate(t *testing.T) {
	now := time.Date(2026, 12, 9, 1, 2, 3, 0, time.UTC)
	const tenant = "school"
	platform := auth.WithUser(t.Context(), auth.User{TenantID: auth.PlatformTenantID, Roles: []string{auth.RoleOCRWorker}})
	school := auth.WithUser(t.Context(), auth.User{TenantID: tenant})

	steps := func(tenant string, across bool, queued int64) []batch48RuntimeStep {
		return []batch48RuntimeStep{
			{kind: "query", fragment: "FROM depths", args: []driver.Value{tenant, across}, columns: 11,
				rows: [][]driver.Value{{"ocr", queued, int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0), int64(0)}}},
			{kind: "query", fragment: "FROM agent_worker_heartbeat", args: []driver.Value{tenant, across}, columns: 6},
		}
	}
	primary := &batch48RuntimeSQL{steps: steps(tenant, false, 2)}
	maintenance := &batch48RuntimeSQL{steps: append(steps(auth.PlatformTenantID, true, 5), batch48RuntimeStep{
		kind: "query", fragment: "worker_service='ocr-worker' AND queue_name='ocr'", args: []driver.Value{}, columns: 1,
		rows: [][]driver.Value{{now}},
	})}
	store := NewPostgresStore(batch48RuntimeDB(t, primary)).WithMaintenancePool(batch48RuntimeDB(t, maintenance))
	if _, err := store.MetricsAcrossTenants(school, auth.PlatformTenantID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("school could read all task counts: %v", err)
	}
	for _, tc := range []struct {
		want int
		get  func() (Metrics, error)
	}{
		{5, func() (Metrics, error) { return store.MetricsAcrossTenants(platform, auth.PlatformTenantID) }},
		{2, func() (Metrics, error) { return store.Metrics(school, tenant) }},
	} {
		result, err := tc.get()
		if err != nil || len(result.Queues) != 1 || result.Queues[0].Queued != tc.want {
			t.Fatalf("task counts=%+v want=%d err=%v", result, tc.want, err)
		}
	}
	beats, err := store.OCRWorkerHeartbeats(school)
	if err != nil || len(beats) != 1 || !beats[0].LastSeenAt.Equal(now) || beats[0].TenantID != "" ||
		beats[0].WorkerInstanceID != "" || beats[0].Metadata != nil {
		t.Fatalf("unexpected OCR heartbeats: %+v err=%v", beats, err)
	}
	if primary.next != len(primary.steps) || maintenance.next != len(maintenance.steps) {
		t.Fatalf("unexpected metrics queries: primary=%d maintenance=%d", primary.next, maintenance.next)
	}
}
