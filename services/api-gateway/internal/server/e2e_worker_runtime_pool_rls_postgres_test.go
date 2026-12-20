package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const workerRuntimeTaskPath = "/api/v1/internal/worker/tasks"

func TestWorkerRuntimeDualPoolTenantRLSWithPostgresTestDatabase(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	admin := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, admin, []string{"tenant_admin"})
	platformAccount := auth.LocalWorkerInput{Username: "runtime_rls_platform", Password: "SyntheticRuntimeRls321!", RoleCode: auth.RolePageProcessingWorker}
	peerAccount := auth.LocalWorkerInput{Username: "runtime_rls_peer", Password: "SyntheticRuntimePeer321!", RoleCode: auth.RolePageProcessingWorker}
	platformOCR := auth.LocalWorkerInput{Username: "runtime_rls_ocr", Password: "SyntheticRuntimeOCR321!", RoleCode: auth.RoleOCRWorker}
	if err := auth.NewPostgresStore(admin).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{platformAccount, peerAccount, platformOCR}); err != nil {
		t.Fatal(err)
	}
	primary := panelRoleRLSPostgresDB(t, admin, dsn)
	maintenance := maintenanceRLSFixturePool(t, admin, dsn)
	router := e2ePostgresRLSRouter(primary, maintenance)
	withoutMaintenance := e2ePostgresRLSRouter(primary, nil)
	platform := workerRLSLogin(t, router, "platform", platformAccount.Username, platformAccount.Password)
	school := workerRLSLogin(t, router, "demo", auditFixtureWorkerUsername, e2ePassword)
	ocrRole := workerRLSLogin(t, router, "platform", platformOCR.Username, platformOCR.Password)
	schoolAdmin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)

	var schoolTenant string
	if err := admin.QueryRowContext(t.Context(), `SELECT id::text FROM tenant WHERE code='demo'`).Scan(&schoolTenant); err != nil {
		t.Fatal(err)
	}
	foreignTenant := uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO tenant(id,tenant_id,code,name,status)
VALUES($1,$1,$2,'Synthetic foreign Worker school','active')`, foreignTenant, "runtime-rls-foreign")
	// 领取可以跨租户，完成必须切回任务租户。只在隔离库为合成任务检查事务当前范围。
	bookmarkExec(t, admin, `CREATE FUNCTION worker_runtime_fixture_require_completion_tenant() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM NEW.tenant_id::text THEN
    RAISE EXCEPTION 'worker settlement was not bound to its tenant';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER worker_runtime_fixture_require_completion_tenant BEFORE UPDATE ON agent_worker_task
FOR EACH ROW WHEN (NEW.source_type='synthetic' AND NEW.status='succeeded')
EXECUTE FUNCTION worker_runtime_fixture_require_completion_tenant();`)
	foreignTask := seedWorkerRLSTask(t, admin, foreignTenant, "page-processing", 10)
	schoolTask := seedWorkerRLSTask(t, admin, schoolTenant, "page-processing", 40)
	// 同一队列里另有历史误投的画质任务。平台领取后只向所属学校补记失败，不能交给普通处理器。
	misrouted := seedWorkerRLSTask(t, admin, foreignTenant, "page-processing", 20)
	bookmarkExec(t, admin, `UPDATE agent_worker_task SET task_type='image_quality' WHERE id=$1`, misrouted)
	assertWorkerRLSMissingPool(t, withoutMaintenance, platform, schoolAdmin, foreignTask, admin)
	localHeaders := claimWorkerRLSTask(t, withoutMaintenance, school, schoolTenant, schoolTask, "school-instance")
	finishWorkerRLSTask(t, admin, withoutMaintenance, school, schoolTenant, schoolTenant, schoolTask, localHeaders)

	foreignHeaders := claimWorkerRLSTask(t, router, platform, foreignTenant, foreignTask, "platform-instance")
	var rejected int
	if err := admin.QueryRowContext(t.Context(), `SELECT count(*) FROM agent_worker_task t
