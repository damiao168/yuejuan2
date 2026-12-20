package capture

import (
	"net/http"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"

	"github.com/google/uuid"
)

func TestCapturePostgresRegistrationFailureKeepsLeaseUntilProjectionCommits(t *testing.T) {
	f := newCaptureRegistrationFixture(t)
	runID := uuid.NewString()
	f.exec(t, `INSERT INTO page_registration_run(id,tenant_id,capture_page_id,submission_page_id,source_file_asset_id,source_sha256,template_id,template_content_hash,page_no,profile_version,processing_status)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,1,'fixture','processing')`, runID, f.tenant, f.page, f.submissionPage, f.source, f.sourceHash, f.template, f.templateHash)
	// 生产从配准事务直接创建该任务，通用创建接口不接收这一任务类型。
	taskID := uuid.NewString()
	f.exec(t, `INSERT INTO agent_worker_task(id,tenant_id,task_type,queue_name,source_type,source_id,payload,payload_schema_version,idempotency_key,created_by,max_attempts)
VALUES ($1,$2,'page_registration','page-processing','page_registration_run',$3::uuid,jsonb_build_object('registration_run_id',$3::text),'page-registration-v1',$4,$5,3)`,
		taskID, f.tenant, runID, "registration:"+runID, f.actor)
	f.exec(t, `UPDATE page_registration_run SET runtime_task_id=$2 WHERE id=$1`, runID, taskID)
	f.exec(t, `UPDATE capture_page SET status='registration' WHERE id=$1`, f.page)
	task := f.claim(t, taskID)
	path := "/api/v1/internal/page-registration-runs/" + runID + "/fail"
	failure := RegistrationFailureInput{
		TaskID: task.ID, LeaseToken: task.LeaseToken, Retryable: true, ErrorCode: "synthetic_registration_timeout",
		ErrorDetail: map[string]any{"step": "align"}, DurationMS: 12,
	}

	// 仅在任务已转到 queued 后打断批次写入，覆盖运行、页面及尝试记录的回滚。
	f.exec(t, `CREATE FUNCTION reject_registration_failure_batch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM agent_worker_task WHERE source_type='page_registration_run' AND status='queued') THEN
    RAISE EXCEPTION 'synthetic registration failure batch projection';
  END IF;
  RETURN NEW;
END $$`)
	f.exec(t, `CREATE TRIGGER reject_registration_failure_batch BEFORE UPDATE ON capture_batch
FOR EACH ROW EXECUTE FUNCTION reject_registration_failure_batch()`)
	requireCaptureWorkflowError(t, f.request(t, "POST", path, captureWorkflowBody(t, failure)), http.StatusInternalServerError, "capture_operation_failed")
	leased, err := f.runtime.Get(f.ctx, f.tenant, task.ID)
	if err != nil || leased.Status != workerruntime.StatusLeased || leased.LeaseToken != task.LeaseToken || leased.Revision != task.Revision ||
		len(leased.Attempts) != 1 || leased.Attempts[0].CompletedAt != nil || len(f.audit.events) != 0 {
		t.Fatalf("failed projection consumed task or audit: task=%+v audits=%+v err=%v", leased, f.audit.events, err)
	}
	assertProjection := func(wantRun, wantPage string, wantRevision int) {
		t.Helper()
		var runStatus, pageStatus string
		var revision int
		if err := f.db.QueryRowContext(f.ctx, `SELECT r.processing_status,p.status,p.revision
FROM page_registration_run r JOIN capture_page p ON p.id=r.capture_page_id
WHERE r.tenant_id=$1 AND r.id=$2`, f.tenant, runID).Scan(&runStatus, &pageStatus, &revision); err != nil ||
			runStatus != wantRun || pageStatus != wantPage || revision != wantRevision {
			t.Fatalf("unexpected registration projection: run=%s page=%s/%d err=%v", runStatus, pageStatus, revision, err)
		}
	}
	assertProjection("processing", "registration", 3)
	f.exec(t, `DROP TRIGGER reject_registration_failure_batch ON capture_batch`)

	type response struct {
		Run        RegistrationRun
		TaskStatus string `json:"task_status"`
	}
	retried := captureWorkflowJSON[response](t, f.request(t, "POST", path, captureWorkflowBody(t, failure)), http.StatusOK)
	if retried.TaskStatus != workerruntime.StatusQueued || retried.Run.ErrorCode != failure.ErrorCode {
		t.Fatalf("valid retryable callback left wrong state: %+v", retried)
	}
	assertProjection("retryable_error", "registration", 4)
	f.exec(t, `UPDATE agent_worker_task SET not_before=clock_timestamp()-interval '1 second' WHERE id=$1`, task.ID)
	newLease := f.claim(t, task.ID)
	requireCaptureWorkflowError(t, f.request(t, "POST", path, captureWorkflowBody(t, failure)), http.StatusConflict, "capture_worker_lease_invalid")

	failure.LeaseToken, failure.Retryable = newLease.LeaseToken, false
	terminal := captureWorkflowJSON[response](t, f.request(t, "POST", path, captureWorkflowBody(t, failure)), http.StatusOK)
	if terminal.TaskStatus != workerruntime.StatusFailed || terminal.Run.ErrorCode != failure.ErrorCode || len(f.audit.events) != 2 {
		t.Fatalf("terminal callback did not persist failure and audit: %+v audits=%+v", terminal, f.audit.events)
	}
	assertProjection("terminal_error", "needs_review", 5)
}
