package questionbank

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/google/uuid"
)

func presetActions(preset string) ([]string, bool) {
	switch preset {
	case "Viewer":
		return []string{"read", "statistics"}, true
	case "Author":
		return []string{"read", "create", "edit"}, true
	case "Reviewer":
		return []string{"read", "review"}, true
	case "Publisher":
		return []string{"read", "publish", "retire"}, true
	case "Manager":
		// 管理题库结构和授权不等于能读题；内容读取仍需单独的 read 权限。
		return []string{"manage"}, true
	default:
		return nil, false
	}
}

func presetForActions(actions []string) string {
	sort.Strings(actions)
	for _, preset := range []string{"Viewer", "Author", "Reviewer", "Publisher", "Manager"} {
		want, _ := presetActions(preset)
		sort.Strings(want)
		if strings.Join(actions, ",") == strings.Join(want, ",") {
			return preset
		}
	}
	return "Custom"
}

func (s *PostgresStore) metadataSchema(ctx context.Context, q queryer, scope auth.AccessScope, bankID string, version int, action string) (MetadataSchema, error) {
	b, err := s.bank(ctx, q, scope, bankID, action, "")
	if err != nil {
		return MetadataSchema{}, err
	}
	if version <= 0 {
		version = b.MetadataSchemaVersion
	}
	var out MetadataSchema
	var fields, taxonomies []byte
	err = q.QueryRowContext(ctx, `SELECT bank_id::text,version,fields,taxonomies,created_by::text,created_at FROM question_bank_metadata_schema WHERE tenant_id=$1 AND bank_id=$2 AND version=$3`, scope.TenantID, bankID, version).Scan(&out.BankID, &out.Version, &fields, &taxonomies, &out.CreatedBy, &out.CreatedAt)
	if err != nil {
		return out, pgError(err)
	}
	if err = json.Unmarshal(fields, &out.Fields); err == nil {
		err = json.Unmarshal(taxonomies, &out.Taxonomies)
	}
	return out, err
}

func (s *PostgresStore) GetMetadataSchema(ctx context.Context, scope auth.AccessScope, bankID string, version int) (MetadataSchema, error) {
	out, err := s.metadataSchema(ctx, s.db, scope, bankID, version, "read")
	if errors.Is(err, ErrNotFound) {
		return s.metadataSchema(ctx, s.db, scope, bankID, version, "manage")
	}
	return out, err
}

