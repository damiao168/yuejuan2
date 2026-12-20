package answergroup

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"edugrade-enterprise/services/api-gateway/internal/db"
)

func (s *PostgresStore) List(ctx context.Context, tenantID, examID, questionID string) ([]Group, error) {
	if s.db == nil || !validIDs(tenantID, examID, questionID) {
		return nil, ErrInvalidInput
	}
	reader := db.ReadQueryer(ctx, s.db)
	rows, err := reader.QueryContext(ctx, `SELECT id::text FROM answer_group WHERE tenant_id=$1::uuid AND exam_id=$2::uuid AND question_id=$3::uuid ORDER BY member_count DESC,id`, tenantID, examID, questionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// 读取分组详情前释放结果集，后续查询可能正在复用同一条事务连接。
	if err = rows.Close(); err != nil {
		return nil, err
	}
	return s.groupsByIDs(ctx, reader, tenantID, ids)
}

func (s *PostgresStore) Get(ctx context.Context, tenantID, groupID string) (Group, error) {
	if s.db == nil || !validIDs(tenantID, groupID) {
		return Group{}, ErrInvalidInput
	}
	return s.loadGroup(ctx, s.db, tenantID, groupID, false)
}

func (s *PostgresStore) Metrics(ctx context.Context, tenantID, examID, questionID string) (Metrics, error) {
	if s.db == nil || !validIDs(tenantID, examID, questionID) {
		return Metrics{}, ErrInvalidInput
	}
	var metric Metrics
	var weighted sql.NullFloat64
	var decided, rolledBack int
	err := db.ReadQueryer(ctx, s.db).QueryRowContext(ctx, `
SELECT count(grouping.id),COALESCE(sum(grouping.member_count),0),
       sum(grouping.homogeneity * grouping.member_count),
       count(*) FILTER (WHERE grouping.status IN ('confirmed','rolled_back')),
       count(*) FILTER (WHERE grouping.status='rolled_back'),
       COALESCE(sum(GREATEST(grouping.member_count-COALESCE(decision.sample_size,grouping.member_count),0))
         FILTER (WHERE grouping.status='confirmed'),0)
FROM answer_group grouping
LEFT JOIN answer_group_decision decision ON decision.tenant_id=grouping.tenant_id AND decision.group_id=grouping.id
WHERE grouping.tenant_id=$1::uuid AND grouping.exam_id=$2::uuid AND grouping.question_id=$3::uuid`, tenantID, examID, questionID).Scan(
		&metric.GroupCount, &metric.MemberCount, &weighted, &decided, &rolledBack, &metric.HumanActionsSaved,
	)
	if err != nil {
		return Metrics{}, err
	}
	if metric.MemberCount > 0 && weighted.Valid {
		metric.GroupHomogeneity = roundScore(weighted.Float64 / float64(metric.MemberCount))
	}
	if decided > 0 {
		metric.BatchOverrideRate = roundScore(float64(rolledBack) / float64(decided))
	}
	// A07 不从任意回滚原因推断审计后错误。后续审计抽样记录明确的评测数和错误数之前，该比率保持未知。
	metric.PostAuditEvidenceStatus = "not_collected"
	return metric, nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const postgresSourceAnswerColumns = `submission.id::text,segment.id::text,snapshot.id::text,snapshot.archetype_code,
       answer.answer_text,answer.source,answer.confidence`

// 先按写入时间和 ID 选最新有效答案，再由调用方判断资格。否则较早的合格答案会掩盖新的低置信度答案。
const postgresSourceAnswerJoins = `
JOIN submission ON submission.tenant_id=segment.tenant_id AND submission.id=segment.submission_id AND submission.deleted_at IS NULL
JOIN question ON question.tenant_id=segment.tenant_id AND question.id=segment.question_id AND question.exam_id=$2::uuid AND question.deleted_at IS NULL
JOIN exam_question_snapshot snapshot ON snapshot.tenant_id=question.tenant_id AND snapshot.exam_id=question.exam_id AND snapshot.question_id=question.id
JOIN LATERAL (
  SELECT answer_text,source,confidence FROM answer_segment_answer
  WHERE tenant_id=segment.tenant_id AND answer_segment_id=segment.id AND deleted_at IS NULL
  ORDER BY created_at DESC,id DESC LIMIT 1
) answer ON true`

func (s *PostgresStore) sourceAnswers(ctx context.Context, tenantID, examID, questionID string) ([]SourceAnswer, error) {
	return readPostgresSourceAnswers(ctx, s.db, `SELECT `+postgresSourceAnswerColumns+`
FROM answer_segment segment`+postgresSourceAnswerJoins+`
WHERE segment.tenant_id=$1::uuid AND segment.question_id=$3::uuid AND segment.deleted_at IS NULL
ORDER BY segment.id`, tenantID, examID, questionID)
}

func readPostgresSourceAnswers(ctx context.Context, db queryer, query string, args ...any) ([]SourceAnswer, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SourceAnswer{}
	for rows.Next() {
		var item SourceAnswer
		var confidence sql.NullFloat64
		if err = rows.Scan(&item.SubmissionID, &item.SegmentID, &item.SnapshotID, &item.ArchetypeCode, &item.AnswerText, &item.Source, &confidence); err != nil {
			return nil, err
		}
		if confidence.Valid {
			value := confidence.Float64
			item.Confidence = &value
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

const postgresGroupColumns = `id::text,tenant_id::text,exam_id::text,question_id::text,exam_question_snapshot_id::text,
       algorithm_version,representation_version,member_count,representative_submission_id::text,
       homogeneity,status,minimum_sample,created_at,updated_at`

const postgresGroupMemberColumns = `member.submission_id::text,member.segment_id::text,member.similarity,member.outlier_score,
       member.is_representative,member.is_boundary,member.is_outlier,member.representation_hash,
       COALESCE(sample.outcome,''),COALESCE(sample.reviewed_by::text,''),sample.reviewed_at`

const postgresGroupMemberTables = `
FROM answer_group_member member
LEFT JOIN answer_group_sample_review sample ON sample.tenant_id=member.tenant_id AND sample.group_id=member.group_id AND sample.segment_id=member.segment_id`

const postgresGroupMemberOrder = `member.is_representative DESC,member.is_boundary DESC,member.outlier_score DESC,member.segment_id`

const postgresGroupDecisionColumns = `id::text,score_candidate_json,rubric_selection_json,sample_size,min_sample,
       confirmed_by::text,confirmed_at,revision,rollback_reference::text,rolled_back_by::text,rolled_back_at,rollback_reason`

func (s *PostgresStore) loadGroup(ctx context.Context, db queryer, tenantID, groupID string, lock bool) (Group, error) {
	query := `SELECT ` + postgresGroupColumns + `
FROM answer_group WHERE tenant_id=$1::uuid AND id=$2::uuid`
	if lock {
		query += ` FOR UPDATE`
	}
	group, err := scanPostgresGroup(db.QueryRowContext(ctx, query, tenantID, groupID))
	if errors.Is(err, sql.ErrNoRows) {
		return Group{}, ErrNotFound
	}
	if err != nil {
		return Group{}, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+postgresGroupMemberColumns+postgresGroupMemberTables+`
WHERE member.tenant_id=$1::uuid AND member.group_id=$2::uuid
ORDER BY `+postgresGroupMemberOrder, tenantID, groupID)
	if err != nil {
		return Group{}, err
	}
	defer rows.Close()
	for rows.Next() {
		member, err := scanPostgresGroupMember(rows)
		if err != nil {
			return Group{}, err
		}
		group.Members = append(group.Members, member)
	}
	// 成员未读完整时不能计算采样就绪状态，也不能继续确认或回滚分组。
	if err = rows.Err(); err != nil {
		return Group{}, err
	}
	if err = rows.Close(); err != nil {
		return Group{}, err
	}
	group.Decision, err = scanPostgresGroupDecision(db.QueryRowContext(ctx, `SELECT `+postgresGroupDecisionColumns+`
FROM answer_group_decision WHERE tenant_id=$1::uuid AND group_id=$2::uuid`, tenantID, groupID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Group{}, err
	}
	refreshReadiness(&group)
	return group, nil
}

type groupRowScanner interface{ Scan(...any) error }

func scanPostgresGroup(row groupRowScanner) (Group, error) {
	var group Group
	err := row.Scan(
		&group.ID, &group.TenantID, &group.ExamID, &group.QuestionID, &group.ExamQuestionSnapshotID,
		&group.AlgorithmVersion, &group.RepresentationVersion, &group.MemberCount, &group.RepresentativeSubmissionID,
		&group.Homogeneity, &group.Status, &group.MinimumSample, &group.CreatedAt, &group.UpdatedAt,
	)
	return group, err
}

func scanPostgresGroupMember(row groupRowScanner, prefix ...any) (Member, error) {
	var member Member
	var sampledAt sql.NullTime
	err := row.Scan(append(prefix, &member.SubmissionID, &member.SegmentID, &member.Similarity, &member.OutlierScore,
		&member.Representative, &member.Boundary, &member.Outlier, &member.RepresentationHash,
		&member.SampleStatus, &member.SampledBy, &sampledAt)...)
	if sampledAt.Valid {
		member.SampledAt = &sampledAt.Time
	}
	return member, err
}

func scanPostgresGroupDecision(row groupRowScanner, prefix ...any) (*Decision, error) {
	var decision Decision
	var scoreRaw, rubricRaw []byte
	var confirmedBy, rollbackRef, rolledBackBy sql.NullString
	var confirmedAt, rolledBackAt sql.NullTime
	if err := row.Scan(append(prefix, &decision.ID, &scoreRaw, &rubricRaw, &decision.SampleSize, &decision.MinimumSample,
		&confirmedBy, &confirmedAt, &decision.Revision, &rollbackRef, &rolledBackBy, &rolledBackAt, &decision.RollbackReason)...); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(scoreRaw, &decision.ScoreCandidate); err != nil {
		return nil, fmt.Errorf("decode answer group score candidate: %w", err)
	}
	if err := json.Unmarshal(rubricRaw, &decision.RubricSelection); err != nil {
		return nil, fmt.Errorf("decode answer group rubric selection: %w", err)
	}
	decision.ConfirmedBy, decision.RollbackReference, decision.RolledBackBy = confirmedBy.String, rollbackRef.String, rolledBackBy.String
	if confirmedAt.Valid {
		decision.ConfirmedAt = &confirmedAt.Time
	}
	if rolledBackAt.Valid {
		decision.RolledBackAt = &rolledBackAt.Time
	}
	return &decision, nil
}

func (s *PostgresStore) groupsByIDs(ctx context.Context, db queryer, tenantID string, ids []string) ([]Group, error) {
	out := make([]Group, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT `+postgresGroupColumns+`
FROM answer_group WHERE tenant_id=$1::uuid AND id=ANY($2::uuid[])`, tenantID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[string]*Group, len(ids))
	for rows.Next() {
		group, err := scanPostgresGroup(rows)
		if err != nil {
			return nil, err
		}
		byID[group.ID] = &group
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	// 传入的是数据库返回或构建生成的 UUID。即使只缺一个分组，也不能返回部分结果。
	for _, id := range ids {
		if byID[id] == nil {
			return nil, ErrNotFound
		}
	}
	// 已回滚的历史组仍需返回采样和决定。两个详情查询都沿用本次租户和分组范围。
	if err = appendPostgresGroupMembers(ctx, db, tenantID, ids, byID); err != nil {
		return nil, err
	}
	if err = attachPostgresGroupDecisions(ctx, db, tenantID, ids, byID); err != nil {
		return nil, err
	}
	for _, group := range byID {
		refreshReadiness(group)
	}
	for _, id := range ids {
		out = append(out, *byID[id])
	}
	sortGroups(out)
	return out, nil
}

func appendPostgresGroupMembers(ctx context.Context, db queryer, tenantID string, ids []string, groups map[string]*Group) error {
	rows, err := db.QueryContext(ctx, `SELECT member.group_id::text,`+postgresGroupMemberColumns+postgresGroupMemberTables+`
WHERE member.tenant_id=$1::uuid AND member.group_id=ANY($2::uuid[])
ORDER BY member.group_id,`+postgresGroupMemberOrder, tenantID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var groupID string
		member, err := scanPostgresGroupMember(rows, &groupID)
		if err != nil {
			return err
		}
		group := groups[groupID]
		group.Members = append(group.Members, member)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func attachPostgresGroupDecisions(ctx context.Context, db queryer, tenantID string, ids []string, groups map[string]*Group) error {
	rows, err := db.QueryContext(ctx, `SELECT group_id::text,`+postgresGroupDecisionColumns+`
FROM answer_group_decision WHERE tenant_id=$1::uuid AND group_id=ANY($2::uuid[])`, tenantID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var groupID string
		decision, err := scanPostgresGroupDecision(rows, &groupID)
		if err != nil {
			return err
		}
		groups[groupID].Decision = decision
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func (s *PostgresStore) listByBuildHash(ctx context.Context, db queryer, tenantID, examID, questionID, hash string) ([]Group, error) {
	rows, err := db.QueryContext(ctx, `SELECT id::text FROM answer_group WHERE tenant_id=$1::uuid AND exam_id=$2::uuid AND question_id=$3::uuid AND build_input_hash=$4 ORDER BY id`, tenantID, examID, questionID, hash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	// 构建查重失败不能解释为没有既有分组，否则可能继续写入重复构建。
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	return s.groupsByIDs(ctx, db, tenantID, ids)
}