JOIN agent_worker_task_attempt a ON a.tenant_id=t.tenant_id AND a.task_id=t.id AND a.attempt_no=t.attempt_count
WHERE t.id=$1 AND t.tenant_id=$2 AND t.status='failed' AND a.status='failed'
  AND t.error_code='quality_queue_invalid' AND a.error_code=t.error_code`, misrouted, foreignTenant).Scan(&rejected); err != nil || rejected != 1 {
		t.Fatalf("misrouted task did not settle against its own tenant: rows=%d err=%v", rejected, err)
	}
	assertWorkerRLSRejectedProof(t, router, platform, school, ocrRole, foreignTask, foreignHeaders)
	e2eExpectStatus(t, withoutMaintenance, http.MethodGet, workerRuntimeTaskPath+"/"+foreignTask, platform, "", http.StatusForbidden, foreignHeaders)
	body := finishWorkerRLSTask(t, admin, router, platform, auth.PlatformTenantID, foreignTenant, foreignTask, foreignHeaders)
	// 队列角色和租约都匹配时，另一账号可核对领域结果，但相同的键不能读到前一账号的 HTTP 收据。
	peer := workerRLSLogin(t, router, "platform", peerAccount.Username, peerAccount.Password)
	response := e2eExpectStatus(t, router, http.MethodPost, workerRuntimeTaskPath+"/"+foreignTask+"/complete", peer, body, http.StatusOK,
		foreignHeaders, map[string]string{"Idempotency-Key": "complete-" + foreignTask})
	if response.Header().Get("Idempotency-Replayed") != "false" {
		t.Fatal("another authorized actor must create its own HTTP receipt")
	}
	assertWorkerRLSStoredReceipts(t, admin, primary, maintenance, schoolTenant, schoolTask, foreignTenant, foreignTask)
	// 租户停用后，即使原租约和通用幂等键都匹配，也不能重放先前的成功响应。
	bookmarkExec(t, admin, `UPDATE tenant SET status='inactive' WHERE id=$1`, foreignTenant)
	e2eExpectStatus(t, router, http.MethodPost, workerRuntimeTaskPath+"/"+foreignTask+"/complete", platform, body, http.StatusForbidden,
		foreignHeaders, map[string]string{"Idempotency-Key": "complete-" + foreignTask})
	bookmarkExec(t, admin, `UPDATE tenant SET status='active' WHERE id=$1`, foreignTenant)
	assertWorkerRLSScopedMetrics(t, router, school, schoolAdmin, platform, admin, schoolTenant, foreignTenant)
}

func workerRLSLogin(t *testing.T, router http.Handler, tenant, username, password string) string {
	t.Helper()
	body := story056JSON(t, map[string]string{"tenant_code": tenant, "username": username, "password": password, "client_type": "service"})
	result := e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", body, http.StatusOK)
	return e2eString(t, result, "access_token")
}

func seedWorkerRLSTask(t *testing.T, admin *sql.DB, tenant, queue string, priority int) string {
	t.Helper()
	id := uuid.NewString()
	bookmarkExec(t, admin, `INSERT INTO agent_worker_task(id,tenant_id,task_type,queue_name,source_type,source_id,priority,payload_schema_version,idempotency_key)