func (s *PostgresStore) UpdateMetadataSchema(ctx context.Context, scope auth.AccessScope, bankID string, in UpdateMetadataSchemaInput) (MetadataSchema, error) {
	fields, taxonomies, err := normalizeSchema(in.Fields, in.Taxonomies)
	if err != nil || in.ExpectedRevision <= 0 {
		if err != nil {
			return MetadataSchema{}, err
		}
		return MetadataSchema{}, ErrInvalidInput
	}
	in.Fields, in.Taxonomies = fields, taxonomies
	return pgMutation(ctx, s, scope, pgMutationCommand{op: "question_bank.metadata_schema.update", target: bankID, input: in, action: "manage"}, func(tx *sql.Tx) (MetadataSchema, error) {
		b, err := s.bank(ctx, tx, scope, bankID, "manage", " FOR UPDATE OF b")
		if err != nil {
			return MetadataSchema{}, err
		}
		if b.Revision != in.ExpectedRevision {
			return MetadataSchema{}, ErrConflict
		}
		if b.Status != "active" {
			return MetadataSchema{}, ErrLocked
		}
		version := b.MetadataSchemaVersion + 1
		// schema 只追加新版本，不改旧规则；历史题目的 SchemaVersion 仍指向原版。
		fieldsRaw, _ := json.Marshal(fields)
		taxonomiesRaw, _ := json.Marshal(taxonomies)
		var out MetadataSchema
		var rawFields, rawTaxonomies []byte
		err = tx.QueryRowContext(ctx, `INSERT INTO question_bank_metadata_schema(tenant_id,bank_id,version,fields,taxonomies,created_by) VALUES($1,$2,$3,$4,$5,$6) RETURNING bank_id::text,version,fields,taxonomies,created_by::text,created_at`, scope.TenantID, bankID, version, fieldsRaw, taxonomiesRaw, scope.ActorID).Scan(&out.BankID, &out.Version, &rawFields, &rawTaxonomies, &out.CreatedBy, &out.CreatedAt)
		if err != nil {
			return out, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE question_bank SET metadata_schema_version=$3,revision=revision+1,updated_at=now() WHERE tenant_id=$1 AND id=$2`, scope.TenantID, bankID, version); err != nil {
			return out, err
		}
		out.Fields, out.Taxonomies = fields, taxonomies
		return out, nil
	})
}

func (s *PostgresStore) ValidateMetadata(ctx context.Context, scope auth.AccessScope, bankID string, in ValidateMetadataInput) (MetadataValidationResult, error) {
	schema, err := s.GetMetadataSchema(ctx, scope, bankID, in.SchemaVersion)
	if err != nil {
		return MetadataValidationResult{}, err
	}
	return validateMetadataValues(schema, copyMetadataValues(in.Values), true), nil
}

func validateACLInput(in UpdateACLInput) error {
	if in.ExpectedRevision <= 0 || len(in.Bindings) > 500 || len(in.Groups) > 100 {
		return ErrInvalidInput
	}
	if err := validateACLBindings(in.Bindings); err != nil {
		return err
	}
	return validateACLGroups(in.Groups)
}

func validateACLBindings(bindings []ACLBinding) error {
	users := map[string]bool{}
	for _, b := range bindings {
		if !validID(b.UserID) || users[b.UserID] {
			return ErrInvalidInput
		}
		if _, ok := presetActions(b.Preset); !ok {
			return ErrInvalidInput
		}
		users[b.UserID] = true
	}
	return nil
}

func validateACLGroups(input []ACLGroup) error {
	groups := map[string]bool{}
	for _, g := range input {
		if g.ID != "" && !validID(g.ID) || strings.TrimSpace(g.Name) == "" || !validText(strings.TrimSpace(g.Name), 160) || groups[g.Name] || len(g.MemberIDs) > 500 {
			return ErrInvalidInput
		}
		if _, ok := presetActions(g.Preset); !ok {
			return ErrInvalidInput
		}
		if err := validateACLGroupMembers(g.MemberIDs); err != nil {
			return err
		}
		// 重复校验沿用原始名称；仅数据库写入时去空格，不改请求或收据指纹。
		groups[g.Name] = true
	}
	return nil
}

func validateACLGroupMembers(ids []string) error {
	members := map[string]bool{}
	for _, id := range ids {
		if !validID(id) || members[id] {
			return ErrInvalidInput
		}
		members[id] = true
	}
	return nil
}

func (s *PostgresStore) aclDocument(ctx context.Context, q queryer, scope auth.AccessScope, bankID string) (ACLDocument, error) {
	b, err := s.bank(ctx, q, scope, bankID, "manage", "")
	out := ACLDocument{BankID: bankID, Bindings: []ACLBinding{}, Groups: []ACLGroup{}}
	if err != nil {
		return out, err
	}
	out.Revision = b.Revision
	return readACLRows(ctx, q, scope.TenantID, out)
}

func readACLRows(ctx context.Context, q queryer, tenantID string, out ACLDocument) (ACLDocument, error) {
	bankID := out.BankID
	var err error
	rows, err := q.QueryContext(ctx, `SELECT user_id::text,to_jsonb(array_agg(action ORDER BY action)) FROM question_bank_acl WHERE tenant_id=$1 AND bank_id=$2 GROUP BY user_id ORDER BY user_id`, tenantID, bankID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var binding ACLBinding
		var actions []byte
		if err = rows.Scan(&binding.UserID, &actions); err != nil {
			return out, err
		}
		if err = json.Unmarshal(actions, &binding.Actions); err != nil {
			return out, err
		}
		binding.Preset = presetForActions(append([]string{}, binding.Actions...))
		out.Bindings = append(out.Bindings, binding)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	// 调用方可在事务中读取，先关闭成员直接授权的结果集，再查询分组授权。
	rows.Close()
	rows, err = q.QueryContext(ctx, `SELECT g.id::text,g.name,to_jsonb(array_agg(DISTINCT a.action ORDER BY a.action)),COALESCE(to_jsonb(array_agg(DISTINCT m.user_id::text ORDER BY m.user_id::text) FILTER(WHERE m.user_id IS NOT NULL)),'[]'::jsonb) FROM question_bank_group g JOIN question_bank_group_acl a ON a.tenant_id=g.tenant_id AND a.group_id=g.id LEFT JOIN question_bank_group_member m ON m.tenant_id=g.tenant_id AND m.group_id=g.id WHERE g.tenant_id=$1 AND g.bank_id=$2 GROUP BY g.id,g.name ORDER BY g.name,g.id`, tenantID, bankID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var group ACLGroup
		var actions, members []byte
		if err = rows.Scan(&group.ID, &group.Name, &actions, &members); err != nil {
			return out, err
		}
		if err = json.Unmarshal(actions, &group.Actions); err == nil {
			err = json.Unmarshal(members, &group.MemberIDs)
		}
		if err != nil {
			return out, err
		}
		group.Preset = presetForActions(append([]string{}, group.Actions...))
		out.Groups = append(out.Groups, group)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetACL(ctx context.Context, scope auth.AccessScope, bankID string) (ACLDocument, error) {
	return s.aclDocument(ctx, s.db, scope, bankID)
}

func (s *PostgresStore) UpdateACL(ctx context.Context, scope auth.AccessScope, bankID string, in UpdateACLInput) (ACLDocument, error) {
	if err := validateACLInput(in); err != nil {
		return ACLDocument{}, err
	}
	// 收据使用原始请求；授权替换和修订更新由 pgMutation 在同一事务提交。
	return pgMutation(ctx, s, scope, pgMutationCommand{op: "question_bank.acl.update", target: bankID, input: in, action: "manage"}, func(tx *sql.Tx) (ACLDocument, error) {
		// 先锁住题库再检查修订和状态，后续 helper 继续使用这个 tx。
		b, err := s.bank(ctx, tx, scope, bankID, "manage", " FOR UPDATE OF b")
		if err != nil {
			return ACLDocument{}, err
		}
		if b.Revision != in.ExpectedRevision {
			return ACLDocument{}, ErrConflict
		}
		if b.Status != "active" {
			return ACLDocument{}, ErrLocked
		}
		if err := validateACLActiveUsers(ctx, tx, scope, in); err != nil {
			return ACLDocument{}, err
		}
		// 在题库行锁内读取旧授权，只允许替换预设职责；历史组合权限不能因表单不含该行而被撤销。
		existing, err := readACLRows(ctx, tx, scope.TenantID, ACLDocument{BankID: bankID, Revision: b.Revision, Bindings: []ACLBinding{}, Groups: []ACLGroup{}})
		if err != nil {
			return ACLDocument{}, err
		}
		retained, err := retainedCustomACL(existing, in)
		if err != nil {
			return ACLDocument{}, err
		}
		if err := replacePostgresACL(ctx, tx, scope, bankID, b.CreatedBy, in, retained); err != nil {
			return ACLDocument{}, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE question_bank SET revision=revision+1,updated_at=now() WHERE tenant_id=$1 AND id=$2`, scope.TenantID, bankID); err != nil {
			return ACLDocument{}, err
		}
		return s.aclDocument(ctx, tx, scope, bankID)
	})
}

