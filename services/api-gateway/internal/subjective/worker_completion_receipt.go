package subjective

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const workerCompletionSnapshotKey = "subjective_response_v1"

type workerCompletionSnapshot struct {
	Run            GradingRun `json:"run"`
	Grade          Grade      `json:"grade"`
	LeaseExpiresAt *time.Time `json:"lease_expires_at,omitempty"`
}

func workerResultHash(input WorkerResultInput) (string, error) {
	if input.resultHash != "" {
		return input.resultHash, nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func workerCompletionInput(runID, gradeID string, input WorkerResultInput) (workerruntime.CompleteInput, error) {
	hash, err := workerResultHash(input)
	if err != nil {
		return workerruntime.CompleteInput{}, err
	}
	return workerruntime.CompleteInput{LeaseToken: input.LeaseToken, ResultSchemaVersion: input.ResultSchemaVersion,
		Result: map[string]any{"run_id": runID, "grade_id": gradeID, "worker_result_hash": hash}, DurationMS: input.DurationMS}, nil
}

func workerCompletionReceipt(run GradingRun, grade Grade, task workerruntime.Task, input WorkerResultInput) (workerruntime.CompleteInput, error) {
	complete, err := workerCompletionInput(run.ID, grade.ID, input)
	if err != nil {
		return workerruntime.CompleteInput{}, err
	}
	// 保留首次成绩和运行响应。任务成功后保持终态，租约到期时间也按首次响应保存。
	raw, err := json.Marshal(workerCompletionSnapshot{Run: run, Grade: grade, LeaseExpiresAt: task.LeaseExpiresAt})
	if err != nil {
		return workerruntime.CompleteInput{}, err
	}
	complete.Result[workerCompletionSnapshotKey] = string(raw)
	return complete, nil
}

func publicWorkerCompletionTask(task workerruntime.Task) workerruntime.Task {
	// 回调继续返回原有的任务结果摘要，避免把成绩和证据重复放入 task.result。
	task.Result = map[string]any{
		"run_id": task.Result["run_id"], "grade_id": task.Result["grade_id"], "worker_result_hash": task.Result["worker_result_hash"],
	}
	return task
}

func replayWorkerCompletion(run GradingRun, task workerruntime.Task, input WorkerResultInput, loadLegacyGrade func() (Grade, error)) (WorkerCompletionResult, error) {
	conflict := errors.Join(ErrWorkerCompletionRejected, workerruntime.ErrConflict)
	if run.Status != RunSucceeded || run.GradeID == "" || task.CompletedAt == nil || task.AttemptCount <= 0 ||
		task.Status != workerruntime.StatusSucceeded || task.TenantID != run.TenantID || task.ID != input.TaskID ||
		task.SourceType != "subjective_grading_run" || task.SourceID != run.ID || task.ResultSchemaVersion != input.ResultSchemaVersion {
		return WorkerCompletionResult{}, conflict
	}
	complete, err := workerCompletionInput(run.ID, run.GradeID, input)
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	stored, hasSnapshot := task.Result[workerCompletionSnapshotKey]
	if hasSnapshot {
		complete.Result[workerCompletionSnapshotKey] = stored
	}
	// 请求哈希覆盖结算前的完整结果，runtime 哈希再绑定对应的来源、成绩和响应快照。
	hash, err := workerruntime.ResultPayloadHash(complete.ResultSchemaVersion, complete.Result)
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	if hash != task.ResultPayloadHash || len(task.Result) != len(complete.Result) ||
		task.Result["worker_result_hash"] != complete.Result["worker_result_hash"] ||
		task.Result["run_id"] != run.ID || task.Result["grade_id"] != run.GradeID {
		return WorkerCompletionResult{}, conflict
	}
	var snapshot workerCompletionSnapshot
	if hasSnapshot {
		raw, ok := stored.(string)
		if !ok {
			return WorkerCompletionResult{}, conflict
		}
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&snapshot) != nil {
			return WorkerCompletionResult{}, conflict
		}
	} else {
		if loadLegacyGrade == nil {
			return WorkerCompletionResult{}, conflict
		}
		snapshot.Grade, err = loadLegacyGrade()
		if errors.Is(err, ErrNotFound) {
			return WorkerCompletionResult{}, conflict
		}
		if err != nil {
			return WorkerCompletionResult{}, err
		}
		snapshot.Run, snapshot.LeaseExpiresAt = run, task.LeaseExpiresAt
	}
	if snapshot.Run.ID != run.ID || snapshot.Run.TenantID != run.TenantID || snapshot.Run.Status != RunSucceeded ||
		snapshot.Run.GradeID != run.GradeID || snapshot.Run.AttemptCount != task.AttemptCount ||
		snapshot.Grade.ID != run.GradeID || snapshot.Grade.TenantID != run.TenantID || snapshot.Grade.RunID != run.ID ||
		snapshot.Grade.AdapterRequestID != snapshot.Run.RequestID || !workerResultMatchesRun(snapshot.Run, input) {
		return WorkerCompletionResult{}, conflict
	}
	task.LeaseExpiresAt = snapshot.LeaseExpiresAt
	return WorkerCompletionResult{Run: snapshot.Run, Grade: snapshot.Grade, Task: publicWorkerCompletionTask(task)}, nil
}

func loadLegacyCompletionGrade(ctx context.Context, tx *sql.Tx, run GradingRun, task workerruntime.Task) (Grade, error) {
	// 旧回执只有请求指纹。只有任务、运行和成绩仍是同一完成事务写入的行版本，才可由原事实还原响应。
	// 单事务恢复也会重写 xmin，因此还核对首次写入时的时间关系。成绩在校验后保持共享锁直至读取结束。
	var id string
	err := tx.QueryRowContext(ctx, `
SELECT grade.id::text
FROM ai_grade grade
JOIN subjective_grading_run run ON run.tenant_id=grade.tenant_id AND run.grade_id=grade.id
JOIN agent_worker_task task ON task.tenant_id=run.tenant_id AND task.source_type='subjective_grading_run' AND task.source_id=run.id
WHERE run.tenant_id=$1::uuid AND run.id=$2::uuid AND task.id=$3::uuid
  AND grade.adapter_request_id=run.request_id AND grade.deleted_at IS NULL
  AND run.xmin=task.xmin AND grade.xmin=task.xmin
  AND grade.created_at=grade.updated_at AND grade.created_at=run.completed_at AND run.completed_at=run.updated_at
  AND task.completed_at=task.updated_at AND task.completed_at>=run.completed_at AND task.lease_expires_at>task.completed_at
FOR SHARE OF grade`, run.TenantID, run.ID, task.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Grade{}, ErrNotFound
	}
	if err != nil {
		return Grade{}, err
	}
	return getGradeByRequestInDB(ctx, tx, run.TenantID, run.RequestID)
}
