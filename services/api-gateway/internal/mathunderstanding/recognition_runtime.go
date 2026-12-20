package mathunderstanding

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type recognitionRuntimeCompletion struct {
	Task        workerruntime.Task
	ActorID     string
	Input       CreateArtifactInput
	LeaseToken  string
	DurationMS  int
	PayloadHash string
}

// completeRuntimeArtifact 把识别产物、核验任务和原始租约完成放进同一事务。
// 最后接受结果时校验有效租约；失败时识别产物和后续核验任务都不能生效。
func (h *Handler) completeRuntimeArtifact(ctx context.Context, completion recognitionRuntimeCompletion) (Artifact, string, error) {
	switch store := h.artifacts.(type) {
	case *PostgresStore:
		return store.completeRuntimeArtifact(ctx, completion)
	case *MemoryStore:
		runtime, ok := h.runtime.(*workerruntime.MemoryStore)
		if !ok {
			return Artifact{}, "", ErrInvalidInput
		}
		return store.completeRuntimeArtifact(ctx, runtime, completion)
	default:
		return Artifact{}, "", ErrInvalidInput
	}
}

type memoryRecognitionSnapshot struct {
	current   map[string]Artifact
	artifacts map[string]Artifact
	next      int64
}

func (s *MemoryStore) recognitionSnapshotLocked() memoryRecognitionSnapshot {
	current := make(map[string]Artifact, len(s.current))
	for key, item := range s.current {
		current[key] = cloneArtifact(item)
	}
	artifacts := make(map[string]Artifact, len(s.artifacts))
	for key, item := range s.artifacts {
		artifacts[key] = cloneArtifact(item)
	}
	return memoryRecognitionSnapshot{current: current, artifacts: artifacts, next: s.next}
}

func (s *MemoryStore) restoreRecognitionSnapshotLocked(snapshot memoryRecognitionSnapshot) {
	s.current = snapshot.current
	s.artifacts = snapshot.artifacts
	s.next = snapshot.next
}

func (s *MemoryStore) completeRuntimeArtifact(ctx context.Context, runtime *workerruntime.MemoryStore, completion recognitionRuntimeCompletion) (Artifact, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot := s.recognitionSnapshotLocked()
	committed := false
	defer func() {
		if !committed {
			s.restoreRecognitionSnapshotLocked(snapshot)
		}
	}()
	var artifact Artifact
	verificationTaskID := ""
	err := runtime.RunAtomic(func(tx *workerruntime.MemoryTx) error {
		task, err := tx.LockTaskForCompletion(ctx, completion.Task.TenantID, completion.Task.ID, completion.LeaseToken)
		if err != nil {
			return err
		}
		if err := matchMathCompletionAttempt(ctx, task); err != nil {
			return err
		}
		if task.Status == workerruntime.StatusSucceeded {
			artifact, verificationTaskID, err = replayRecognitionCompletion(task, completion.LeaseToken, completion.PayloadHash, s.mathArtifactLocked(task.TenantID))
			return err
		}
		artifact, err = s.createArtifactLocked(completion.Task.TenantID, completion.Input)
		if err != nil {
			return err
		}
		if !sameRecognitionResult(artifact, completion.Input) {
			return workerruntime.ErrConflict
		}
		if len(artifact.Formulas) > 0 {
			key := "math-verification:" + artifact.ID + ":" + strconv.FormatInt(artifact.Version, 10) + ":0"
			verificationTask, taskErr := tx.CreateTask(ctx, artifact.TenantID, completion.ActorID, workerruntime.CreateTaskInput{
				TaskType: "evidence_verify", QueueName: "math-verification", SourceType: "math_understanding_artifact", SourceID: artifact.ID,
				Priority: 75, PayloadSchemaVersion: "math-verification-task-v1", IdempotencyKey: key, DedupeKey: key,
				MaxAttempts: 3, RetryBackoffSeconds: 30,
				Payload: map[string]any{"artifact_id": artifact.ID, "artifact_version": artifact.Version, "input_hash": artifact.InputHash, "correction_revision": 0},
			})
			if taskErr != nil {
				return taskErr
			}
			verificationTaskID = verificationTask.ID
		}
		receipt, err := completion.receipt(artifact, verificationTaskID)
		if err != nil {
			return err
		}
		_, err = tx.Complete(ctx, task.TenantID, task.ID, receipt)
		return err
	})
	if err != nil {
		return Artifact{}, "", err
	}
	committed = true
	return cloneArtifact(artifact), verificationTaskID, nil
}

