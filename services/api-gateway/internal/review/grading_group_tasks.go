package review

import (
	"context"
	"sort"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/segment"
)

// GradingGroupTaskRef 仅引用同答卷、同批阅区、同轮次且分配给本人的任务；成绩仍逐题提交。
type GradingGroupTaskRef struct {
	ID         string `json:"id"`
	QuestionID string `json:"question_id"`
	QuestionNo string `json:"question_no"`
	Status     string `json:"status"`
	Revision   int64  `json:"revision"`
}

type gradingGroupTaskReader interface {
	ListGradingGroupTasks(context.Context, string, string, string) ([]ReviewTask, error)
}

// 整区导航是可选补充；任务或资产读取失败时省略未核实的引用，不影响当前单题上下文。
func (h *Handler) gradingGroupTaskRefs(ctx context.Context, tenantID, reviewerID string, anchor ReviewTask, group *segment.GradingGroupCrop) []GradingGroupTaskRef {
	if anchor.TenantID != tenantID || anchor.AssignedTo != reviewerID || group == nil {
		return nil
	}
	reader, ok := h.store.(gradingGroupTaskReader)
	if !ok {
		return nil
	}
	images, ok := h.segmentImage.(segment.GradingGroupReader)
	if !ok {
		return nil
	}
	tasks, err := reader.ListGradingGroupTasks(ctx, tenantID, anchor.ID, reviewerID)
	if err != nil {
		return nil
	}
	allowed := map[string]bool{}
	for _, id := range group.QuestionIDs {
		allowed[id] = true
	}
	// 先按任务权限筛选，再批量读取这些题块的裁图。未通过范围核对的题块不能参与查询。
	visible := make([]ReviewTask, 0, len(tasks))
	segmentIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		if task.TenantID == tenantID && task.AssignedTo == reviewerID && task.SubmissionID == anchor.SubmissionID && task.ExamID == anchor.ExamID && task.GradeRound == anchor.GradeRound && task.Status != "cancelled" && allowed[task.QuestionID] {
			visible = append(visible, task)
			segmentIDs = append(segmentIDs, task.AnswerSegmentID)
		}
	}
	crops, err := segment.ReadGradingGroups(ctx, images, tenantID, segmentIDs)
	if err != nil {
		return nil
	}
	refs := []GradingGroupTaskRef{}
	seen := map[string]bool{}
	for _, task := range visible {
		if seen[task.QuestionID] {
			continue
		}
		other := crops[task.AnswerSegmentID]
		// 同名组可能跨答卷复用；资产和哈希必须相同，不能只按group_id聚合学生或不同配准版本。
		if other == nil || other.ID != group.ID || other.FileAssetID != group.FileAssetID || other.SHA256 != group.SHA256 {
			continue
		}
		seen[task.QuestionID] = true
		refs = append(refs, GradingGroupTaskRef{ID: task.ID, QuestionID: task.QuestionID, QuestionNo: task.QuestionNo, Status: task.Status, Revision: task.Revision})
	}
	sort.SliceStable(refs, func(i, j int) bool {
		if compared := compareGradingGroupQuestionNo(refs[i].QuestionNo, refs[j].QuestionNo); compared != 0 {
			return compared < 0
		}
		return refs[i].ID < refs[j].ID
	})
	return refs
}

func compareGradingGroupQuestionNo(first, second string) int {
	// 题号中的每段数字按数值比较，含小问时也保持 2(2) 在 2(10) 前；不用定长整数避免溢出。
	i, j := 0, 0
	for i < len(first) && j < len(second) {
		if first[i] >= '0' && first[i] <= '9' && second[j] >= '0' && second[j] <= '9' {
			left, right := i, j
			for i < len(first) && first[i] >= '0' && first[i] <= '9' {
				i++
			}
			for j < len(second) && second[j] >= '0' && second[j] <= '9' {
				j++
			}
			a, b := strings.TrimLeft(first[left:i], "0"), strings.TrimLeft(second[right:j], "0")
			if len(a) < len(b) {
				return -1
			}
			if len(a) > len(b) {
				return 1
			}
			if compared := strings.Compare(a, b); compared != 0 {
				return compared
			}
			continue
		}
		if first[i] < second[j] {
			return -1
		}
		if first[i] > second[j] {
			return 1
		}
		i++
		j++
	}
	if i < len(first) {
		return 1
	}
	if j < len(second) {
		return -1
	}
	return strings.Compare(first, second)
}

// ListGradingGroupTasks 只读取同配准整区、同评分运行及同轮次的本人任务，避免混入重新配准或重新评分的旧记录。
func (s *PostgresStore) ListGradingGroupTasks(ctx context.Context, tenantID, taskID, reviewerID string) ([]ReviewTask, error) {
	if !db.IsCanonicalUUID(taskID) {
		return []ReviewTask{}, nil
	}
	// 在一次查询中确定范围并取回任务。子查询隔离表别名，外层沿用单题的字段顺序。
	rows, err := s.db.QueryContext(ctx, `SELECT `+reviewTaskColumns+`
FROM (
SELECT rt.*
FROM review_task anchor
JOIN answer_segment origin ON origin.tenant_id=anchor.tenant_id AND origin.id=anchor.answer_segment_id AND origin.deleted_at IS NULL
JOIN answer_segment member ON member.tenant_id=origin.tenant_id AND member.submission_page_id=origin.submission_page_id
 AND member.registration_run_id IS NOT DISTINCT FROM origin.registration_run_id AND member.deleted_at IS NULL
 AND member.normalized_bbox->'grading_group'->>'id'=origin.normalized_bbox->'grading_group'->>'id'
 AND member.normalized_bbox->'grading_group'->>'file_asset_id'=origin.normalized_bbox->'grading_group'->>'file_asset_id'
 AND member.normalized_bbox->'grading_group'->>'sha256'=origin.normalized_bbox->'grading_group'->>'sha256'
JOIN review_task rt ON rt.tenant_id=member.tenant_id AND rt.answer_segment_id=member.id
 AND rt.scoring_run_id IS NOT DISTINCT FROM anchor.scoring_run_id AND rt.grade_round=anchor.grade_round
 AND rt.submission_id=anchor.submission_id AND rt.exam_id=anchor.exam_id
WHERE anchor.tenant_id=$1::uuid AND anchor.id=$2::uuid AND anchor.assigned_to=$3::uuid AND anchor.deleted_at IS NULL
 AND rt.assigned_to=$3::uuid AND rt.deleted_at IS NULL AND rt.status NOT IN ('cancelled')
) selected
ORDER BY selected.question_no,selected.id LIMIT 500`, tenantID, taskID, reviewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []ReviewTask{}
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// 先归还单连接，再一次补充全部考试标签。
	if err := s.hydrateTaskDisplayLabels(ctx, tenantID, tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

// 内存任务没有配准和整区资产索引；这里限制答卷、考试、教师和轮次，Handler 再逐项核对资产。
func (s *MemoryStore) ListGradingGroupTasks(_ context.Context, tenantID, taskID, reviewerID string) ([]ReviewTask, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	anchor, ok := s.tasks[key(tenantID, taskID)]
	if !ok || anchor.AssignedTo != reviewerID {
		return nil, ErrNotFound
	}
	tasks := []ReviewTask{}
	for _, task := range s.tasks {
		if task.TenantID == tenantID && task.AssignedTo == reviewerID && task.SubmissionID == anchor.SubmissionID && task.ExamID == anchor.ExamID && task.GradeRound == anchor.GradeRound && task.Status != "cancelled" {
			tasks = append(tasks, cloneTask(task))
		}
	}
	return tasks, nil
}
