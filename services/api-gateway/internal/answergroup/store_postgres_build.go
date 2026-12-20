package answergroup

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"
)

func (s *PostgresStore) Build(ctx context.Context, tenantID, examID, questionID, actorID string, input BuildInput) ([]Group, error) {
	if s.db == nil || !validIDs(tenantID, examID, questionID, actorID) {
		return nil, ErrInvalidInput
	}
	algorithm := strings.TrimSpace(input.AlgorithmVersion)
	if algorithm == "" {
		algorithm = DefaultAlgorithmVersion
	}
	if algorithm != DefaultAlgorithmVersion {
		return nil, ErrInvalidInput
	}
	answers, err := s.sourceAnswers(ctx, tenantID, examID, questionID)
	if err != nil {
		return nil, err
	}
	eligibleAnswers := eligibleSourceAnswers(answers, s.policy)
	if len(eligibleAnswers) == 0 {
		return nil, ErrNoEligibleAnswers
	}
	archetype, snapshotID, err := groupBuildAnswerIdentity(eligibleAnswers)
	if err != nil {
		return nil, err
	}
	inputHash := buildInputHash(eligibleAnswers, algorithm, s.provider.Version())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// 同一租户、考试和题目的相同输入在事务内串行化，取得锁后再查重。
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, tenantID+"/"+examID+"/"+questionID+"/"+inputHash); err != nil {
		return nil, err
	}
	if existing, existingErr := s.listByBuildHash(ctx, tx, tenantID, examID, questionID, inputHash); existingErr != nil {
		return nil, existingErr
	} else if len(existing) > 0 {
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		return existing, nil
	}
	threshold := s.policy.ShortAnswerThreshold
	if archetype == ArchetypeExactText {
		threshold = s.policy.ExactTextThreshold
	}
	clusters := clusterAnswers(eligibleAnswers, s.provider, threshold)
	build := postgresGroupBuild{TenantID: tenantID, ExamID: examID, QuestionID: questionID, ActorID: actorID, SnapshotID: snapshotID, InputHash: inputHash, Algorithm: algorithm}
	createdIDs, err := s.createPostgresClusterGroups(ctx, tx, build, clusters)
	if err != nil {
		return nil, err
	}
	if err = insertOutbox(ctx, tx, tenantID, questionID, "answer_group.build_completed", map[string]any{
		"actor_id": actorID, "exam_id": examID, "question_id": questionID, "group_count": len(createdIDs),
		"eligible_count": len(eligibleAnswers), "algorithm_version": algorithm, "representation_version": s.provider.Version(),
	}); err != nil {
		return nil, err
	}
	created, err := s.groupsByIDs(ctx, tx, tenantID, createdIDs)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return created, nil
}

func groupBuildAnswerIdentity(answers []SourceAnswer) (string, string, error) {
	archetype, snapshotID := answers[0].ArchetypeCode, answers[0].SnapshotID
	for _, answer := range answers {
		if answer.ArchetypeCode != archetype || answer.SnapshotID != snapshotID || snapshotID == "" {
			return "", "", ErrInvalidInput
		}
	}
	return archetype, snapshotID, nil
}

type postgresGroupBuild struct {
	TenantID   string
	ExamID     string
	QuestionID string
	ActorID    string
	SnapshotID string
	InputHash  string
	Algorithm  string
}

type postgresClusterGroup struct {
	ID                         string   `json:"id"`
	MemberCount                int      `json:"member_count"`
	RepresentativeSubmissionID string   `json:"representative_submission_id"`
	Homogeneity                float64  `json:"homogeneity"`
	MinimumSample              int      `json:"minimum_sample"`
	Members                    []Member `json:"members"`
}

