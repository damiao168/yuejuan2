package idempotency

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

func resourceCommandTarget(route string) (resourceType, parameter string) {
	// 这些命令先核验路径资源的学校权限和归档状态。请求参数不引用需要单独授权的其他资源。
	switch route {
	case "POST /api/v1/exams/{examId}/capture-batches",
		"POST /api/v1/exams/{examId}/complete-collection",
		"POST /api/v1/exams/{examId}/scoring-runs",
		"POST /api/v1/exams/{examId}/confirm-grades",
		"POST /api/v1/exams/{examId}/publish",
		examReportExportRoute:
		return "exam", "examId"
	case "POST /api/v1/score-releases/{id}/publish":
		return "score_release", "id"
	case "POST /api/v1/capture-batches/{id}/process":
		return "capture_batch", "id"
	case "POST /api/v1/paper-imports/{id}/cancel":
		return "paper_import", "id"
	case "POST /api/v1/submissions/{id}/ocr-tasks":
		return "submission", "id"
	case "POST /api/v1/answer-sheet-print-sheets/{id}/reprint":
		return "answer_sheet_print_sheet", "id"
	default:
		return "", ""
	}
}

func resourceCommandRequestHashes(requestHash string, user auth.User, scope *auth.AccessScope, target auth.ResourceBoundary, writeV2 bool) (string, func(string) (bool, error), error) {
	// 开关只控制新预留的版本。关闭后仍可重放已写入的 v2，旧 v1 仍须按完整授权精确匹配。
	if writeV2 {
		preferred, err := resourceCommandRequestHash(requestHash, user, target)
		return preferred, func(stored string) (bool, error) {
			if strings.HasPrefix(stored, "v2:") {
				return false, nil
			}
			legacy, err := authorizedRequestHash(requestHash, user, scope)
			return legacy == stored, err
		}, err
	}
	preferred, err := authorizedRequestHash(requestHash, user, scope)
	return preferred, func(stored string) (bool, error) {
		if !strings.HasPrefix(stored, "v2:") {
			return false, nil
		}
		existingV2, err := resourceCommandRequestHash(requestHash, user, target)
		return existingV2 == stored, err
	}, err
}

func resourceCommandRequestHash(requestHash string, user auth.User, target auth.ResourceBoundary) (string, error) {
	roles := slices.Clone(user.Roles)
	permissions := slices.Clone(user.Permissions)
	slices.Sort(roles)
	slices.Sort(permissions)
	target.ClassIDs = canonicalScopeIDs(target.ClassIDs)
	grant, err := json.Marshal(struct {
		TenantID          string
		ActorID           string
		Roles             []string
		Permissions       []string
		DataScope         map[string]any
		OrganizationScope *auth.OrganizationScope
		Target            auth.ResourceBoundary
	}{user.TenantID, user.ID, roles, permissions, user.DataScope, user.OrganizationScope, target})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(append([]byte("authorized-resource-command-v2\n"+requestHash+"\n"), grant...))
	return "v2:" + hex.EncodeToString(digest[:]), nil
}
