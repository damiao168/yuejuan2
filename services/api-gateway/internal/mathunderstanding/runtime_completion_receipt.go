package mathunderstanding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"edugrade-enterprise/services/api-gateway/internal/httpx"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const (
	recognitionResultSchema  = "math-understanding-result-v3"
	verificationResultSchema = "math-verification-result-v1"
)

type mathArtifactLoader func(string) (Artifact, error)

func (h *Handler) mathArtifactLoader(ctx context.Context, tenantID string) mathArtifactLoader {
	return func(id string) (Artifact, error) { return h.artifacts.GetArtifact(ctx, tenantID, id) }
}

func (s *MemoryStore) mathArtifactLocked(tenantID string) mathArtifactLoader {
	return func(id string) (Artifact, error) {
		artifact, ok := s.artifacts[tenantID+":"+id]
		if !ok {
			return Artifact{}, ErrNotFound
		}
		return cloneArtifact(artifact), nil
	}
}

func (s *PostgresStore) mathArtifactInTx(ctx context.Context, tx artifactQueryRower, tenantID string) mathArtifactLoader {
	return func(id string) (Artifact, error) { return s.getArtifact(ctx, tx, tenantID, "id=$2::uuid", id) }
}

func lockMathCompletionSegment(ctx context.Context, tx artifactQueryRower, tenantID, id string) error {
	var lockedID string
	return tx.QueryRowContext(ctx, `SELECT id::text FROM answer_segment WHERE tenant_id=$1::uuid AND id=$2::uuid FOR UPDATE`, tenantID, id).Scan(&lockedID)
}

func mathCompletionFingerprint(value any) (string, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(body)
	return hex.EncodeToString(hash[:]), nil
}

func requireMathCompletionBodyLease(w http.ResponseWriter, r *http.Request, lease string) bool {
	task, ok := workerruntime.TaskCapabilityFromContext(r.Context())
	if ok && task.LeaseToken != lease {
		httpx.Error(w, r, http.StatusForbidden, "worker_scope_forbidden", "worker task capability does not match the submitted lease")
		return false
	}
	return true
}

func matchMathCompletionAttempt(ctx context.Context, task workerruntime.Task) error {
	scoped, ok := workerruntime.TaskCapabilityFromContext(ctx)
	if ok && (task.ID != scoped.ID || task.TenantID != scoped.TenantID || task.AttemptCount != scoped.AttemptCount ||
		task.LeaseToken != scoped.LeaseToken || task.WorkerService != scoped.WorkerService || task.WorkerInstanceID != scoped.WorkerInstanceID) {
		return workerruntime.ErrLeaseMismatch
	}
	return nil
}

// 回执只保留证据指纹和产物定位信息。duration_ms 属于本次调用的耗时，成功后保留首次尝试的值。
func recordMathCompletion(result map[string]any, payloadHash string, artifact Artifact) error {
	result["callback_payload_sha256"] = payloadHash
	if artifact.ID != "" {
		hash, err := mathCompletionFingerprint(artifact)
		if err != nil {
			return err
		}
		result["artifact_sha256"] = hash
		result["artifact_was_current"] = artifact.IsCurrent
	}
	return nil
}

func checkMathCompletion(task workerruntime.Task, lease, schema, payloadHash string) error {
	if task.LeaseToken != lease {
		return workerruntime.ErrLeaseMismatch
	}
	// 旧任务的元数据无法证明原始请求内容，尤其是只记录 superseded 的核验结果。
	if task.Status != workerruntime.StatusSucceeded || task.ResultSchemaVersion != schema || payloadHash == "" || stringPayload(task.Result, "callback_payload_sha256") != payloadHash {
		return workerruntime.ErrConflict
	}
	return nil
}

func replayMathArtifact(task workerruntime.Task, load mathArtifactLoader) (Artifact, error) {
	id := stringPayload(task.Result, "artifact_id")
	version, versionOK := int64Payload(task.Result, "artifact_version")
	wasCurrent, currentOK := task.Result["artifact_was_current"].(bool)
	if id == "" || !versionOK || !currentOK {
		return Artifact{}, workerruntime.ErrConflict
	}
	artifact, err := load(id)
	if err != nil || artifact.Version != version {
		return Artifact{}, workerruntime.ErrConflict
	}
	// 当前指针可以被新裁切、教师纠正或核验替换。重放只读取已接受的历史产物和当时的指针标记。
	artifact.IsCurrent = wasCurrent
	hash, err := mathCompletionFingerprint(artifact)
	if err != nil || hash != stringPayload(task.Result, "artifact_sha256") {
		return Artifact{}, workerruntime.ErrConflict
	}
	return artifact, nil
}