func validateACLActiveUsers(ctx context.Context, q queryer, scope auth.AccessScope, in UpdateACLInput) error {
	ids := []string{}
	for _, binding := range in.Bindings {
		ids = append(ids, binding.UserID)
	}
	for _, group := range in.Groups {
		ids = append(ids, group.MemberIDs...)
	}
	if len(ids) == 0 {
		return nil
	}
	var count int
	if err := q.QueryRowContext(ctx, `SELECT count(DISTINCT id) FROM app_user WHERE tenant_id=$1 AND id=ANY($2::uuid[]) AND status='active' AND deleted_at IS NULL`, scope.TenantID, db.CanonicalUUIDFilters(ids)).Scan(&count); err != nil {
		return err
	}
	// 按原请求去重后核对数量。非规范编号不能被静默忽略，也不能让同一用户的多项授权被重复计数。
	if count != len(uniqueStrings(ids)) {
		return ErrInvalidInput
	}
	return nil
}

// retainedCustomACL 只从服务端已存授权取得组合权限；请求仍只能提交预设职责，不能伪造或改写组合权限。
func retainedCustomACL(existing ACLDocument, in UpdateACLInput) (ACLDocument, error) {
	out := ACLDocument{Bindings: []ACLBinding{}, Groups: []ACLGroup{}}
	users, groups, names := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, binding := range existing.Bindings {
		if binding.Preset == "Custom" {
			out.Bindings = append(out.Bindings, binding)
			users[strings.ToLower(binding.UserID)] = true
		}
	}
	for _, group := range existing.Groups {
		if group.Preset == "Custom" {
			out.Groups = append(out.Groups, group)
			groups[strings.ToLower(group.ID)] = true
			names[strings.TrimSpace(group.Name)] = true
		}
	}
	for _, binding := range in.Bindings {
		if users[strings.ToLower(binding.UserID)] {
			return ACLDocument{}, ErrInvalidInput
		}
	}
	for _, group := range in.Groups {
		if groups[strings.ToLower(group.ID)] || names[strings.TrimSpace(group.Name)] {
			return ACLDocument{}, ErrInvalidInput
		}
	}
	return copyACL(out), nil
}

