package idempotency

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/httpx"
)

// 普通阅卷提交只作用于路径中的任务。其它任务的授予和撤销不应影响本次收据。
func reviewSubmissionRequestHash(requestHash string, user auth.User, target auth.ResourceBoundary) (string, error) {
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
	digest := sha256.Sum256(append([]byte("authorized-review-submission-v2\n"+requestHash+"\n"), grant...))
	return "v2:" + hex.EncodeToString(digest[:]), nil
}

func taskSubmissionRequestHashes(requestHash string, user auth.User, scope *auth.AccessScope, target auth.ResourceBoundary, replayOnly, resourceHashV2 bool) (string, func(string) (bool, error), error) {
	// 普通阅卷沿用已有 v2 签名。仲裁跟随资源指纹开关，回滚后仍可读取已写入的 v2。
	v2Hash := resourceCommandRequestHash
	writeV2 := resourceHashV2
	if target.ResourceType == "review_task" {
		v2Hash = reviewSubmissionRequestHash
		writeV2 = true
	}
	var preferred string
	var err error
	if writeV2 {
		preferred, err = v2Hash(requestHash, user, target)
	} else {
		preferred, err = authorizedRequestHash(requestHash, user, scope)
	}
	return preferred, func(storedHash string) (bool, error) {
		if strings.HasPrefix(storedHash, "v2:") {
			if writeV2 {
				return false, nil
			}
			previousV2, err := v2Hash(requestHash, user, target)
			return previousV2 == storedHash, err
		}
		return matchesLegacyTaskSubmissionHash(storedHash, requestHash, user, scope, target, replayOnly)
	}, err
}

func matchesLegacyTaskSubmissionHash(storedHash, requestHash string, user auth.User, scope *auth.AccessScope, target auth.ResourceBoundary, replayOnly bool) (bool, error) {
	currentHash, err := authorizedRequestHash(requestHash, user, scope)
	if err != nil || currentHash == storedHash || !replayOnly || scope == nil {
		return currentHash == storedHash, err
	}
	// 旧指纹绑定全部活动分派。只能补回这次已核验的任务及其考试、答卷，用原指纹确认完整授权。
	// 其他分派或声明曾变化时无法从收据还原，指纹仍按冲突处理。
	prior := *scope
	switch target.ResourceType {
	case "review_task":
		prior.ReviewTaskIDs = append(slices.Clone(scope.ReviewTaskIDs), target.ResourceID)
	case "arbitration_task":
		prior.ArbitrationTaskIDs = append(slices.Clone(scope.ArbitrationTaskIDs), target.ResourceID)
	default:
		return false, nil
	}
	prior.ExamIDs = append(slices.Clone(scope.ExamIDs), target.ExamID)
	prior.SubmissionIDs = append(slices.Clone(scope.SubmissionIDs), target.SubmissionID)
	priorHash, err := authorizedRequestHash(requestHash, user, &prior)
	return priorHash == storedHash, err
}

func matchesTaskSubmissionReceipt(record Record, target auth.ResourceBoundary, gradeID string) bool {
	if gradeID == "" || record.State != "completed" || record.ResponseStatus != http.StatusCreated {
		return false
	}
	switch target.ResourceType {
	case "review_task":
		return matchesReviewSubmissionReceipt(record, target, gradeID)
	case "arbitration_task":
		return matchesArbitrationSubmissionReceipt(record, target, gradeID)
	}
	return false
}

func matchesReviewSubmissionReceipt(record Record, target auth.ResourceBoundary, gradeID string) bool {
	var receipt struct {
		Task struct {
			ID           string `json:"id"`
			ExamID       string `json:"exam_id"`
			SubmissionID string `json:"submission_id"`
		} `json:"task"`
		Grade struct {
			ID         string `json:"id"`
			TenantID   string `json:"tenant_id"`
			TaskID     string `json:"review_task_id"`
			ReviewerID string `json:"reviewer_id"`
		} `json:"human_grade"`
	}
	return json.Unmarshal(record.ResponseBody, &receipt) == nil && receipt.Grade.ID == gradeID &&
		receipt.Grade.TenantID == target.TenantID && receipt.Grade.ReviewerID == target.AssignedTo &&
		receipt.Grade.TaskID == target.ResourceID && receipt.Task.ID == target.ResourceID &&
		receipt.Task.ExamID == target.ExamID && receipt.Task.SubmissionID == target.SubmissionID
}

func writeReplayUnavailable(w http.ResponseWriter, r *http.Request) {
	httpx.Error(w, r, http.StatusForbidden, "access_scope_forbidden", "resource is outside the current data access scope")
}
