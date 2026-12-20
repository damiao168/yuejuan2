package answergroup

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (s *PostgresStore) Confirm(ctx context.Context, tenantID, groupID, actorID string, input ConfirmInput) (Group, []Candidate, error) {
	if s.db == nil || !validIDs(tenantID, groupID, actorID) || input.ExpectedRevision <= 0 {
		return Group{}, nil, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, nil, err
	}
	defer tx.Rollback()
	group, err := s.loadGroup(ctx, tx, tenantID, groupID, true)
	if err != nil {
		return Group{}, nil, err
	}
	if group.RepresentationVersion != s.provider.Version() || group.AlgorithmVersion != DefaultAlgorithmVersion {
		return Group{}, nil, ErrStateConflict
	}
	refreshReadiness(&group)
	if group.Decision == nil || group.Decision.Revision != input.ExpectedRevision {
		return Group{}, nil, ErrRevisionConflict
	}
	if !group.CanConfirm {
		return Group{}, nil, ErrSamplingIncomplete
	}
	if err := s.validateConfirmationSources(ctx, tx, tenantID, group); err != nil {
		return Group{}, nil, err
	}
	now, rollback := time.Now().UTC(), uuid.NewString()
	created, err := insertConfirmedGroupCandidates(ctx, tx, tenantID, groupID, actorID, rollback, now, group)
	if err != nil {
		return Group{}, nil, err
	}
	result, err := tx.ExecContext(ctx, `
UPDATE answer_group_decision SET confirmed_by=$4::uuid,confirmed_at=$5,rollback_reference=$6::uuid,
  sample_size=$7,updated_by=$4::uuid,updated_at=$5
WHERE tenant_id=$1::uuid AND group_id=$2::uuid AND revision=$3 AND confirmed_at IS NULL`,
		tenantID, groupID, input.ExpectedRevision, actorID, now, rollback, group.ReviewedSampleCount)
	if err != nil {
		return Group{}, nil, err
	}
	if count, countErr := result.RowsAffected(); countErr != nil || count != 1 {
		return Group{}, nil, ErrRevisionConflict
	}
	// 确认只发布可追溯的分组候选；候选仍需下游人工评分流程处理，不代表最终成绩。
	if _, err = tx.ExecContext(ctx, `UPDATE answer_group SET status='confirmed',updated_at=$3 WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, groupID, now); err != nil {
		return Group{}, nil, err
	}
	if err = insertOutbox(ctx, tx, tenantID, groupID, "answer_group.confirmed", map[string]any{
		"actor_id": actorID, "group_id": groupID, "affected_count": len(created),
		"algorithm_version": group.AlgorithmVersion, "representation_version": group.RepresentationVersion,
		"decision_revision": group.Decision.Revision, "rollback_reference": rollback,
	}); err != nil {
		return Group{}, nil, err
	}
	group, err = s.loadGroup(ctx, tx, tenantID, groupID, false)
	if err != nil {
		return Group{}, nil, err
	}
	if err = tx.Commit(); err != nil {
		return Group{}, nil, err
	}
	return group, created, nil
}

func insertConfirmedGroupCandidates(ctx context.Context, tx *sql.Tx, tenantID, groupID, actorID, rollback string, now time.Time, group Group) ([]Candidate, error) {
	scoreJSON, err := json.Marshal(group.Decision.ScoreCandidate)
	if err != nil {
		return nil, err
	}
	rubricJSON, err := json.Marshal(group.Decision.RubricSelection)
	if err != nil {
		return nil, err
	}
	created := make([]Candidate, len(group.Members))
	candidateIDs := make([]string, len(created))
	submissionIDs := make([]string, len(created))
	segmentIDs := make([]string, len(created))
	for i, member := range group.Members {
		candidateIDs[i], submissionIDs[i], segmentIDs[i] = uuid.NewString(), member.SubmissionID, member.SegmentID
		created[i] = Candidate{ID: candidateIDs[i], GroupID: groupID, SubmissionID: member.SubmissionID,
			SegmentID: member.SegmentID, DecisionRevision: group.Decision.Revision, Kind: CandidateGroupScore,
			ScoreCandidate: cloneMap(group.Decision.ScoreCandidate), RubricSelection: cloneMap(group.Decision.RubricSelection),
			Status: CandidateActive, AlgorithmVersion: group.AlgorithmVersion, RollbackReference: rollback, CreatedAt: now}
	}
	// 使用锁内已校验的成员，维持候选和返回顺序一一对应。候选、确认状态及事件共用一个事务。
	result, err := tx.ExecContext(ctx, `
INSERT INTO answer_group_automation_candidate(
  id,tenant_id,group_id,submission_id,segment_id,decision_revision,candidate_kind,
  score_candidate_json,rubric_selection_json,status,algorithm_version,rollback_reference,created_by
)
SELECT member.id,$1::uuid,$2::uuid,member.submission_id,member.segment_id,$3,'group_score',
       $4::jsonb,$5::jsonb,'active',$6,$7::uuid,$8::uuid
FROM unnest($9::uuid[],$10::uuid[],$11::uuid[]) WITH ORDINALITY AS member(id,submission_id,segment_id,position)
ORDER BY member.position`,
		tenantID, groupID, group.Decision.Revision, scoreJSON, rubricJSON, group.AlgorithmVersion, rollback, actorID,
		candidateIDs, submissionIDs, segmentIDs)
	if err != nil {
		return nil, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if count != int64(len(created)) {
		return nil, ErrRevisionConflict
	}
	return created, nil
}

func (s *PostgresStore) Rollback(ctx context.Context, tenantID, groupID, actorID string, input RollbackInput) (Group, []Candidate, error) {
	input.RollbackReference, input.Reason = strings.TrimSpace(input.RollbackReference), strings.TrimSpace(input.Reason)
	if s.db == nil || !validIDs(tenantID, groupID, actorID, input.RollbackReference) || input.Reason == "" || len(input.Reason) > 4000 {
		return Group{}, nil, ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Group{}, nil, err
	}
	defer tx.Rollback()
	group, err := s.loadGroup(ctx, tx, tenantID, groupID, true)
	if err != nil {
		return Group{}, nil, err
	}
	if group.Status != StatusConfirmed || group.Decision == nil || group.Decision.RollbackReference != input.RollbackReference {
		return Group{}, nil, ErrRollbackConflict
	}
	now := time.Now().UTC()
	rows, err := tx.QueryContext(ctx, `
UPDATE answer_group_automation_candidate SET status='rolled_back',rolled_back_at=$4
WHERE tenant_id=$1::uuid AND group_id=$2::uuid AND rollback_reference=$3::uuid AND status='active'
RETURNING id::text,submission_id::text,segment_id::text,decision_revision,candidate_kind,score_candidate_json,rubric_selection_json,algorithm_version,created_at`,
		tenantID, groupID, input.RollbackReference, now)
	if err != nil {
		return Group{}, nil, err
	}
	defer rows.Close()
	updated := []Candidate{}
	for rows.Next() {
		var candidate Candidate
		var scoreRaw, rubricRaw []byte
		if err = rows.Scan(&candidate.ID, &candidate.SubmissionID, &candidate.SegmentID, &candidate.DecisionRevision, &candidate.Kind, &scoreRaw, &rubricRaw, &candidate.AlgorithmVersion, &candidate.CreatedAt); err != nil {
			return Group{}, nil, err
		}
		candidate.GroupID, candidate.Status, candidate.RollbackReference = groupID, CandidateRolledBack, input.RollbackReference
		if err = json.Unmarshal(scoreRaw, &candidate.ScoreCandidate); err != nil {
			return Group{}, nil, err
		}
		if err = json.Unmarshal(rubricRaw, &candidate.RubricSelection); err != nil {
			return Group{}, nil, err
		}
		updated = append(updated, candidate)
	}
	// RETURNING 中途失败时，已读取的候选不是完整回滚结果，后续状态和事件必须随事务一起放弃。
	if err = rows.Err(); err != nil {
		return Group{}, nil, err
	}
	if err = rows.Close(); err != nil {
		return Group{}, nil, err
	}
	if _, err = tx.ExecContext(ctx, `
UPDATE answer_group_decision SET rolled_back_by=$4::uuid,rolled_back_at=$5,rollback_reason=$6,updated_by=$4::uuid,updated_at=$5
WHERE tenant_id=$1::uuid AND group_id=$2::uuid AND rollback_reference=$3::uuid`, tenantID, groupID, input.RollbackReference, actorID, now, input.Reason); err != nil {
		return Group{}, nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE answer_group SET status='rolled_back',updated_at=$3 WHERE tenant_id=$1::uuid AND id=$2::uuid`, tenantID, groupID, now); err != nil {
		return Group{}, nil, err
	}
	if err = insertOutbox(ctx, tx, tenantID, groupID, "answer_group.rolled_back", map[string]any{
		"actor_id": actorID, "group_id": groupID, "affected_count": len(updated),
		"algorithm_version": group.AlgorithmVersion, "rollback_reference": input.RollbackReference, "reason": input.Reason,
	}); err != nil {
		return Group{}, nil, err
	}
	group, err = s.loadGroup(ctx, tx, tenantID, groupID, false)
	if err != nil {
		return Group{}, nil, err
	}
	if err = tx.Commit(); err != nil {
		return Group{}, nil, err
	}
	return group, updated, nil
}
