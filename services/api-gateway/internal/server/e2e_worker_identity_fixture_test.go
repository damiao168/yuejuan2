package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	database "edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const (
	auditFixtureWorkerUsername    = "audit_page_processing_worker"
	auditFixtureOCRWorkerUsername = "audit_ocr_worker"
)

type e2eWorkerSessionKey struct{ ownerToken, username string }

type e2eWorkerSession struct {
	token string
	mu    sync.Mutex
	tasks map[string]map[string]any
}

var e2eWorkerSessions sync.Map

// 旧验收把管理员令牌用于工作器回调；新夹具使用真实服务登录和实际领取返回的租约，不绕过路由守卫。
func e2ePostWorkerJSON(t *testing.T, router http.Handler, method, path, ownerToken, body string, want int) map[string]any {
	t.Helper()
	var input map[string]any
	if err := json.Unmarshal([]byte(body), &input); err != nil {
		t.Fatal(err)
	}
	username, service := auditFixtureWorkerUsername, "page-processing"
	if input["queue_name"] == "ocr" || strings.HasPrefix(path, "/api/v1/ocr-tasks/") {
		username, service = auditFixtureOCRWorkerUsername, "ocr-worker"
	}
	key := e2eWorkerSessionKey{ownerToken, username}
	var session *e2eWorkerSession
	if value, ok := e2eWorkerSessions.Load(key); ok {
		session = value.(*e2eWorkerSession)
	} else {
		for _, tenant := range []string{"demo", e2eTenantCode} {
			payload, _ := json.Marshal(map[string]string{"tenant_code": tenant, "username": username, "password": e2ePassword, "client_type": "service"})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/token", bytes.NewReader(payload))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code == http.StatusOK {
				var result struct {
					AccessToken string `json:"access_token"`
				}
				if json.Unmarshal(rec.Body.Bytes(), &result) == nil && result.AccessToken != "" {
					session = &e2eWorkerSession{token: result.AccessToken, tasks: map[string]map[string]any{}}
					break
				}
			}
		}
		if session == nil {
			t.Fatal("synthetic service worker login failed")
		}
		e2eWorkerSessions.Store(key, session)
		t.Cleanup(func() { e2eWorkerSessions.Delete(key) })
	}
	headers := map[string]string{}
	if path == "/api/v1/internal/worker/tasks/claim" {
		input["worker_service"] = service
		encoded, _ := json.Marshal(input)
		body = string(encoded)
	} else {
		taskID, _ := input["task_id"].(string)
		if taskID == "" {
			taskID, _ = input["runtime_task_id"].(string)
		}
		parts := strings.Split(strings.Trim(path, "/"), "/")
		sourceID := parts[len(parts)-2]
		session.mu.Lock()
		var task map[string]any
		for id, candidate := range session.tasks {
			if id == taskID || taskID == "" && candidate["source_id"] == sourceID {
				task = candidate
				break
			}
		}
		session.mu.Unlock()
		if task == nil {
			t.Fatalf("no claimed service lease for %s", path)
		}
		for header, key := range map[string]string{workerruntime.TaskIDHeader: "id", workerruntime.TaskLeaseHeader: "lease_token", workerruntime.WorkerServiceHeader: "worker_service", workerruntime.WorkerInstanceIDHeader: "worker_instance_id"} {
			headers[header], _ = task[key].(string)
		}
	}
	result := e2ePostJSON(t, router, method, path, session.token, body, want, headers)
	if path == "/api/v1/internal/worker/tasks/claim" {
		if tasks, ok := result["tasks"].([]any); ok {
			session.mu.Lock()
			for _, value := range tasks {
				task := value.(map[string]any)
				session.tasks[task["id"].(string)] = task
			}
			session.mu.Unlock()
		}
	}
	return result
}

func e2eSeedWorkerAccounts(db *sql.DB) error {
	// 路由初始化尚未登录，不能沿用匿名连接写入受保护的角色绑定。空白库不创建演示账号。
	// 演示租户 ID 由 000001 固定。老版本兼容用例也可在同一范围核对代码，无需匿名枚举租户。
	ctx := database.WithTenant(context.Background(), "00000000-0000-0000-0000-000000000002")
	var tenantID string
	if err := db.QueryRowContext(ctx, `SELECT id::text FROM tenant WHERE code='demo' AND deleted_at IS NULL`).Scan(&tenantID); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return fmt.Errorf("resolve worker fixture tenant: %w", err)
	}
	hash, err := auth.HashPassword(e2ePassword)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `INSERT INTO app_user(tenant_id,username,display_name,password_hash,status)
 SELECT t.id,worker.username,'Synthetic processing worker',$3,'active'
 FROM tenant t CROSS JOIN (VALUES ($1::text),($2::text)) worker(username)
 WHERE t.code='demo' AND t.deleted_at IS NULL
 ON CONFLICT(tenant_id,username) DO UPDATE SET password_hash=EXCLUDED.password_hash,status='active',deleted_at=NULL`, auditFixtureWorkerUsername, auditFixtureOCRWorkerUsername, hash)
	if err != nil {
		return fmt.Errorf("seed worker user: %w", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO user_role(tenant_id,user_id,role_id,data_scope)
 SELECT u.tenant_id,u.id,r.id,'{"scope":"service"}'::jsonb
 FROM (VALUES ($1::text,$2::text),($3::text,$4::text)) worker(username, role_code)
 JOIN app_user u ON u.username=worker.username
 JOIN tenant t ON t.id=u.tenant_id
 JOIN role r ON r.tenant_id=u.tenant_id AND r.code=worker.role_code
 WHERE t.code='demo' AND u.deleted_at IS NULL AND r.deleted_at IS NULL
 ON CONFLICT(tenant_id,user_id,role_id) DO UPDATE SET data_scope=EXCLUDED.data_scope,deleted_at=NULL`,
		auditFixtureWorkerUsername, auth.RolePageProcessingWorker, auditFixtureOCRWorkerUsername, auth.RoleOCRWorker)
	return err
}