func replacePostgresACL(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, bankID, createdBy string, in UpdateACLInput, retained ACLDocument) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action) VALUES($1,$2,$3,'manage') ON CONFLICT DO NOTHING`, scope.TenantID, bankID, scope.ActorID); err != nil {
		return err
	}
	users, groups := []string{}, []string{}
	for _, binding := range retained.Bindings {
		users = append(users, binding.UserID)
	}
	for _, group := range retained.Groups {
		groups = append(groups, group.ID)
	}
	// 保留创建者、操作者及历史组合权限的原行；组的名称、动作、成员原样保留，不经新授权的活跃人员校验。
	if _, err := tx.ExecContext(ctx, `DELETE FROM question_bank_acl WHERE tenant_id=$1 AND bank_id=$2 AND user_id<>$3 AND user_id<>$4 AND NOT(user_id=ANY($5::uuid[]))`, scope.TenantID, bankID, createdBy, scope.ActorID, users); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM question_bank_group WHERE tenant_id=$1 AND bank_id=$2 AND NOT(id=ANY($3::uuid[]))`, scope.TenantID, bankID, groups); err != nil {
		return err
	}
	if err := insertPostgresACLBindings(ctx, tx, scope, bankID, in.Bindings); err != nil {
		return err
	}
	return insertPostgresACLGroups(ctx, tx, scope, bankID, in.Groups)
}

func insertPostgresACLBindings(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, bankID string, bindings []ACLBinding) error {
	if len(bindings) == 0 {
		return nil
	}
	userIDs, actionsByUser := []string{}, []string{}
	for _, binding := range bindings {
		actions, _ := presetActions(binding.Preset)
		for _, action := range actions {
			userIDs = append(userIDs, binding.UserID)
			actionsByUser = append(actionsByUser, action)
		}
	}
	// 创建者和操作者的原授权仍在；重复的预设动作沿用原来的去重规则。
	_, err := tx.ExecContext(ctx, `INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action)
SELECT $1::uuid,$2::uuid,u.user_id::uuid,u.action
FROM unnest($3::text[],$4::text[]) AS u(user_id,action)
ON CONFLICT DO NOTHING`, scope.TenantID, bankID, userIDs, actionsByUser)
	return err
}

func insertPostgresACLGroups(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, bankID string, groups []ACLGroup) error {
	if len(groups) == 0 {
		return nil
	}
	groupIDs, names := make([]string, 0, len(groups)), make([]string, 0, len(groups))
	actionGroupIDs, actionsByGroup := []string{}, []string{}
	memberGroupIDs, memberIDs := []string{}, []string{}
	for _, group := range groups {
		id := group.ID
		if id == "" {
			id = uuid.NewString()
		}
		groupIDs = append(groupIDs, id)
		names = append(names, strings.TrimSpace(group.Name))
		actions, _ := presetActions(group.Preset)
		for _, action := range actions {
			actionGroupIDs = append(actionGroupIDs, id)
			actionsByGroup = append(actionsByGroup, action)
		}
		for _, memberID := range group.MemberIDs {
			memberGroupIDs = append(memberGroupIDs, id)
			memberIDs = append(memberIDs, memberID)
		}
	}
	// 先写入全部父组，再写动作和成员；任一步的外键或唯一约束失败都会回滚整次替换。
	if _, err := tx.ExecContext(ctx, `INSERT INTO question_bank_group(id,tenant_id,bank_id,name,created_by)
SELECT g.id::uuid,$1::uuid,$2::uuid,g.name,$3::uuid
FROM unnest($4::text[],$5::text[]) AS g(id,name)`, scope.TenantID, bankID, scope.ActorID, groupIDs, names); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO question_bank_group_acl(tenant_id,bank_id,group_id,action)
SELECT $1::uuid,$2::uuid,g.id::uuid,g.action
FROM unnest($3::text[],$4::text[]) AS g(id,action)`, scope.TenantID, bankID, actionGroupIDs, actionsByGroup); err != nil {
		return err
	}
	if len(memberIDs) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO question_bank_group_member(tenant_id,group_id,user_id)
SELECT $1::uuid,g.id::uuid,g.user_id::uuid
FROM unnest($2::text[],$3::text[]) AS g(id,user_id)`, scope.TenantID, memberGroupIDs, memberIDs)
	return err
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func cleanSearchFilter(f SearchFilter) (SearchFilter, error) {
	if f.PendingAction != "" {
		if !oneOf(f.PendingAction, "review", "publish") {
			return f, ErrInvalidInput
		}
		f.Mode = "all"
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 50
	}
	if f.Offset < 0 || f.Offset > 1000000 || (f.Cursor != "" && f.Offset != 0) || !validText(f.Query, 128) {
		return f, ErrInvalidInput
	}
	if f.Mode == "" {
		f.Mode = "default"
	}
	if f.Sort == "" {
		f.Sort = "updated_desc"
	}
	if !oneOf(f.Mode, "default", "published", "my_drafts", "all") || !oneOf(f.Sort, "updated_desc", "created_desc", "item_code_asc") {
		return f, ErrInvalidInput
	}
	if f.BankID != "" && !validID(f.BankID) || f.MetadataKey != "" && !metadataKeyPattern.MatchString(f.MetadataKey) {
		return f, ErrInvalidInput
	}
	return f, nil
}