VALUES($1,$2,'layout',$3,'synthetic',gen_random_uuid(),$4,'worker-rls-fixture',$1::uuid::text)`, id, tenant, queue, priority)
	return id
}

func workerRLSClaimBody(t *testing.T, instance string, limit int) string {
	t.Helper()
	return story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing",
		WorkerInstanceID: instance, Limit: limit, LeaseSeconds: 300})
}

func claimWorkerRLSTask(t *testing.T, router http.Handler, token, tenant, id, instance string) map[string]string {
	t.Helper()
	response := e2ePostJSON(t, router, http.MethodPost, workerRuntimeTaskPath+"/claim", token, workerRLSClaimBody(t, instance, 10), http.StatusOK)
	tasks := response["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("expected exactly one worker task, got %d", len(tasks))
	}
	task := tasks[0].(map[string]any)
	if task["id"] != id || task["tenant_id"] != tenant || task["worker_instance_id"] != instance || task["status"] != workerruntime.StatusLeased {
		t.Fatalf("unexpected claimed task identity: id=%v tenant=%v instance=%v status=%v", task["id"], task["tenant_id"], task["worker_instance_id"], task["status"])
	}
	return map[string]string{workerruntime.TaskIDHeader: id, workerruntime.TaskLeaseHeader: e2eString(t, task, "lease_token"),
		workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: instance}
}

func assertWorkerRLSMissingPool(t *testing.T, router http.Handler, platform, schoolAdmin, queuedTask string, admin *sql.DB) {
	t.Helper()
	response := e2ePostJSON(t, router, http.MethodPost, workerRuntimeTaskPath+"/claim", platform, workerRLSClaimBody(t, "missing-pool", 10), http.StatusInternalServerError)
	if response["error"].(map[string]any)["code"] != "worker_task_operation_failed" {
		t.Fatalf("unexpected missing-pool claim outcome: %#v", response)
	}
	var attempts int
	if err := admin.QueryRowContext(t.Context(), `SELECT attempt_count FROM agent_worker_task WHERE id=$1`, queuedTask).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("missing maintenance pool changed the queued task: attempts=%d err=%v", attempts, err)
	}
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/internal/worker/metrics", platform, "", http.StatusInternalServerError)
	status := e2eGetJSON(t, router, "/api/v1/ocr/availability", schoolAdmin, http.StatusOK)["worker"].(map[string]any)
	if status["availability"] != "unavailable" || status["impact_code"] != "worker_status_unavailable" || status["automation_available"] != false {
		t.Fatalf("OCR readiness did not degrade explicitly: %#v", status)
	}
}

func assertWorkerRLSRejectedProof(t *testing.T, router http.Handler, platform, school, ocrRole, task string, proof map[string]string) {
	t.Helper()
	path := workerRuntimeTaskPath + "/" + task
	for _, bad := range []struct{ label, token, header, value string }{
		{"wrong service", platform, workerruntime.WorkerServiceHeader, "ocr-worker"},
		{"wrong instance", platform, workerruntime.WorkerInstanceIDHeader, "another-instance"},
		{"wrong lease", platform, workerruntime.TaskLeaseHeader, "synthetic-wrong-lease"},
		{"wrong task", platform, workerruntime.TaskIDHeader, uuid.NewString()},
		{"wrong tenant", school, "", ""},
		{"wrong role", ocrRole, "", ""},
	} {
		t.Run(bad.label, func(t *testing.T) {
			headers := maps.Clone(proof)
			if bad.header != "" {
				headers[bad.header] = bad.value
			}
			denied := e2ePostJSON(t, router, http.MethodGet, path, bad.token, "", http.StatusForbidden, headers)
			if code := denied["error"].(map[string]any)["code"]; code != "worker_scope_forbidden" {
				t.Fatalf("expected worker task scope rejection, got %v", code)
			}
		})
	}
}

func finishWorkerRLSTask(t *testing.T, admin *sql.DB, router http.Handler, identity, loginTenant, tenant, task string, proof map[string]string) string {
	t.Helper()
	path := workerRuntimeTaskPath + "/" + task
	input := workerruntime.CompleteInput{LeaseToken: proof[workerruntime.TaskLeaseHeader],
		ResultSchemaVersion: "worker-rls-result.v1", Result: map[string]any{"state": "accepted"}, DurationMS: 4}
	read := e2ePostJSON(t, router, http.MethodGet, path, identity, "", http.StatusOK, proof)["task"].(map[string]any)
	if read["id"] != task || read["tenant_id"] != tenant {
		t.Fatalf("lease did not resolve back to its task tenant: %v %v", read["id"], read["tenant_id"])
	}
	complete := func(key string, want int) map[string]any {
		t.Helper()
		return e2ePostJSON(t, router, http.MethodPost, path+"/complete", identity, story056JSON(t, input), want, proof,
			map[string]string{"Idempotency-Key": key + "-" + task})
	}
	key := map[string]string{"Idempotency-Key": "complete-" + task}
	body := story056JSON(t, input)
	firstResponse := e2eExpectStatus(t, router, http.MethodPost, path+"/complete", identity, body, http.StatusOK, proof, key)
	var result map[string]any
	if err := json.Unmarshal(firstResponse.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	first := result["task"].(map[string]any)
	// 路径、正文和键都能命中旧收据。只有请求头里的租约不符，必须在重放前拒绝。
	badProof := maps.Clone(proof)
	badProof[workerruntime.TaskLeaseHeader] = "synthetic-wrong-completed-lease"
	denied := e2ePostJSON(t, router, http.MethodPost, path+"/complete", identity, body, http.StatusForbidden, badProof, key)
	if denied["error"].(map[string]any)["code"] != "worker_scope_forbidden" {
		t.Fatal("completed receipt was not guarded by the worker lease")
	}
	cached := e2eExpectStatus(t, router, http.MethodPost, path+"/complete", identity, body, http.StatusOK, proof, key)
	if cached.Header().Get("Idempotency-Replayed") != "true" || !bytes.Equal(firstResponse.Body.Bytes(), cached.Body.Bytes()) {
		t.Fatal("same command key did not replay the original HTTP receipt")
	}
	assertWorkerRLSCompletionOwner(t, admin, loginTenant, tenant, task)
	// 更换传输命令键以强制经过持久任务回执；成功租约只能重放原结果。
	replay := complete("replay", http.StatusOK)["task"].(map[string]any)
	if first["status"] != workerruntime.StatusSucceeded || first["tenant_id"] != tenant ||
		first["result"].(map[string]any)["state"] != "accepted" || replay["result"].(map[string]any)["state"] != "accepted" || first["revision"] != replay["revision"] {
		t.Fatal("completed receipt did not preserve its tenant, accepted result and revision")
	}
	input.Result["state"] = "changed"
	if complete("complete", http.StatusConflict)["error"].(map[string]any)["code"] != "idempotency_key_reused_with_different_request" ||
		complete("conflict", http.StatusConflict)["error"].(map[string]any)["code"] != "worker_task_result_conflict" {
		t.Fatal("changed result must conflict with the HTTP receipt and the durable task receipt")
	}
	e2eExpectStatus(t, router, http.MethodGet, path, identity, "", http.StatusForbidden, proof)
	e2eExpectStatus(t, router, http.MethodPost, path+"/heartbeat", identity, `{}`, http.StatusForbidden, proof)
	return body
}

func assertWorkerRLSCompletionOwner(t *testing.T, admin *sql.DB, loginTenant, tenant, task string) {
	t.Helper()
	// 同键重试不能再次执行业务审计。跨校时 HTTP 收据归平台账号，学校审计没有校内操作者。
	// 当前 idempotency_record 按应用查询条件区分账号，此处检查归属，不证明该表有数据库级隔离。
	var owner, actor, auditTenant, auditActor string
	if err := admin.QueryRowContext(t.Context(), `SELECT r.tenant_id::text,u.id::text
