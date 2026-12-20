package mathunderstanding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

// 一次完成命令绑定冻结输入、核验结果和租约元数据；跨后端传递时不能拆换其中某一版本。
type verifiedRuntimeCompletion struct {
	Task               workerruntime.Task
	Parent             Artifact
	CorrectionRevision int64
	Contract           CreateArtifactInput
	Quality            map[string]any
	LeaseToken         string
	DurationMS         int
	PayloadHash        string
}

// 激活验证结果与完成 worker 租约必须一起成功。
// 验证期间新增了教师修订或识别版本时，过期任务只记录已完成，不把结果设为当前证据。
func (h *Handler) completeVerifiedRuntime(ctx context.Context, completion verifiedRuntimeCompletion) (Artifact, bool, error) {
	switch store := h.artifacts.(type) {
	case *PostgresStore:
		return store.completeVerifiedRuntime(ctx, completion)
	case *MemoryStore:
		runtime, runtimeOK := h.runtime.(*workerruntime.MemoryStore)
		corrections, correctionOK := h.corrections.(*MemoryCorrectionStore)
		if !runtimeOK || !correctionOK || corrections.artifacts != store {
			return Artifact{}, false, ErrInvalidInput
		}
		return store.completeVerifiedRuntime(ctx, runtime, corrections, completion)
	default:
		return Artifact{}, false, ErrInvalidInput
	}
}

type memoryVerificationActivation struct {
	storedParent    Artifact
	existing        Artifact
	previousCurrent Artifact
	previousNext    int64
	superseded      bool
}

func (s *MemoryStore) completeVerifiedRuntime(ctx context.Context, runtime *workerruntime.MemoryStore, corrections *MemoryCorrectionStore, completion verifiedRuntimeCompletion) (Artifact, bool, error) {
	// 保持证据写锁、修订读锁、运行时原子锁的顺序，失败恢复也在前两把锁内。
	s.mu.Lock()
	defer s.mu.Unlock()
	corrections.mu.RLock()
	defer corrections.mu.RUnlock()
	var derived Artifact
	var superseded bool
	err := runtime.RunAtomic(func(tx *workerruntime.MemoryTx) error {
		task, err := tx.LockTaskForCompletion(ctx, completion.Task.TenantID, completion.Task.ID, completion.LeaseToken)
		if err != nil {
			return err
		}
		if err := matchMathCompletionAttempt(ctx, task); err != nil {
			return err
		}
		if task.Status == workerruntime.StatusSucceeded {
			derived, superseded, err = replayVerificationCompletion(task, completion.LeaseToken, completion.PayloadHash, s.mathArtifactLocked(task.TenantID))
			return err
		}
		activation, err := s.memoryVerificationActivationLocked(corrections, completion)
		if err != nil {
			return err
		}
		superseded = activation.superseded
		derived, err = s.activateMemoryVerificationLocked(completion, superseded)
		if err == nil {
			var receipt workerruntime.CompleteInput
			receipt, err = completion.receipt(derived, superseded)
			if err == nil {
				_, err = tx.Complete(ctx, task.TenantID, task.ID, receipt)
			}
		}
		s.restoreMemoryVerificationActivationLocked(completion, activation, derived, err)
		return err
	})
	return cloneArtifact(derived), superseded, err
}

func (s *MemoryStore) memoryVerificationActivationLocked(corrections *MemoryCorrectionStore, completion verifiedRuntimeCompletion) (memoryVerificationActivation, error) {
	items := corrections.items[completion.Task.TenantID+":"+completion.Parent.ID]
	latestRevision := int64(len(items))
	storedParent, ok := s.artifacts[completion.Task.TenantID+":"+completion.Parent.ID]
	if !ok {
		return memoryVerificationActivation{}, ErrNotFound
	}
	var existing Artifact
	for _, item := range s.artifacts {
		if item.TenantID == completion.Task.TenantID && item.ParentArtifactID == completion.Parent.ID && item.CorrectionRevision == completion.CorrectionRevision {
			existing = item
		}
	}
	superseded := latestRevision != completion.CorrectionRevision || (!storedParent.IsCurrent && existing.ID == "")
	return memoryVerificationActivation{
		storedParent: storedParent, existing: existing, superseded: superseded,
		previousCurrent: s.current[completion.Task.TenantID+":"+completion.Parent.AnswerSegmentID], previousNext: s.next,
	}, nil
}

func (s *MemoryStore) activateMemoryVerificationLocked(completion verifiedRuntimeCompletion, superseded bool) (Artifact, error) {
	if superseded {
		return Artifact{}, nil
	}
	derived, err := s.createDerivedArtifactLocked(completion.Task.TenantID, completion.Parent.ID, completion.CorrectionRevision, completion.Contract, completion.Quality)
	if err != nil {
		return derived, err
	}
	if !sameDerivedResult(derived, completion.Contract, completion.Quality) {
		return derived, workerruntime.ErrConflict
	}
	return derived, nil
}