func scanSearch(row scanner) (SearchItem, error) {
	var out SearchItem
	var itemRaw, contentRaw, scoringRaw, handoff []byte
	err := row.Scan(&itemRaw, &out.Version.ID, &out.Version.TenantID, &out.Version.ItemID, &out.Version.VersionNo, &out.Version.SchemaVersion, &out.Version.Revision, &out.Version.WorkflowStatus, &out.Version.SourceVersionID, &out.Version.AuthorID, &out.Version.ContentHash, &contentRaw, &out.Version.CreatedAt, &out.Version.UpdatedAt, &scoringRaw, &out.Version.BundleHash, &handoff)
	if err != nil {
		return out, pgError(err)
	}
	if err = json.Unmarshal(itemRaw, &out.Item); err == nil {
		err = json.Unmarshal(contentRaw, &out.Version.Content)
	}
	if err == nil {
		err = json.Unmarshal(scoringRaw, &out.Version.Scoring)
	}
	if err == nil && len(handoff) > 0 {
		err = json.Unmarshal(handoff, &out.Version.Handoff)
	}
	out.Version.HashScope, out.Version.BundleSchemaVersion = "draft_content_v1", 2
	out.StatisticsAvailable = false
	return out, err
}

const searchVersionCols = `v.id::text,v.tenant_id::text,v.item_id::text,v.version_no,v.schema_version,v.revision,v.workflow_status,v.source_version_id::text,v.author_id::text,v.content_hash,v.content,v.created_at,v.updated_at,v.scoring,v.bundle_hash,(SELECT to_jsonb(h)-'tenant_id'-'version_id' FROM question_bank_handoff h WHERE h.tenant_id=v.tenant_id AND h.version_id=v.id)`

// 当前用户的直接授权和组授权在同一快照读取。列表用 EXISTS，不因同一动作由多个来源授权而重复。
const actorBankActionsCTE = `WITH actor_bank_actions AS (
 SELECT a.bank_id,a.action FROM question_bank_acl a
 WHERE a.tenant_id=$1::uuid AND a.user_id=$4::uuid
 UNION ALL
 SELECT a.bank_id,a.action FROM question_bank_group_member m
 JOIN question_bank_group_acl a ON a.tenant_id=m.tenant_id AND a.group_id=m.group_id
 WHERE m.tenant_id=$1::uuid AND m.user_id=$4::uuid
) `

const searchItemsFrom = ` FROM question_bank_item_version v
JOIN question_bank_item i ON i.tenant_id=v.tenant_id AND i.id=v.item_id`

const searchItemFilters = `i.status='active' AND i.kind='question' AND ($8='' OR i.subject_code=$8)`

