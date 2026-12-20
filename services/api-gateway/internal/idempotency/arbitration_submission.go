package idempotency

import (
	"encoding/json"

	"edugrade-enterprise/services/api-gateway/internal/auth"
)

// 仲裁响应含两份资源和盲评材料。任务与终分都须对应当前授权的同一个会话、题段和负责人。
func matchesArbitrationSubmissionReceipt(record Record, target auth.ResourceBoundary, gradeID string) bool {
	type ownership struct {
		TenantID     string `json:"tenant_id"`
		ExamID       string `json:"exam_id"`
		SubmissionID string `json:"submission_id"`
		SessionID    string `json:"double_mark_session_id"`
		SegmentID    string `json:"answer_segment_id"`
	}
	var receipt struct {
		Task struct {
			ownership
			ID         string `json:"id"`
			AssignedTo string `json:"assigned_to"`
			Status     string `json:"status"`
		} `json:"arbitration_task"`
		Grade struct {
			ownership
			ID        string `json:"id"`
			TaskID    string `json:"arbitration_task_id"`
			CreatedBy string `json:"created_by"`
			Source    string `json:"source"`
		} `json:"final_grade"`
	}
	want := ownership{target.TenantID, target.ExamID, target.SubmissionID, target.DoubleMarkSessionID, target.AnswerSegmentID}
	return want.SessionID != "" && want.SegmentID != "" && want.ExamID != "" && want.SubmissionID != "" &&
		json.Unmarshal(record.ResponseBody, &receipt) == nil && receipt.Task.ownership == want && receipt.Grade.ownership == want &&
		receipt.Task.ID == target.ResourceID && receipt.Task.AssignedTo == target.AssignedTo && receipt.Task.Status == "submitted" &&
		receipt.Grade.ID == gradeID && receipt.Grade.TaskID == target.ResourceID && receipt.Grade.CreatedBy == target.AssignedTo && receipt.Grade.Source == "arbitration"
}
