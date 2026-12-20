package workerruntime

import (
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

// 固定期望表独立于生产映射，避免角色或队列调整后测试随生产实现同时放宽。
func TestWorkerQueueOwnership(t *testing.T) {
	queues := []struct{ queue, service, role string }{
		{"page-processing", "page-processing", auth.RolePageProcessingWorker},
		{"ocr", "ocr-worker", auth.RoleOCRWorker},
		{"math-understanding", "ocr-worker", auth.RoleOCRWorker},
		{"paper-formula", "ocr-worker", auth.RoleOCRWorker},
		{"math-verification", "ocr-worker", auth.RoleOCRWorker},
		{"image-quality", "image-quality-worker", auth.RoleImageQualityWorker},
		{"subjective-grading", "subjective-grading-worker", auth.RoleSubjectiveGradingWorker},
	}
	roles := []string{auth.RolePageProcessingWorker, auth.RoleOCRWorker, auth.RoleImageQualityWorker, auth.RoleSubjectiveGradingWorker, "unregistered_worker"}
	for _, expected := range queues {
		t.Run(expected.queue, func(t *testing.T) {
			for _, role := range roles {
				user := auth.User{TenantID: "school-a", Roles: []string{role}}
				if got := workerIdentityAllows(user, expected.queue, expected.service); got != (role == expected.role) {
					t.Errorf("%s queue authorization = %t", role, got)
				}
			}
		})
	}
}

func TestWorkerLeaseRequiresRoleAndTenantScope(t *testing.T) {
	task := Task{TenantID: "school-a", QueueName: "ocr", WorkerService: "ocr-worker"}
	for _, tc := range []struct {
		name, tenant string
		roles        []string
		allowed      bool
	}{
		{"worker in task tenant", task.TenantID, []string{auth.RoleOCRWorker}, true},
		{"platform-owned worker", auth.PlatformTenantID, []string{auth.RoleOCRWorker}, true},
		{"different school tenant", "school-b", []string{auth.RoleOCRWorker}, false},
		{"different capability", task.TenantID, []string{auth.RolePageProcessingWorker}, false},
		{"mixed roles", auth.PlatformTenantID, []string{auth.RoleOCRWorker, auth.RolePageProcessingWorker}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := workerIdentityAllowsTask(auth.User{TenantID: tc.tenant, Roles: tc.roles}, task); got != tc.allowed {
				t.Errorf("task authorization = %t, want %t", got, tc.allowed)
			}
		})
	}
}