// 默认只看当前发布版和本人草稿。待办排除已由他人接手的版本，审核还排除本人作品。
const searchVersionFilters = `
 AND (($5='default' AND (v.id=i.current_published_version_id OR (v.workflow_status='draft' AND v.author_id=$4::uuid))) OR ($5='published' AND v.id=i.current_published_version_id) OR ($5='my_drafts' AND v.workflow_status='draft' AND v.author_id=$4::uuid) OR $5='all')
 AND ($9='' OR v.content->'knowledge_points' ? $9) AND ($10='' OR v.content->>'question_type'=$10) AND ($11='' OR v.content->>'assessment_archetype'=$11) AND ($12='' OR v.workflow_status=$12)
 AND ($13='' OR v.content->'metadata'->>'difficulty_band'=$13) AND ($14='' OR v.content->'metadata'->>'cognitive_level'=$14) AND ($15='' OR v.content->'metadata'->>'copyright'=$15)
 AND ($16='' OR v.content->'metadata'->>'intended_use'=$16) AND ($17='' OR v.scoring->>'use_policy'=$17) AND ($18='' OR v.content->'custom_metadata'->>$18=$19) AND $20<>1
 AND ($21='' OR ($21='review' AND v.workflow_status='reviewing' AND v.author_id<>$4::uuid) OR ($21='publish' AND v.workflow_status='approved'))
 AND ($21='' OR NOT EXISTS(
  SELECT 1 FROM question_bank_handoff h
  WHERE h.tenant_id=v.tenant_id AND h.version_id=v.id
   AND CASE WHEN $21='review' THEN h.reviewer_id ELSE h.publisher_id END IS NOT NULL
   AND CASE WHEN $21='review' THEN h.reviewer_id ELSE h.publisher_id END<>$4::uuid
 ))`

const searchItemAndVersionFilters = ` AND ` + searchItemFilters + searchVersionFilters

func searchBankFilters() string {
	return bankSchoolScopeSQL("b.school_id", "$1", "$4", "$2", "$3") + `
 AND EXISTS (SELECT 1 FROM actor_bank_actions a WHERE a.bank_id=b.id AND a.action='read')
 AND b.status='active' AND ($7::uuid IS NULL OR b.id=$7::uuid)
 AND ($21='' OR EXISTS (SELECT 1 FROM actor_bank_actions a WHERE a.bank_id=b.id AND a.action=$21))`
}