func (s *MemoryStore) restoreMemoryVerificationActivationLocked(completion verifiedRuntimeCompletion, activation memoryVerificationActivation, derived Artifact, err error) {
	// 仅撤销本次新建结果；失败重试不能删除之前已接受的派生证据，也不能消耗版本计数。
	if err != nil && activation.existing.ID == "" && derived.ID != "" {
		delete(s.artifacts, completion.Task.TenantID+":"+derived.ID)
		s.artifacts[completion.Task.TenantID+":"+completion.Parent.ID] = activation.storedParent
		s.current[completion.Task.TenantID+":"+completion.Parent.AnswerSegmentID] = activation.previousCurrent
		s.next = activation.previousNext
	}
}

func (s *PostgresStore) completeVerifiedRuntime(ctx context.Context, completion verifiedRuntimeCompletion) (Artifact, bool, error) {
	task, parent, revision := completion.Task, completion.Parent, completion.CorrectionRevision
	input, quality := completion.Contract, completion.Quality
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Artifact{}, false, err
	}
	defer tx.Rollback()
	if err := lockMathCompletionSegment(ctx, tx, task.TenantID, parent.AnswerSegmentID); err != nil {
		return Artifact{}, false, err
	}
	task, err = workerruntime.LockTaskForCompletionInTx(ctx, tx, task.TenantID, task.ID, completion.LeaseToken)
	if err != nil {
		return Artifact{}, false, err
	}
	if err := matchMathCompletionAttempt(ctx, task); err != nil {
		return Artifact{}, false, err
	}
	if task.Status == workerruntime.StatusSucceeded {
		return replayVerificationCompletion(task, completion.LeaseToken, completion.PayloadHash, s.mathArtifactInTx(ctx, tx, task.TenantID))
	}
	var current bool
	if err = tx.QueryRowContext(ctx, `SELECT is_current FROM math_understanding_artifact WHERE tenant_id=$1::uuid AND id=$2::uuid FOR UPDATE`, task.TenantID, parent.ID).Scan(&current); err != nil {
		return Artifact{}, false, err
	}
	var latestRevision int64
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(revision),0) FROM math_understanding_correction WHERE tenant_id=$1::uuid AND artifact_id=$2::uuid`, task.TenantID, parent.ID).Scan(&latestRevision); err != nil {
		return Artifact{}, false, err
	}
	var existing bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM math_understanding_artifact WHERE tenant_id=$1::uuid AND parent_artifact_id=$2::uuid AND correction_revision=$3 AND stage='verified')`, task.TenantID, parent.ID, revision).Scan(&existing); err != nil {
		return Artifact{}, false, err
	}
	// 同版本证据可能已由其他任务生成。父记录被替代且没有同版本结果，或修订号已改变时，不能激活本次结果。
	superseded := latestRevision != revision || (!current && !existing)
	var derived Artifact
	if !superseded {
		derived, err = s.createDerivedArtifactInTx(ctx, tx, task.TenantID, parent.ID, revision, input, quality)
		if err != nil {
			return Artifact{}, false, err
		}
		if !sameDerivedResult(derived, input, quality) {
			return Artifact{}, false, workerruntime.ErrConflict
		}
	}
	receipt, err := completion.receipt(derived, superseded)
	if err != nil {
		return Artifact{}, false, err
	}
	if _, err = workerruntime.CompleteTaskInTx(ctx, tx, task.TenantID, task.ID, receipt); err != nil {
		return Artifact{}, false, err
	}
	return derived, superseded, tx.Commit()
}

func sameDerivedResult(derived Artifact, input CreateArtifactInput, quality map[string]any) bool {
	existing, err := json.Marshal(derived.CreateArtifactInput)
	incoming, inputErr := json.Marshal(input)
	existingQuality, qualityErr := json.Marshal(derived.QualitySummary)
	incomingQuality, incomingErr := json.Marshal(cloneMap(quality))
	return errors.Join(err, inputErr, qualityErr, incomingErr) == nil && bytes.Equal(existing, incoming) && bytes.Equal(existingQuality, incomingQuality)
}

func (completion verifiedRuntimeCompletion) receipt(derived Artifact, superseded bool) (workerruntime.CompleteInput, error) {
	result := map[string]any{"correction_revision": completion.CorrectionRevision, "superseded": superseded}
	if superseded {
		result["artifact_id"], result["artifact_version"] = completion.Parent.ID, completion.Parent.Version
	} else {
		result["artifact_id"], result["artifact_version"], result["parent_artifact_id"] = derived.ID, derived.Version, completion.Parent.ID
	}
	if err := recordMathCompletion(result, completion.PayloadHash, derived); err != nil {
		return workerruntime.CompleteInput{}, err
	}
	return workerruntime.CompleteInput{
		LeaseToken: completion.LeaseToken, ResultSchemaVersion: verificationResultSchema, Result: result, DurationMS: completion.DurationMS,
	}, nil
}

func replayVerificationCompletion(task workerruntime.Task, lease, payloadHash string, load mathArtifactLoader) (Artifact, bool, error) {
	if err := checkMathCompletion(task, lease, verificationResultSchema, payloadHash); err != nil {
		return Artifact{}, false, err
	}
	superseded, ok := task.Result["superseded"].(bool)
	if !ok {
		return Artifact{}, false, workerruntime.ErrConflict
	}
	if superseded {
		return Artifact{}, true, nil
	}
	artifact, err := replayMathArtifact(task, load)
	return artifact, false, err
}