func (s *PostgresStore) completeRuntimeArtifact(ctx context.Context, completion recognitionRuntimeCompletion) (Artifact, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Artifact{}, "", err
	}
	defer tx.Rollback()
	// 识别和核验都先锁题块，再锁任务。并发重试拿到锁后先读回执，再决定是否写产物。
	if err := lockMathCompletionSegment(ctx, tx, completion.Task.TenantID, completion.Input.AnswerSegmentID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Artifact{}, "", ErrInvalidInput
		}
		return Artifact{}, "", err
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, completion.Task.TenantID, completion.Task.ID, completion.LeaseToken)
	if err != nil {
		return Artifact{}, "", err
	}
	if err := matchMathCompletionAttempt(ctx, task); err != nil {
		return Artifact{}, "", err
	}
	if task.Status == workerruntime.StatusSucceeded {
		return replayRecognitionCompletion(task, completion.LeaseToken, completion.PayloadHash, s.mathArtifactInTx(ctx, tx, task.TenantID))
	}
	artifact, err := s.createArtifactInTx(ctx, tx, completion.Task.TenantID, completion.Input)
	if err != nil {
		return Artifact{}, "", err
	}
	if !sameRecognitionResult(artifact, completion.Input) {
		return Artifact{}, "", workerruntime.ErrConflict
	}
	verificationTaskID := ""
	if len(artifact.Formulas) > 0 {
		key := "math-verification:" + artifact.ID + ":" + strconv.FormatInt(artifact.Version, 10) + ":0"
		verificationTask, taskErr := workerruntime.CreateTaskInTx(ctx, tx, artifact.TenantID, completion.ActorID, workerruntime.CreateTaskInput{
			TaskType: "evidence_verify", QueueName: "math-verification", SourceType: "math_understanding_artifact", SourceID: artifact.ID,
			Priority: 75, PayloadSchemaVersion: "math-verification-task-v1", IdempotencyKey: key, DedupeKey: key,
			MaxAttempts: 3, RetryBackoffSeconds: 30,
			Payload: map[string]any{"artifact_id": artifact.ID, "artifact_version": artifact.Version, "input_hash": artifact.InputHash, "correction_revision": 0},
		})
		if taskErr != nil {
			return Artifact{}, "", taskErr
		}
		verificationTaskID = verificationTask.ID
	}
	receipt, err := completion.receipt(artifact, verificationTaskID)
	if err != nil {
		return Artifact{}, "", err
	}
	// 提交前再按数据库实际时间校验租约，失败会回滚产物和触发器创建的核验任务。
	if _, err = workerruntime.CompleteTaskInTx(ctx, tx, task.TenantID, task.ID, receipt); err != nil {
		return Artifact{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return Artifact{}, "", err
	}
	return artifact, verificationTaskID, nil
}

func (completion recognitionRuntimeCompletion) receipt(artifact Artifact, verificationTaskID string) (workerruntime.CompleteInput, error) {
	result := map[string]any{"artifact_id": artifact.ID, "artifact_version": artifact.Version, "input_hash": artifact.InputHash, "verification_task_id": verificationTaskID}
	if err := recordMathCompletion(result, completion.PayloadHash, artifact); err != nil {
		return workerruntime.CompleteInput{}, err
	}
	return workerruntime.CompleteInput{
		LeaseToken: completion.LeaseToken, ResultSchemaVersion: recognitionResultSchema, Result: result, DurationMS: completion.DurationMS,
	}, nil
}

func replayRecognitionCompletion(task workerruntime.Task, lease, payloadHash string, load mathArtifactLoader) (Artifact, string, error) {
	if err := checkMathCompletion(task, lease, recognitionResultSchema, payloadHash); err != nil {
		return Artifact{}, "", err
	}
	artifact, err := replayMathArtifact(task, load)
	verificationTaskID, ok := task.Result["verification_task_id"].(string)
	if err != nil || !ok {
		return Artifact{}, "", workerruntime.ErrConflict
	}
	return artifact, verificationTaskID, nil
}

// 同一输入哈希只标识图片来源；重放还必须与已接受的识别内容相同，不能把冲突公式伪装成原成功回执。
func sameRecognitionResult(artifact Artifact, input CreateArtifactInput) bool {
	existing, existingErr := json.Marshal(artifact.CreateArtifactInput)
	incoming, incomingErr := json.Marshal(input)
	return existingErr == nil && incomingErr == nil && bytes.Equal(existing, incoming)
}