func (s *PostgresStore) SearchItems(ctx context.Context, scope auth.AccessScope, filter SearchFilter) (page SearchPage, err error) {
	f, err := cleanSearchFilter(filter)
	page = SearchPage{Items: []SearchItem{}, Limit: f.Limit, Offset: f.Offset}
	if err != nil {
		return page, err
	}
	if !validScope(scope) {
		return page, auth.ErrForbidden
	}
	position, err := decodeSearchPosition(f.Sort, f.Cursor)
	if err != nil {
		return page, err
	}
	stats := -1
	// 统计功能目前没有数据来源；显式要求 statistics_available=true 时返回空集。
	if f.StatisticsAvailable != nil {
		if *f.StatisticsAvailable {
			stats = 1
		} else {
			stats = 0
		}
	}
	bank, valid := db.OptionalCanonicalUUIDFilter(f.BankID)
	if !valid {
		return page, nil
	}
	args := []any{scope.TenantID, scope.TenantWide, scope.SchoolIDs, scope.ActorID, f.Mode, db.EscapeLikePattern(f.Query), bank, f.SubjectCode, f.KnowledgePoint, f.QuestionType, f.Archetype, f.WorkflowStatus, f.DifficultyBand, f.CognitiveLevel, f.Copyright, f.IntendedUse, f.UsePolicy, f.MetadataKey, f.MetadataValue, stats, f.PendingAction}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	timeColumn := `v.updated_at`
	if f.Sort == "created_desc" {
		timeColumn = `v.created_at`
	}
	bankScopedQuery := f.BankID != "" && f.Query != ""
	var rows *sql.Rows
	if f.Cursor == "" && !bankScopedQuery && !useQuestionSearchIndex(f) {
		rows, err = querySearchOffset(ctx, tx, f, timeColumn, args, &page.Total)
	} else {
		rows, err = querySearchPageRows(ctx, tx, f, position, timeColumn, bankScopedQuery, args, &page.Total)
	}
	if err != nil {
		return page, err
	}
	if rows == nil {
		return page, tx.Commit()
	}
	defer rows.Close()
	for rows.Next() {
		item, scanErr := scanSearch(rows)
		if scanErr != nil {
			return page, scanErr
		}
		page.Items = append(page.Items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, err
	}
	if f.Cursor != "" {
		finishSearchCursorPage(&page, f.Sort)
	}
	return page, tx.Commit()
}

func querySearchOffset(ctx context.Context, tx *sql.Tx, f SearchFilter, timeColumn string, args []any, total *int) (*sql.Rows, error) {
	where := searchItemsFrom + ` JOIN question_bank b ON b.tenant_id=i.tenant_id AND b.id=i.bank_id
WHERE v.tenant_id=$1::uuid AND ` + searchBankFilters() + searchItemAndVersionFilters
	if f.Query == "" {
		where += ` AND $6::text=''`
	} else {
		// 编码和题干位于不同表。各自筛选后按版本合并，PostgreSQL 可以分别用 trigram 索引。
		where += ` AND v.id IN (
 SELECT stem.id FROM question_bank_item_version stem
 WHERE stem.tenant_id=$1::uuid AND stem.content->>'stem' ILIKE '%'||$6||'%' ESCAPE E'\\'
 UNION ALL
 SELECT version.id FROM question_bank_item code
 JOIN question_bank_item_version version ON version.tenant_id=code.tenant_id AND version.item_id=code.id
 WHERE code.tenant_id=$1::uuid AND code.item_code ILIKE '%'||$6||'%' ESCAPE E'\\'
)`
	}
	if err := tx.QueryRowContext(ctx, actorBankActionsCTE+`SELECT count(*)`+where, args...).Scan(total); err != nil {
		return nil, err
	}
	order := timeColumn + ` DESC,v.id`
	if f.Sort == "item_code_asc" {
		order = `i.item_code,i.id,v.version_no DESC,v.id`
	}
	return tx.QueryContext(ctx, actorBankActionsCTE+`SELECT to_jsonb(i),`+searchVersionCols+where+` ORDER BY `+order+` LIMIT $22 OFFSET $23`, append(args, f.Limit, f.Offset)...)
}

func querySearchPageRows(ctx context.Context, tx *sql.Tx, f SearchFilter, position searchPosition, timeColumn string, bankScopedQuery bool, args []any, total *int) (*sql.Rows, error) {
	projection, order := `v.id,`+timeColumn+` AS sort_time`, `p.sort_time DESC,p.id`
	if f.Sort == "item_code_asc" {
		projection, order = `v.id,i.item_code,i.id AS item_id,v.version_no`, `p.item_code,p.item_id,p.version_no DESC,p.id`
	}
	limit := f.Limit
	if f.Cursor != "" {
		limit++
	}
	args = append(args, limit)
	// 分页只限制明细。精确总数和明细共用已校验权限的候选版本。
	after := ""
	if position.itemID != "" {
		// 同一题内版本号唯一且倒序，较小的版本号排在游标之后。
		after = ` WHERE (p.item_code,p.item_id) >= ($23::text,$24::uuid)
AND ((p.item_code,p.item_id) > ($23::text,$24::uuid) OR p.version_no < $25::integer)`
		args = append(args, position.itemCode, position.itemID, position.versionNo)
	} else if position.versionID != "" {
		after = ` WHERE p.sort_time <= $23::timestamptz
AND (p.sort_time < $23::timestamptz OR p.id > $24::uuid)`
		args = append(args, position.versionTime, position.versionID)
	}
	offset := ""
	if f.Offset > 0 {
		offset = " OFFSET $23"
		args = append(args, f.Offset)
	}
	var encodedIDs []byte
	var query string
	if useQuestionSearchIndex(f) {
		// strpos 只匹配字面子串，不接收 LIKE 模式的转义前缀。
		args[5] = f.Query
		query = indexedSearchPageSQL(timeColumn, order, after, offset, f.Query != "")
	} else {
		query = searchPageCandidatesSQL(projection, f.Query != "", bankScopedQuery) + `
SELECT (SELECT count(*) FROM eligible),
 to_jsonb(ARRAY(SELECT p.id::text FROM eligible p` + after + ` ORDER BY ` + order + ` LIMIT $22` + offset + `))`
	}
	if err := tx.QueryRowContext(ctx, query, args...).Scan(total, &encodedIDs); err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(encodedIDs, &ids); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// 大字段只读取当前页，并按已选 ID 逐项走唯一键，避免自动计划在租户整表上回读。
	// 候选授权和明细来自同一读事务，不会因并发改题或移库使用不同快照。
	return tx.QueryContext(ctx, `SELECT to_jsonb(i),`+searchVersionCols+`
FROM unnest($2::text[]) WITH ORDINALITY AS p(id,ord)
JOIN LATERAL (
 SELECT version.* FROM question_bank_item_version version
 WHERE version.tenant_id=$1::uuid AND version.id=p.id::uuid LIMIT 1
) v ON true
JOIN LATERAL (
 SELECT item.* FROM question_bank_item item
 WHERE item.tenant_id=v.tenant_id AND item.id=v.item_id LIMIT 1
) i ON true
ORDER BY p.ord`, args[0], ids)
}

func searchPageCandidatesSQL(projection string, hasQuery, bankScopedQuery bool) string {
	// 学校和授权按题库计算一次。每个候选分支先用当前租户限定题目或版本。
	prefix := actorBankActionsCTE + `, readable_banks AS MATERIALIZED (
 SELECT b.id FROM question_bank b WHERE b.tenant_id=$1::uuid AND ` + searchBankFilters() + `
)`
	const eligible = `, eligible AS MATERIALIZED (
SELECT `
	if !hasQuery {
		return prefix + eligible + projection + searchItemsFrom + `
JOIN readable_banks b ON b.id=i.bank_id
WHERE v.tenant_id=$1::uuid` + searchItemAndVersionFilters + ` AND $6::text='')`
	}
	const stemMatches = `v.content->>'stem' ILIKE '%'||$6||'%' ESCAPE E'\\'`
	const codeMatches = `i.item_code ILIKE '%'||$6||'%' ESCAPE E'\\'`
	if bankScopedQuery {
		// 先用可读题库限定题目，再按这一批题目 ID 筛选版本，减少逐题读取的开销。
		// OFFSET 0 保留版本子查询，避免优化器把版本筛选与题目连接合并。
		return prefix + `, bank_items AS MATERIALIZED (
 SELECT i.id,i.item_code,i.current_published_version_id
 FROM readable_banks b JOIN question_bank_item i ON i.tenant_id=$1::uuid AND i.bank_id=b.id
 WHERE ` + searchItemFilters + `
)` + eligible + projection + `
FROM (
 SELECT v.* FROM question_bank_item_version v
 WHERE v.tenant_id=$1::uuid AND v.item_id=ANY(ARRAY(SELECT id FROM bank_items))
 OFFSET 0
) v JOIN bank_items i ON v.item_id=i.id
WHERE (` + stemMatches + ` OR ` + codeMatches + `)` + searchVersionFilters + `)`
	}
	// 用成员检查保留题干和编码各自的扫描入口，避免稀疏词从可读题库逐个展开。
	const readable = ` AND CASE WHEN i.bank_id IN (SELECT b.id FROM readable_banks b) THEN true ELSE false END`
	// 题干命中后按唯一键找题目。编码命中后再访问版本，OFFSET 0 保留这个连接顺序。
	// IS NOT TRUE 既去掉双重匹配，也保留只有编码命中且题干为 NULL 的版本。
	return prefix + eligible + projection + ` FROM question_bank_item_version v
JOIN LATERAL (
 SELECT i.* FROM question_bank_item i WHERE i.tenant_id=v.tenant_id AND i.id=v.item_id LIMIT 1
) i ON true
WHERE v.tenant_id=$1::uuid` + readable + searchItemAndVersionFilters + ` AND ` + stemMatches + `
UNION ALL
SELECT ` + projection + ` FROM question_bank_item i
JOIN LATERAL (
 SELECT v.* FROM question_bank_item_version v
 WHERE v.tenant_id=i.tenant_id AND v.item_id=i.id AND (` + stemMatches + `) IS NOT TRUE OFFSET 0
) v ON true
WHERE i.tenant_id=$1::uuid` + readable + searchItemAndVersionFilters + `
 AND ` + codeMatches + `)`
}

func (s *PostgresStore) RetireItem(ctx context.Context, scope auth.AccessScope, itemID string, in RetireItemInput) (Item, error) {
	if in.ExpectedRevision <= 0 {
		return Item{}, ErrInvalidInput
	}
	return pgMutation(ctx, s, scope, pgMutationCommand{op: "question_bank.item.retire", target: itemID, input: in, action: "retire"}, func(tx *sql.Tx) (Item, error) {
		i, err := s.item(ctx, tx, scope, itemID, "retire", " FOR UPDATE")
		if err != nil {
			return i, err
		}
		if i.Revision != in.ExpectedRevision {
			return i, ErrConflict
		}
		if i.Status != "active" {
			return i, ErrLocked
		}
		return scanItem(tx.QueryRowContext(ctx, `UPDATE question_bank_item SET status='retired',revision=revision+1 WHERE tenant_id=$1 AND id=$2 RETURNING `+itemCols, scope.TenantID, itemID))
	})
}