func (s *PostgresStore) createPostgresClusterGroups(ctx context.Context, tx *sql.Tx, build postgresGroupBuild, clusters []groupedAnswers) ([]string, error) {
	groups := make([]postgresClusterGroup, 0, len(clusters))
	groupIDs := make([]string, 0, len(clusters))
	outlierGroupIDs := make([]string, 0, len(clusters))
	for _, cluster := range clusters {
		members, homogeneity := materializeMembers(cluster, s.policy.HighOutlierThreshold)
		groupID := uuid.NewString()
		groups = append(groups, postgresClusterGroup{
			ID: groupID, Members: members, MemberCount: len(members), Homogeneity: homogeneity,
			RepresentativeSubmissionID: representativeSubmissionID(members), MinimumSample: minimumSample(len(members), homogeneity),
		})
		groupIDs = append(groupIDs, groupID)
		if slices.ContainsFunc(members, func(member Member) bool { return member.Outlier }) {
			outlierGroupIDs = append(outlierGroupIDs, groupID)
		}
	}
	payload, err := json.Marshal(groups)
	if err != nil {
		return nil, err
	}
	// 先写组，再写成员和离群复核记录。各语句共用事务，后续写入失败时整次构建回滚。
	if _, err := tx.ExecContext(ctx, `
INSERT INTO answer_group(
  id,tenant_id,exam_id,question_id,exam_question_snapshot_id,build_input_hash,
  algorithm_version,representation_version,member_count,representative_submission_id,
  homogeneity,minimum_sample,status,created_by
) SELECT g.id,$1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6,$7,
         g.member_count,g.representative_submission_id,g.homogeneity,g.minimum_sample,'sampling',$8::uuid
FROM jsonb_to_recordset($9::jsonb) AS g(
  id uuid, member_count int, representative_submission_id uuid, homogeneity float8, minimum_sample int
)`,
		build.TenantID, build.ExamID, build.QuestionID, build.SnapshotID, build.InputHash, build.Algorithm, s.provider.Version(), build.ActorID, payload); err != nil {
		return nil, err
	}
	if err := persistGroupMembers(ctx, tx, build, payload, outlierGroupIDs); err != nil {
		return nil, err
	}
	return groupIDs, nil
}

func representativeSubmissionID(members []Member) string {
	for _, member := range members {
		if member.Representative {
			return member.SubmissionID
		}
	}
	return ""
}

// persistGroupMembers 使用本次新建组的离群标记生成候选和任务。已有的进行中复核任务继续保留。
func persistGroupMembers(ctx context.Context, tx *sql.Tx, build postgresGroupBuild, payload []byte, outlierGroupIDs []string) error {
	if _, err := tx.ExecContext(ctx, `
INSERT INTO answer_group_member(
  tenant_id,group_id,submission_id,segment_id,representation_hash,similarity,outlier_score,
  is_representative,is_boundary,is_outlier
)
SELECT $1::uuid,g.id,m.submission_id,m.segment_id,m.representation_hash,m.similarity,m.outlier_score,
       m.representative,m.boundary,m.outlier
FROM jsonb_to_recordset($2::jsonb) AS g(id uuid, members jsonb)
CROSS JOIN LATERAL jsonb_to_recordset(g.members) AS m(
  submission_id uuid, segment_id uuid, representation_hash text, similarity float8, outlier_score float8,
  representative boolean, boundary boolean, outlier boolean
)`, build.TenantID, payload); err != nil {
		return err
	}
	if len(outlierGroupIDs) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO answer_group_automation_candidate(
  tenant_id,group_id,submission_id,segment_id,decision_revision,candidate_kind,
  score_candidate_json,rubric_selection_json,status,algorithm_version,created_by
)
SELECT tenant_id,group_id,submission_id,segment_id,0,'individual_review',
       '{"reason":"high_outlier"}'::jsonb,'{}'::jsonb,'manual_required',$3,$4::uuid
FROM answer_group_member
WHERE tenant_id=$1::uuid AND group_id=ANY($2::uuid[]) AND is_outlier`, build.TenantID, outlierGroupIDs, build.Algorithm, build.ActorID); err != nil {
		return err
	}
	// 不同输入版本可能同时生成同一片段的复核任务，按片段 ID 排序申请唯一键。
	_, err := tx.ExecContext(ctx, `
INSERT INTO review_task(
  tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,
  anonymous_code,source,status,priority,reason_code,created_by
)
SELECT segment.tenant_id,question.exam_id,segment.question_id,segment.question_no,segment.id,segment.submission_id,
       COALESCE(NULLIF(submission.candidate_no,''),'ANON-' || left(segment.submission_id::text,8)),
       'answer_group_outlier','pending',100,'answer_group_high_outlier',$3::uuid
FROM answer_group_member m
JOIN answer_segment segment ON segment.tenant_id=m.tenant_id AND segment.id=m.segment_id AND segment.submission_id=m.submission_id
JOIN question ON question.tenant_id=segment.tenant_id AND question.id=segment.question_id
JOIN submission ON submission.tenant_id=segment.tenant_id AND submission.id=segment.submission_id
WHERE m.tenant_id=$1::uuid AND m.group_id=ANY($2::uuid[]) AND m.is_outlier
ORDER BY segment.id
ON CONFLICT (tenant_id,answer_segment_id,source,grade_round)
WHERE status IN ('pending','assigned','in_progress','returned') AND deleted_at IS NULL
  AND source <> 'ai_panel_disagreement'
DO NOTHING`, build.TenantID, outlierGroupIDs, build.ActorID)
	return err
}
