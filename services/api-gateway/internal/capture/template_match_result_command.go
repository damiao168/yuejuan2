package capture

import (
	"context"
	"encoding/json"

	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

const templateMatchResultReceiptVersion = "page-template-match-result-v2"

type templateMatchResultResponse struct {
	Run              TemplateMatchRun  `json:"run"`
	RegistrationRuns []RegistrationRun `json:"registration_runs"`
}

func validTemplateMatchResult(input TemplateMatchResultInput) bool {
	decision := input.Decision == "matched" || input.Decision == "ambiguous" || input.Decision == "unknown"
	return decision && input.Score >= 0 && input.Score <= 1 && input.Margin >= 0 && input.Margin <= 1
}

func templateMatchOwnsTask(run TemplateMatchRun, task workerruntime.Task) bool {
	return task.SourceType == "page_template_match_run" && task.SourceID == run.ID && run.RuntimeTaskID == task.ID
}

func templateMatchCompletion(input TemplateMatchResultInput, task workerruntime.Task, response templateMatchResultResponse) (workerruntime.CompleteInput, templateMatchResultResponse, error) {
	// 指纹保留原始候选、模板哈希和决策。任务和租约已单独校验，耗时变化可重放。
	request := input
	request.TaskID, request.LeaseToken, request.DurationMS = "", "", 0
	fingerprint, err := workerruntime.ResultPayloadHash(templateMatchResultReceiptVersion, map[string]any{"result": request})
	if err != nil {
		return workerruntime.CompleteInput{}, templateMatchResultResponse{}, ErrInvalidInput
	}
	completion := workerruntime.CompleteInput{
		LeaseToken: input.LeaseToken, ResultSchemaVersion: templateMatchResultReceiptVersion, DurationMS: input.DurationMS,
	}
	if task.Status == workerruntime.StatusSucceeded {
		// v1 只保存决策摘要，无法确认完整请求。v2 使用首次响应，以免读到下游配准的新状态。
		snapshot, _ := task.Result["response_json"].(string)
		if task.ResultSchemaVersion != templateMatchResultReceiptVersion || task.Result["request_hash"] != fingerprint ||
			json.Unmarshal([]byte(snapshot), &response) != nil || !templateMatchOwnsTask(response.Run, task) {
			return workerruntime.CompleteInput{}, templateMatchResultResponse{}, workerruntime.ErrConflict
		}
		completion.Result = task.Result
		return completion, response, nil
	}
	raw, err := json.Marshal(response)
	if err != nil {
		return workerruntime.CompleteInput{}, templateMatchResultResponse{}, err
	}
	// 保存序列化后的响应，回放时 JSONB 重排字段不会改变回执哈希。
	completion.Result = map[string]any{
		"template_match_run_id": response.Run.ID, "result_version": input.ResultVersion,
		"decision": response.Run.Decision, "selected_template_id": response.Run.SelectedTemplateID,
		"score": response.Run.Score, "margin": response.Run.Margin,
		"request_hash": fingerprint, "response_json": string(raw),
	}
	return completion, response, nil
}

// SubmitTemplateMatchResultCommand 先锁领域记录。运行时接受回执后才替换内存中的匹配结果。
func (s *MemoryStore) SubmitTemplateMatchResultCommand(ctx context.Context, tenantID, runID string, input TemplateMatchResultInput, runtime workerruntime.Store) (TemplateMatchRun, []RegistrationRun, bool, error) {
	atomic, ok := runtime.(*workerruntime.MemoryStore)
	if !ok {
		return TemplateMatchRun{}, nil, false, ErrInvalidTransition
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, exists := s.templateMatches[runID]
	if !exists {
		return TemplateMatchRun{}, nil, false, ErrNotFound
	}
	var response templateMatchResultResponse
	var applied bool
	err := atomic.RunAtomic(func(tx *workerruntime.MemoryTx) error {
		task, err := tx.LockTaskForCompletion(ctx, tenantID, input.TaskID, input.LeaseToken)
		if err != nil {
			return err
		}
		if !templateMatchOwnsTask(current, task) {
			return workerruntime.ErrConflict
		}
		applied = task.Status != workerruntime.StatusSucceeded
		if applied {
			if current.ProcessingStatus == "completed" {
				return ErrConflict
			}
			if current.ProcessingStatus != "processing" && current.ProcessingStatus != "retryable_error" {
				return ErrInvalidTransition
			}
			if !validTemplateMatchResult(input) {
				return ErrInvalidInput
			}
			response = templateMatchResultResponse{Run: memoryTemplateMatchResult(current, input), RegistrationRuns: []RegistrationRun{}}
		}
		completion, accepted, err := templateMatchCompletion(input, task, response)
		if err != nil {
			return err
		}
		if _, err = tx.Complete(ctx, tenantID, input.TaskID, completion); err != nil {
			return err
		}
		response = accepted
		if applied {
			s.templateMatches[runID] = response.Run
		}
		return nil
	})
	if err != nil {
		return TemplateMatchRun{}, nil, false, err
	}
	return response.Run, response.RegistrationRuns, applied, nil
}
