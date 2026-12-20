package subjective

import (
	"context"
	"database/sql"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

type rowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func validateWorkerCompletion(run GradingRun, task workerruntime.Task, prepared WorkerExecutionContext, input WorkerResultInput, grade Grade) error {
	if !workerRunActive(run) {
		return errors.Join(ErrWorkerCompletionRejected, workerruntime.ErrInvalidTransition)
	}
	if !runContextVersionMatches(run, prepared.Context) {
		return errors.Join(ErrWorkerCompletionRejected, ErrWorkerResultVersionConflict)
	}
	if run.TenantID != task.TenantID || task.ID != input.TaskID || task.SourceType != "subjective_grading_run" || task.SourceID != run.ID ||
		run.ID != prepared.Run.ID || run.RequestID != prepared.Run.RequestID || run.AnswerSegmentID != prepared.Run.AnswerSegmentID ||
		run.ExamQuestionSnapshotID != prepared.Run.ExamQuestionSnapshotID ||
		run.AnswerVersion != prepared.Run.AnswerVersion || run.QuestionID != prepared.Run.QuestionID || run.RubricVersion != prepared.Run.RubricVersion ||
		run.ModelVersion != prepared.Run.ModelVersion || run.PromptVersion != prepared.Run.PromptVersion || run.MinConfidence != prepared.Run.MinConfidence ||
		run.MathArtifactID != prepared.Run.MathArtifactID || run.MathArtifactVersion != prepared.Run.MathArtifactVersion ||
		run.MathCorrectionRevision != prepared.Run.MathCorrectionRevision || run.MathScoringVersion != prepared.Run.MathScoringVersion ||
		task.WorkerService != prepared.Task.WorkerService || task.WorkerInstanceID != prepared.Task.WorkerInstanceID ||
		grade.RunID != run.ID || grade.AnswerSegmentID != run.AnswerSegmentID || grade.QuestionID != run.QuestionID ||
		grade.AnswerVersion != run.AnswerVersion || grade.RubricVersion != run.RubricVersion || grade.ModelVersion != run.ModelVersion || grade.PromptVersion != run.PromptVersion ||
		grade.MathArtifactID != run.MathArtifactID || grade.MathArtifactVersion != run.MathArtifactVersion ||
		grade.MathCorrectionRevision != run.MathCorrectionRevision || grade.MathScoringVersion != run.MathScoringVersion ||
		grade.AdapterRequestID != run.RequestID || !workerResultMatchesRun(run, input) {
		return errors.Join(ErrWorkerCompletionRejected, ErrWorkerTaskMismatch)
	}
	return nil
}

func workerRunActive(run GradingRun) bool {
	return run.Status == RunQueued || run.Status == RunProcessing
}

func validateCompletionCapability(ctx context.Context, tenantID string, input WorkerResultInput) error {
	if task, ok := workerruntime.TaskCapabilityFromContext(ctx); ok &&
		(task.TenantID != tenantID || task.ID != input.TaskID || task.LeaseToken != input.LeaseToken) {
		return errors.Join(ErrWorkerCompletionRejected, ErrWorkerTaskMismatch)
	}
	return nil
}

func validateCompletionWorker(ctx context.Context, task workerruntime.Task) error {
	if capability, ok := workerruntime.TaskCapabilityFromContext(ctx); ok &&
		(capability.AttemptCount != task.AttemptCount || capability.WorkerService != task.WorkerService ||
			capability.WorkerInstanceID != task.WorkerInstanceID || capability.SourceType != task.SourceType || capability.SourceID != task.SourceID) {
		return errors.Join(ErrWorkerCompletionRejected, ErrWorkerTaskMismatch)
	}
	return nil
}

// CompleteWorkerAtomic 按来源锁、runtime 锁的顺序提交；失败或 panic 时两边都恢复原事实。
func (s *MemoryStore) CompleteWorkerAtomic(ctx context.Context, tenantID, actorID string, prepared WorkerExecutionContext, input WorkerResultInput, grade Grade, runtime workerCompletionRuntime) (result WorkerCompletionResult, err error) {
	if err := validateCompletionCapability(ctx, tenantID, input); err != nil {
		return result, err
	}
	runtimeStore, ok := runtime.(*workerruntime.MemoryStore)
	if !ok {
		return result, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	oldNext := s.next
	oldGrades := make(map[string][]Grade, len(s.grades))
	for key, value := range s.grades {
		oldGrades[key] = append([]Grade(nil), value...)
	}
	oldRuns := make(map[string]GradingRun, len(s.runs))
	for key, value := range s.runs {
		oldRuns[key] = value
	}
	committed := false
	defer func() {
		if !committed {
			s.next, s.grades, s.runs = oldNext, oldGrades, oldRuns
		}
	}()
	err = runtimeStore.RunAtomic(func(tx *workerruntime.MemoryTx) error {
		task, err := tx.LockTaskForCompletion(ctx, tenantID, input.TaskID, input.LeaseToken)
		if err != nil {
			return errors.Join(ErrWorkerCompletionRejected, err)
		}
		run, err := s.getRunLocked(tenantID, prepared.Run.ID)
		if err != nil {
			return err
		}
		if err := validateCompletionWorker(ctx, task); err != nil {
			return err
		}
		if task.Status == workerruntime.StatusSucceeded {
			result, err = replayWorkerCompletion(run, task, input, nil)
			return err
		}
		if run.ExamQuestionSnapshotID != "" {
			current, ok := s.contexts[key(tenantID, run.AnswerSegmentID)]
			if !ok || !runContextVersionMatches(run, current) {
				return errors.Join(ErrWorkerCompletionRejected, ErrWorkerResultVersionConflict)
			}
		}
		if err := validateWorkerCompletion(run, task, prepared, input, grade); err != nil {
			return err
		}
		if actorID == "" {
			actorID = task.CreatedBy
		}
		grade, err = s.createGradeLocked(tenantID, actorID, grade)
		if err != nil {
			return err
		}
		run, err = s.updateRunLocked(tenantID, run.ID, completedWorkerRunInput(grade, task, input))
		if err != nil {
			return err
		}
		complete, err := workerCompletionReceipt(run, grade, task, input)
		if err != nil {
			return err
		}
		task, err = tx.Complete(ctx, tenantID, input.TaskID, complete)
		if err != nil {
			return errors.Join(ErrWorkerCompletionRejected, err)
		}
		result = WorkerCompletionResult{Run: run, Grade: grade, Task: publicWorkerCompletionTask(task), Applied: true}
		return nil
	})
	committed = err == nil
	return result, err
}

// CompleteWorkerAtomic 把成绩、用量、运行终态和首次响应放入同一 PostgreSQL 事务。
// 先锁运行再锁任务。并发回调看到已完成任务时，只校验和读取回执。
func (s *PostgresStore) CompleteWorkerAtomic(ctx context.Context, tenantID, actorID string, prepared WorkerExecutionContext, input WorkerResultInput, grade Grade, _ workerCompletionRuntime) (WorkerCompletionResult, error) {
	if err := validateCompletionCapability(ctx, tenantID, input); err != nil {
		return WorkerCompletionResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	defer tx.Rollback()
	run, err := getRunInDB(ctx, tx, tenantID, prepared.Run.ID, true)
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, tenantID, input.TaskID, input.LeaseToken)
	if err != nil {
		return WorkerCompletionResult{}, errors.Join(ErrWorkerCompletionRejected, err)
	}
	if err := validateCompletionWorker(ctx, task); err != nil {
		return WorkerCompletionResult{}, err
	}
	if task.Status == workerruntime.StatusSucceeded {
		return replayWorkerCompletion(run, task, input, func() (Grade, error) {
			return loadLegacyCompletionGrade(ctx, tx, run, task)
		})
	}
	if err := validateWorkerCompletion(run, task, prepared, input, grade); err != nil {
		return WorkerCompletionResult{}, err
	}
	if run.ExamQuestionSnapshotID != "" {
		var current bool
		if prepared.Context.InputVersionID != "" {
			current, err = imageBindingCurrentInTx(ctx, tx, tenantID, run)
			if err != nil {
				return WorkerCompletionResult{}, err
			}
		} else {
			// 文本运行保存的版本须精确对应最新答案的 UUID，历史文本或别名仍视为版本冲突。
			if !db.IsCanonicalUUID(run.AnswerVersion) {
				return WorkerCompletionResult{}, errors.Join(ErrWorkerCompletionRejected, ErrWorkerResultVersionConflict)
			}
			// 必须先选最新答案再对版本，避免旧答案仍存在时接受过期回调。
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
SELECT 1 FROM answer_segment seg
JOIN question q ON q.tenant_id=seg.tenant_id AND q.id=seg.question_id AND q.deleted_at IS NULL
JOIN LATERAL (SELECT id,rubric_snapshot_json FROM exam_question_snapshot WHERE tenant_id=seg.tenant_id AND exam_id=q.exam_id AND question_id=q.id ORDER BY snapshot_version DESC,id DESC LIMIT 1) snapshot ON snapshot.id=$3::uuid AND snapshot.rubric_snapshot_json->>'version'=$4
JOIN LATERAL (SELECT id FROM answer_segment_answer WHERE tenant_id=seg.tenant_id AND answer_segment_id=seg.id AND deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT 1) answer ON answer.id=$5::uuid
WHERE seg.tenant_id=$1::uuid AND seg.id=$2::uuid AND seg.question_id=$6::uuid AND seg.deleted_at IS NULL
)`, tenantID, run.AnswerSegmentID, run.ExamQuestionSnapshotID, run.RubricVersion, run.AnswerVersion, run.QuestionID).Scan(&current); err != nil {
				return WorkerCompletionResult{}, err
			}
		}
		if !current {
			return WorkerCompletionResult{}, errors.Join(ErrWorkerCompletionRejected, ErrWorkerResultVersionConflict)
		}
	}
	if actorID == "" {
		actorID = task.CreatedBy
	}
	grade, err = createGradeInTx(ctx, tx, tenantID, actorID, grade)
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	run, err = updateRunInDB(ctx, tx, tenantID, run.ID, completedWorkerRunInput(grade, task, input))
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	complete, err := workerCompletionReceipt(run, grade, task, input)
	if err != nil {
		return WorkerCompletionResult{}, err
	}
	task, err = workerruntime.CompleteTaskInTx(ctx, tx, tenantID, input.TaskID, complete)
	if err != nil {
		return WorkerCompletionResult{}, errors.Join(ErrWorkerCompletionRejected, err)
	}
	// 回放在上方已返回。进程内执行没有 HTTP 身份，完成审计与成绩一起提交一次。
	if input.nativeAudit {
		if err := auth.AppendAuditInTx(ctx, tx, auth.AuditEvent{
			TenantID: tenantID, Action: "subjective.worker_completed",
			TargetType: "subjective_grading_run", TargetID: run.ID,
			Reason: "complete subjective worker result", UserAgent: "edugrade-worker", RequestID: run.RequestID,
		}); err != nil {
			return WorkerCompletionResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return WorkerCompletionResult{}, err
	}
	return WorkerCompletionResult{Run: run, Grade: grade, Task: publicWorkerCompletionTask(task), Applied: true}, nil
}

func completedWorkerRunInput(grade Grade, task workerruntime.Task, input WorkerResultInput) UpdateRunInput {
	return UpdateRunInput{Status: RunSucceeded, GradeID: grade.ID, AttemptCount: task.AttemptCount, ExecutionDiagnostics: diagnosticsFromOutput(input.Output, "")}
}

// MarkWorkerProcessing 用同一锁序检查任务后标记运行；不能让迟到的准备请求把成功运行改回 processing。
func (s *MemoryStore) MarkWorkerProcessing(ctx context.Context, tenantID, runID, taskID, leaseToken string, runtime workerExecutionRuntime) (GradingRun, workerruntime.Task, error) {
	if err := validateCompletionCapability(ctx, tenantID, WorkerResultInput{TaskID: taskID, LeaseToken: leaseToken}); err != nil {
		return GradingRun{}, workerruntime.Task{}, err
	}
	runtimeStore, ok := runtime.(*workerruntime.MemoryStore)
	if !ok {
		return GradingRun{}, workerruntime.Task{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var run GradingRun
	var task workerruntime.Task
	err := runtimeStore.RunAtomic(func(tx *workerruntime.MemoryTx) error {
		var err error
		run, err = s.getRunLocked(tenantID, runID)
		if err != nil {
			return err
		}
		task, err = tx.LockTaskForCompletion(ctx, tenantID, taskID, leaseToken)
		if err != nil {
			return errors.Join(ErrWorkerLeaseMismatch, err)
		}
		if task.Status == workerruntime.StatusSucceeded {
			return ErrWorkerLeaseMismatch
		}
		// 手工重新入队 runtime 不会生成新模型运行；终态 run 不能因此重新获得推理权限。
		if !workerRunActive(run) {
			return ErrWorkerLeaseMismatch
		}
		if task.SourceType != "subjective_grading_run" || task.SourceID != run.ID {
			return ErrWorkerTaskMismatch
		}
		if err := validateCompletionWorker(ctx, task); err != nil {
			return err
		}
		run, err = s.updateRunLocked(tenantID, run.ID, UpdateRunInput{Status: RunProcessing, AttemptCount: task.AttemptCount})
		return err
	})
	return run, task, err
}

// MarkWorkerProcessing 与结算保持运行锁、任务锁的顺序，状态检查和 processing 更新不能分开提交。
func (s *PostgresStore) MarkWorkerProcessing(ctx context.Context, tenantID, runID, taskID, leaseToken string, _ workerExecutionRuntime) (GradingRun, workerruntime.Task, error) {
	if err := validateCompletionCapability(ctx, tenantID, WorkerResultInput{TaskID: taskID, LeaseToken: leaseToken}); err != nil {
		return GradingRun{}, workerruntime.Task{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return GradingRun{}, workerruntime.Task{}, err
	}
	defer tx.Rollback()
	run, err := getRunInDB(ctx, tx, tenantID, runID, true)
	if err != nil {
		return run, workerruntime.Task{}, err
	}
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, tenantID, taskID, leaseToken)
	if err != nil {
		return run, task, errors.Join(ErrWorkerLeaseMismatch, err)
	}
	if task.Status == workerruntime.StatusSucceeded {
		return run, task, ErrWorkerLeaseMismatch
	}
	if !workerRunActive(run) {
		return run, task, ErrWorkerLeaseMismatch
	}
	if task.SourceType != "subjective_grading_run" || task.SourceID != run.ID {
		return run, task, ErrWorkerTaskMismatch
	}
	if err := validateCompletionWorker(ctx, task); err != nil {
		return run, task, err
	}
	run, err = updateRunInDB(ctx, tx, tenantID, runID, UpdateRunInput{Status: RunProcessing, AttemptCount: task.AttemptCount})
	if err != nil {
		return run, task, err
	}
	return run, task, tx.Commit()
}