FROM idempotency_record r JOIN app_user u ON u.tenant_id=r.tenant_id AND u.id=r.actor_id
WHERE r.idempotency_key=$1 AND r.state='completed' AND r.response_status=200`, "complete-"+task).Scan(&owner, &actor); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueryRowContext(t.Context(), `SELECT min(tenant_id::text),coalesce(min(actor_id::text),'')
FROM audit_log WHERE target_id=$1 AND action='worker.task_completed' HAVING count(*)=1`, task).Scan(&auditTenant, &auditActor); err != nil {
		t.Fatal(err)
	}
	wantAuditActor := actor
	if loginTenant != tenant {
		wantAuditActor = ""
	}
	if owner != loginTenant || auditTenant != tenant || auditActor != wantAuditActor {
		t.Fatalf("wrong completion ownership: receipt=%s audit=%s task=%s", owner, auditTenant, tenant)
	}
}

func assertWorkerRLSStoredReceipts(t *testing.T, admin, primary, maintenance *sql.DB, schoolTenant, schoolTask, foreignTenant, foreignTask string) {
	t.Helper()
	var count int
	const validReceipt = `SELECT count(*) FROM agent_worker_task task JOIN agent_worker_task_attempt attempt
 ON attempt.tenant_id=task.tenant_id AND attempt.task_id=task.id AND attempt.attempt_no=task.attempt_count
 WHERE task.id IN ($1,$2) AND task.status='succeeded' AND task.attempt_count=1
 AND task.result_payload_hash<>'' AND attempt.status='succeeded' AND attempt.completed_at IS NOT NULL`
	if err := admin.QueryRowContext(t.Context(), validReceipt, schoolTask, foreignTask).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected two persisted task/attempt receipts, count=%d err=%v", count, err)
	}
	global := db.WithTenantMaintenance(t.Context())
	if err := primary.QueryRowContext(global, validReceipt, schoolTask, foreignTask).Scan(&count); err == nil {
		t.Fatal("business pool accepted a maintenance context")
	}
	if err := maintenance.QueryRowContext(global, validReceipt, schoolTask, foreignTask).Scan(&count); err != nil || count != 2 {
		t.Fatalf("maintenance query returned count=%d err=%v", count, err)
	}
	for _, check := range []struct {
		tenant string
		want   int
	}{{schoolTenant, 1}, {auth.PlatformTenantID, 0}, {"", 0}, {foreignTenant, 1}} {
		for name, pool := range map[string]*sql.DB{"primary": primary, "maintenance": maintenance} {
			if err := pool.QueryRowContext(db.WithTenant(t.Context(), check.tenant), validReceipt, schoolTask, foreignTask).Scan(&count); err != nil || count != check.want {
				t.Fatalf("%s pool scope=%q read count=%d want=%d err=%v", name, check.tenant, count, check.want, err)
			}
		}
	}
}

func assertWorkerRLSScopedMetrics(t *testing.T, router http.Handler, school, schoolAdmin, platform string, admin *sql.DB, schoolTenant, foreignTenant string) {
	t.Helper()
	for _, tenant := range []string{schoolTenant, schoolTenant, foreignTenant, foreignTenant, foreignTenant} {
		seedWorkerRLSTask(t, admin, tenant, "ocr", 30)
	}
	// 共享 OCR 心跳归外部服务；学校仅取得可用性，不读取外校任务数或实例标识。
	bookmarkExec(t, admin, `INSERT INTO agent_worker_heartbeat(tenant_id,worker_service,worker_instance_id,queue_name,last_seen_at)
VALUES($1,'ocr-worker','synthetic-cross-tenant-instance','ocr',clock_timestamp()+interval '1 minute'),
      ($1,'other-worker','synthetic-ignore','ocr',clock_timestamp()+interval '1 minute')`, foreignTenant)
	for _, check := range []struct {
		token  string
		wanted int
	}{{school, 2}, {platform, 5}} {
		response := e2eExpectStatus(t, router, http.MethodGet, "/api/v1/internal/worker/metrics", check.token, "", http.StatusOK)
		var metrics workerruntime.Metrics
		if err := json.Unmarshal(response.Body.Bytes(), &metrics); err != nil {
			t.Fatalf("worker metrics response cannot be decoded: %v", err)
		}
		found := false
		for _, queue := range metrics.Queues {
			if queue.QueueName == "ocr" {
				if queue.Queued != check.wanted {
					t.Fatalf("OCR metric counted the wrong scope: got=%d want=%d", queue.Queued, check.wanted)
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatal("OCR metrics did not include the seeded queue")
		}
	}
	status := e2eGetJSON(t, router, "/api/v1/ocr/availability", schoolAdmin, http.StatusOK)["worker"].(map[string]any)
	if status["availability"] != "online" || status["queued_tasks"] != float64(2) || status["fresh_instances"] != float64(1) {
		t.Fatalf("school OCR availability mixed task counts or excluded the shared Worker: %#v", status)
	}
}
