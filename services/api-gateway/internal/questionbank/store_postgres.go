package questionbank

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/commandreceipt"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"github.com/jackc/pgx/v5/pgconn"
)

// 锁片段前保留空格；调用方直接追加到 SQL 末尾，共享锁范围仍限题库别名 b。
const (
	bankShareLockClause = " FOR SHARE OF b"
)

type PostgresStore struct{ db *sql.DB }

func NewPostgresStore(db *sql.DB) *PostgresStore { return &PostgresStore{db: db} }

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}
type scanner interface{ Scan(...any) error }

const bankCols = `b.id::text,b.tenant_id::text,b.school_id::text,b.name,b.description,b.status,b.revision,b.metadata_schema_version,b.created_by::text,b.created_at,b.updated_at`
const itemCols = `id::text,tenant_id::text,bank_id::text,item_code,subject_code,grade_scope,current_published_version_id::text,status,revision,created_by::text,created_at,kind`
const versionCols = `id::text,tenant_id::text,item_id::text,version_no,schema_version,revision,workflow_status,source_version_id::text,author_id::text,content_hash,content,created_at,updated_at,scoring,bundle_hash,(SELECT to_jsonb(h)-'tenant_id'-'version_id' FROM question_bank_handoff h WHERE h.tenant_id=question_bank_item_version.tenant_id AND h.version_id=question_bank_item_version.id)`

func scanBank(row scanner) (b Bank, err error) {
	err = row.Scan(&b.ID, &b.TenantID, &b.SchoolID, &b.Name, &b.Description, &b.Status, &b.Revision, &b.MetadataSchemaVersion, &b.CreatedBy, &b.CreatedAt, &b.UpdatedAt)
	return b, pgError(err)
}
func scanItem(row scanner) (i Item, err error) {
	err = row.Scan(&i.ID, &i.TenantID, &i.BankID, &i.ItemCode, &i.SubjectCode, &i.GradeScope, &i.CurrentPublishedVersionID, &i.Status, &i.Revision, &i.CreatedBy, &i.CreatedAt, &i.Kind)
	return i, pgError(err)
}
func scanVersion(row scanner) (v Version, err error) {
	var raw, scoring, handoff []byte
	err = row.Scan(&v.ID, &v.TenantID, &v.ItemID, &v.VersionNo, &v.SchemaVersion, &v.Revision, &v.WorkflowStatus, &v.SourceVersionID, &v.AuthorID, &v.ContentHash, &raw, &v.CreatedAt, &v.UpdatedAt, &scoring, &v.BundleHash, &handoff)
	if err != nil {
		return v, pgError(err)
	}
	err = json.Unmarshal(raw, &v.Content)
	if err == nil {
		err = json.Unmarshal(scoring, &v.Scoring)
	}
	if err == nil && len(handoff) > 0 {
		err = json.Unmarshal(handoff, &v.Handoff)
	}
	v.HashScope = "draft_content_v1"
	v.BundleSchemaVersion = 2
	return
}
func pgError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if pg.Code == "23505" {
			return ErrConflict
		}
		if pg.Code == "23503" || pg.Code == "23514" || pg.Code == "22P02" {
			return ErrInvalidInput
		}
	}
	return err
}
func (s *PostgresStore) bank(ctx context.Context, q queryer, scope auth.AccessScope, id, action, lock string) (Bank, error) {
	if !validScope(scope) || !validID(id) {
		return Bank{}, ErrNotFound
	}
	return scanBank(q.QueryRowContext(ctx, `SELECT `+bankCols+` FROM question_bank b WHERE b.tenant_id=$1::uuid AND b.id=$2::uuid AND `+bankSchoolScopeSQL("b.school_id", "$1", "$5", "$3", "$4")+` AND question_bank_actor_has_action(b.tenant_id,b.id,$5::uuid,$6) AND ($6='manage' OR question_bank_actor_has_action(b.tenant_id,b.id,$5::uuid,'read'))`+lock, scope.TenantID, id, scope.TenantWide, scope.SchoolIDs, scope.ActorID, action))
}
func (s *PostgresStore) GetBank(ctx context.Context, scope auth.AccessScope, id string) (Bank, error) {
	b, err := s.bank(ctx, s.db, scope, id, "read", "")
	if errors.Is(err, ErrNotFound) {
		return s.bank(ctx, s.db, scope, id, "manage", "")
	}
	return b, err
}
func (s *PostgresStore) item(ctx context.Context, q queryer, scope auth.AccessScope, id, action, lock string) (Item, error) {
	if !validScope(scope) || !validID(id) {
		return Item{}, ErrNotFound
	}
	i, err := scanItem(q.QueryRowContext(ctx, `SELECT `+itemCols+` FROM question_bank_item WHERE tenant_id=$1::uuid AND id=$2::uuid`, scope.TenantID, id))
	if err != nil {
		return i, err
	}
	if _, err = s.bank(ctx, q, scope, i.BankID, action, ""); err != nil {
		return Item{}, err
	}
	if lock != "" {
		return scanItem(q.QueryRowContext(ctx, `SELECT `+itemCols+` FROM question_bank_item WHERE tenant_id=$1::uuid AND id=$2::uuid`+lock, scope.TenantID, id))
	}
	return i, nil
}
func (s *PostgresStore) GetItem(ctx context.Context, scope auth.AccessScope, id string) (Item, error) {
	return s.item(ctx, s.db, scope, id, "read", "")
}
func (s *PostgresStore) version(ctx context.Context, q queryer, scope auth.AccessScope, id, action string) (Version, error) {
	if !validScope(scope) || !validID(id) {
		return Version{}, ErrNotFound
	}
	v, err := scanVersion(q.QueryRowContext(ctx, `SELECT `+versionCols+` FROM question_bank_item_version WHERE tenant_id=$1::uuid AND id=$2::uuid`, scope.TenantID, id))
	if err != nil {
		return v, err
	}
	_, err = s.item(ctx, q, scope, v.ItemID, action, "")
	if err != nil {
		return Version{}, err
	}
	return v, nil
}
func (s *PostgresStore) GetVersion(ctx context.Context, scope auth.AccessScope, id string) (Version, error) {
	v, err := s.version(ctx, s.db, scope, id, "read")
	if err != nil {
		return v, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT (SELECT id::text FROM question_bank_answer_version WHERE tenant_id=$1 AND version_id=$2 AND content_revision=$3),(SELECT id::text FROM question_bank_rubric_version WHERE tenant_id=$1 AND version_id=$2 AND content_revision=$3)`, scope.TenantID, id, v.Revision).Scan(&v.AnswerVersionID, &v.RubricVersionID)
	if err == nil {
		var provenanceRaw []byte
		var createdAt sql.NullTime
		sourceErr := s.db.QueryRowContext(ctx, `WITH RECURSIVE ancestry AS (
	  SELECT id,source_version_id FROM question_bank_item_version WHERE tenant_id=$1::uuid AND id=$2::uuid
	  UNION ALL SELECT v.id,v.source_version_id FROM question_bank_item_version v JOIN ancestry a ON a.source_version_id=v.id WHERE v.tenant_id=$1::uuid
	 ) SELECT i.provenance,i.created_at FROM ancestry a JOIN question_bank_import i ON i.tenant_id=$1::uuid AND i.target_version_id=a.id LIMIT 1`, scope.TenantID, id).Scan(&provenanceRaw, &createdAt)
		if sourceErr == nil {
			var provenance ImportProvenance
			err = json.Unmarshal(provenanceRaw, &provenance)
			provenance.CreatedAt = createdAt.Time
			v.ImportProvenance = &provenance
		} else if !errors.Is(sourceErr, sql.ErrNoRows) {
			err = sourceErr
		}
	}
	return v, err
}

type pgMutationCommand struct {
	op, target string
	input      any
	action     string
}

// 每次变更与其收据一同提交；命令锁在题库和条目锁之前获取。
// 重放仍检查操作者当前的内容 ACL；失败时不返回已保存的结果。
func pgMutation[T any](ctx context.Context, s *PostgresStore, scope auth.AccessScope, command pgMutationCommand, fn func(*sql.Tx) (T, error)) (out T, err error) {
	if !validScope(scope) {
		return out, auth.ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	identity := commandreceipt.Identity{TenantID: scope.TenantID, ActorID: scope.ActorID, Operation: command.op, TargetID: command.target}
	replay, err := commandreceipt.Load(ctx, tx, identity, command.input, &out)
	if err != nil {
		return out, err
	}
	if replay {
		if err = s.checkMutationReplay(ctx, tx, scope, command.action, out); err != nil {
			var zero T
			return zero, err
		}
		return out, tx.Commit()
	}
	out, err = fn(tx)
	if err != nil {
		return out, pgError(err)
	}
	switch v := any(out).(type) {
	case Version:
		err = s.scoringIDs(ctx, tx, scope.TenantID, &v)
		out = any(v).(T)
	case ItemResult:
		err = s.scoringIDs(ctx, tx, scope.TenantID, &v.Version)
		out = any(v).(T)
	case ImportResult:
		err = s.scoringIDs(ctx, tx, scope.TenantID, &v.Version)
		out = any(v).(T)
	}
	if err != nil {
		return out, err
	}
	var aggregate string
	facts := map[string]any{"operation": command.op, "command_id": commandreceipt.ID(ctx)}
	switch v := any(out).(type) {
	case Bank:
		aggregate = v.ID
		facts["revision"] = v.Revision
	case ItemResult:
		aggregate = v.Item.ID
		facts["version_id"], facts["content_hash"], facts["revision"] = v.Version.ID, v.Version.ContentHash, v.Version.Revision
	case Version:
		aggregate = v.ID
		facts["item_id"], facts["content_hash"], facts["revision"] = v.ItemID, v.ContentHash, v.Revision
	case MaterializeResult:
		aggregate = v.ExamID
		facts["source_version_ids"], facts["revision"] = v.SourceVersionIDs, v.Revision
	case MetadataSchema:
		aggregate = v.BankID
		facts["schema_version"] = v.Version
	case ACLDocument:
		aggregate = v.BankID
		facts["revision"] = v.Revision
	case Item:
		aggregate = v.ID
		facts["bank_id"], facts["revision"], facts["status"] = v.BankID, v.Revision, v.Status
	case ImportResult:
		aggregate = v.Item.ID
		facts["version_id"], facts["content_hash"], facts["bundle_hash"] = v.Version.ID, v.Version.ContentHash, v.Version.BundleHash
		facts["source_exam_id"], facts["source_question_id"] = v.Provenance.Source.ExamID, v.Provenance.Source.QuestionID
		facts["source_snapshot_hash"], facts["source_assessment_hash"] = v.Provenance.Source.SnapshotHash, v.Provenance.Source.AssessmentSnapshotHash
	}
	// 审计和 outbox 只接收指纹与身份，绝不接收题干或答案。
	facts["resource_id"] = aggregate
	payload, _ := json.Marshal(facts)
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_log(tenant_id,actor_id,action,target_type,target_id,after_value) VALUES($1::uuid,$2::uuid,$3,'question_bank',$4::uuid,$5::jsonb)`, scope.TenantID, scope.ActorID, command.op, aggregate, payload)
	if err != nil {
		return out, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO event_outbox(tenant_id,aggregate_type,aggregate_id,event_type,payload) VALUES($1::uuid,'question_bank',$2::uuid,$3,$4::jsonb)`, scope.TenantID, aggregate, command.op, payload)
	if err != nil {
		return out, err
	}
	if err = commandreceipt.Save(ctx, tx, identity, command.input, out); err != nil {
		return out, err
	}
	err = tx.Commit()
	return
}

func (s *PostgresStore) checkMutationReplay(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, action string, out any) (err error) {
	switch v := out.(type) {
	case Bank:
		_, err = s.bank(ctx, tx, scope, v.ID, action, "")
	case ItemResult:
		_, err = s.bank(ctx, tx, scope, v.Item.BankID, action, "")
	case Version:
		_, err = s.item(ctx, tx, scope, v.ItemID, action, "")
		// 返回整题的管理命令仍需内容读取授权；结构管理权限不能借回执读取题干答案。
		if err == nil && action == "manage" {
			_, err = s.item(ctx, tx, scope, v.ItemID, "read", "")
		}
	case MaterializeResult:
		err = s.checkMaterializeReplay(ctx, tx, scope, v)
	case MetadataSchema:
		_, err = s.bank(ctx, tx, scope, v.BankID, "manage", "")
	case ACLDocument:
		_, err = s.bank(ctx, tx, scope, v.BankID, "manage", "")
	case Item:
		_, err = s.item(ctx, tx, scope, v.ID, action, "")
	case ImportResult:
		err = s.checkImportReplay(ctx, tx, scope, v)
	}
	return err
}

func (s *PostgresStore) checkMaterializeReplay(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, out MaterializeResult) error {
	if err := s.checkExam(ctx, tx, scope, out.ExamID); err != nil {
		return err
	}
	for _, id := range out.SourceVersionIDs {
		if _, err := s.version(ctx, tx, scope, id, "read"); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) checkImportReplay(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, out ImportResult) error {
	if _, err := s.bank(ctx, tx, scope, out.Provenance.TargetBankID, "create", ""); err != nil {
		return err
	}
	if !scope.AllowsExam(out.Provenance.Source.ExamID) {
		return ErrNotFound
	}
	if out.Provenance.LinkedItemID != "" {
		_, err := s.item(ctx, tx, scope, out.Provenance.LinkedItemID, "edit", "")
		return err
	}
	return nil
}

func (s *PostgresStore) CreateBank(ctx context.Context, scope auth.AccessScope, input CreateBankInput) (Bank, error) {
	in, err := normalizeBank(input)
	if err != nil {
		return Bank{}, err
	}
	if !validScope(scope) {
		return Bank{}, auth.ErrForbidden
	}
	return pgMutation(ctx, s, scope, pgMutationCommand{op: "question_bank.create", input: input, action: "read"}, func(tx *sql.Tx) (Bank, error) {
		b, err := scanBank(tx.QueryRowContext(ctx, `INSERT INTO question_bank AS b(tenant_id,school_id,name,description,created_by) SELECT $1::uuid,$2::uuid,$3,$4,$5::uuid FROM school s WHERE s.tenant_id=$1::uuid AND s.id=$2::uuid AND s.status='active' AND s.deleted_at IS NULL AND `+bankSchoolScopeSQL("s.id", "$1", "$5", "$6", "$7")+` RETURNING `+bankCols, scope.TenantID, in.SchoolID, in.Name, in.Description, scope.ActorID, scope.TenantWide, scope.SchoolIDs))
		if errors.Is(err, ErrNotFound) {
			return Bank{}, auth.ErrForbidden
		}
		if err != nil {
			return b, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO question_bank_acl(tenant_id,bank_id,user_id,action) SELECT $1::uuid,$2::uuid,$3::uuid,action FROM unnest(ARRAY['read','create','edit','manage']) AS action`, scope.TenantID, b.ID, scope.ActorID)
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO question_bank_metadata_schema(tenant_id,bank_id,version,created_by) VALUES($1,$2,1,$3)`, scope.TenantID, b.ID, scope.ActorID)
		}
		return b, err
	})
}
func (s *PostgresStore) UpdateBank(ctx context.Context, scope auth.AccessScope, id string, in UpdateBankInput) (Bank, error) {
	if in.ExpectedRevision <= 0 || !oneOf(in.Status, "active", "archived") {
		return Bank{}, ErrInvalidInput
	}
	normalized, err := normalizeBank(CreateBankInput{SchoolID: "00000000-0000-0000-0000-000000000001", Name: in.Name, Description: in.Description})
	if err != nil {
		return Bank{}, err
	}
	return pgMutation(ctx, s, scope, pgMutationCommand{op: "question_bank.update", target: id, input: in, action: "manage"}, func(tx *sql.Tx) (Bank, error) {
		b, err := s.bank(ctx, tx, scope, id, "manage", " FOR UPDATE OF b")
		if err != nil {
			return b, err
		}
		if b.Revision != in.ExpectedRevision {
			return Bank{}, ErrConflict
		}
		return scanBank(tx.QueryRowContext(ctx, `UPDATE question_bank AS b SET name=$3,description=$4,status=$5,revision=revision+1,updated_at=now() WHERE tenant_id=$1::uuid AND id=$2::uuid RETURNING `+bankCols, scope.TenantID, id, normalized.Name, normalized.Description, in.Status))
	})
}
func (s *PostgresStore) CreateItem(ctx context.Context, scope auth.AccessScope, bankID string, input CreateItemInput) (ItemResult, error) {
	if input.Kind == "" {
		input.Kind = "question"
	}
	if !oneOf(input.Kind, "question", "rubric_template") {
		return ItemResult{}, ErrInvalidInput
	}
	content, err := normalizeContent(input.Content)
	if err != nil || !codePattern.MatchString(input.ItemCode) {
		return ItemResult{}, ErrInvalidInput
	}
	op := "question_bank.item.create"
	if input.Kind == "rubric_template" {
		op = "question_bank.template.create"
	}
	return pgMutation(ctx, s, scope, pgMutationCommand{op: op, target: bankID, input: input, action: "create"}, func(tx *sql.Tx) (ItemResult, error) {
		b, err := s.bank(ctx, tx, scope, bankID, "create", bankShareLockClause)
		if err != nil {
			return ItemResult{}, err
		}
		if b.Status != "active" {
			return ItemResult{}, ErrLocked
		}
		schema, err := s.metadataSchema(ctx, tx, scope, bankID, b.MetadataSchemaVersion, "create")
		if err != nil {
			return ItemResult{}, err
		}
		if err = validationErr(validateContentMetadata(schema, content, true)); err != nil {
			return ItemResult{}, err
		}
		i, err := scanItem(tx.QueryRowContext(ctx, `INSERT INTO question_bank_item(tenant_id,bank_id,item_code,subject_code,grade_scope,created_by,kind) VALUES($1::uuid,$2::uuid,$3,$4,$5,$6::uuid,$7) RETURNING `+itemCols, scope.TenantID, bankID, input.ItemCode, content.Metadata.SubjectCode, content.Metadata.GradeScope, scope.ActorID, input.Kind))
		if err != nil {
			return ItemResult{}, err
		}
		v, err := s.insertVersion(ctx, tx, scope, versionInsert{itemID: i.ID, no: 1, schemaVersion: b.MetadataSchemaVersion, content: content, scoring: emptyScoring()})
		return ItemResult{Item: i, Version: v}, err
	})
}

type versionInsert struct {
	itemID            string
	no, schemaVersion int
	source            *string
	content           Content
	scoring           Scoring
}

func (s *PostgresStore) insertVersion(ctx context.Context, tx *sql.Tx, scope auth.AccessScope, in versionInsert) (Version, error) {
	// 整包哈希及答案、Rubric 子版本由数据库触发器维护，定义见迁移 000141。
	raw, _ := json.Marshal(in.content)
	scoreRaw, _ := json.Marshal(in.scoring)
	v, err := scanVersion(tx.QueryRowContext(ctx, `INSERT INTO question_bank_item_version(tenant_id,item_id,version_no,schema_version,source_version_id,author_id,content,content_hash,scoring) VALUES($1::uuid,$2::uuid,$3,$4,$5::uuid,$6::uuid,$7::jsonb,$8,$9::jsonb) RETURNING `+versionCols, scope.TenantID, in.itemID, in.no, in.schemaVersion, in.source, scope.ActorID, raw, contentHash(in.content), scoreRaw))
	if err == nil && in.source != nil {
		err = s.copyReferenceGrant(ctx, tx, scope, *in.source, v.ID, in.scoring.ReferenceMaterials)
	}
	return v, err
}
func (s *PostgresStore) CreateVersion(ctx context.Context, scope auth.AccessScope, itemID string, in CreateVersionInput) (Version, error) {
	if !validID(in.SourceVersionID) {
		return Version{}, ErrInvalidInput
	}
	return pgMutation(ctx, s, scope, pgMutationCommand{op: "question_bank.version.create", target: itemID, input: in, action: "edit"}, func(tx *sql.Tx) (Version, error) {
		i, err := s.item(ctx, tx, scope, itemID, "edit", "")
		if err != nil {
			return Version{}, err
		}
		b, err := s.bank(ctx, tx, scope, i.BankID, "edit", bankShareLockClause)
		if err != nil {
			return Version{}, err
		}
		i, err = s.item(ctx, tx, scope, itemID, "edit", " FOR UPDATE")
		if err != nil {
			return Version{}, err
		}
		if b.Status != "active" || i.Status != "active" {
			return Version{}, ErrLocked
		}
		source, err := s.version(ctx, tx, scope, in.SourceVersionID, "edit")
		if err != nil {
			return Version{}, err
		}
		if source.ItemID != itemID {
			return Version{}, ErrInvalidInput
		}
		var no int
		// 此处已持有题目行锁，才能安全地用 MAX+1 分配同一题目的下一版本号。
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(version_no),0)+1 FROM question_bank_item_version WHERE tenant_id=$1::uuid AND item_id=$2::uuid`, scope.TenantID, itemID).Scan(&no)
		if err != nil {
			return Version{}, err
		}
		content, err := normalizeContent(source.Content)
		if err != nil {
			return Version{}, err
		}
		return s.insertVersion(ctx, tx, scope, versionInsert{itemID: itemID, no: no, schemaVersion: b.MetadataSchemaVersion, source: &source.ID, content: content, scoring: source.Scoring})
	})
}
func (s *PostgresStore) UpdateVersion(ctx context.Context, scope auth.AccessScope, id string, input UpdateVersionInput) (Version, error) {
	content, err := normalizeContent(input.Content)
	if err != nil || input.ExpectedRevision <= 0 {
		return Version{}, ErrInvalidInput
	}
	return pgMutation(ctx, s, scope, pgMutationCommand{op: "question_bank.version.update", target: id, input: input, action: "edit"}, func(tx *sql.Tx) (Version, error) {
		v, err := s.version(ctx, tx, scope, id, "edit")
		if err != nil {
			return Version{}, err
		}
		i, err := s.item(ctx, tx, scope, v.ItemID, "edit", "")
		if err != nil {
			return Version{}, err
		}
		b, err := s.bank(ctx, tx, scope, i.BankID, "edit", bankShareLockClause)
		if err != nil {
			return Version{}, err
		}
		if b.Status != "active" || i.Status != "active" || v.WorkflowStatus != "draft" {
			return Version{}, ErrLocked
		}
		schema, err := s.metadataSchema(ctx, tx, scope, i.BankID, v.SchemaVersion, "edit")
		if err != nil {
			return Version{}, err
		}
		if err = validationErr(validateContentMetadata(schema, content, true)); err != nil {
			return Version{}, err
		}
		if input.Scoring != nil {
			// 评分预处理先取与独立评分保存相同的锁和资产权限，再一次更新整份草稿。
			v, i, err = s.lockedVersion(ctx, tx, scope, id, "edit")
			if err != nil {
				return Version{}, err
			}
			if v.WorkflowStatus != "draft" {
				return Version{}, ErrLocked
			}
			if v.Revision != input.ExpectedRevision {
				return Version{}, ErrConflict
			}
			scoring, err := normalizeScoring(*input.Scoring)
			if err != nil {
				return Version{}, err
			}
			scoring, err = s.prepareVersionScoring(ctx, tx, scope, i, v, scoring)
			if err != nil {
				return Version{}, err
			}
			rawContent, _ := json.Marshal(content)
			rawScoring, _ := json.Marshal(scoring)
			return scanVersion(tx.QueryRowContext(ctx, `UPDATE question_bank_item_version SET content=$3::jsonb,content_hash=$4,scoring=$5::jsonb,revision=revision+1,updated_at=now() WHERE tenant_id=$1 AND id=$2 RETURNING `+versionCols, scope.TenantID, id, rawContent, contentHash(content), rawScoring))
		}
		raw, _ := json.Marshal(content)
		result, err := scanVersion(tx.QueryRowContext(ctx, `UPDATE question_bank_item_version SET content=$3::jsonb,content_hash=$4,revision=revision+1,updated_at=now() WHERE tenant_id=$1::uuid AND id=$2::uuid AND revision=$5 AND workflow_status='draft' RETURNING `+versionCols, scope.TenantID, id, raw, contentHash(content), input.ExpectedRevision))
		if errors.Is(err, ErrNotFound) {
			return Version{}, ErrConflict
		}
		return result, err
	})
}

func (s *PostgresStore) ListBanks(ctx context.Context, scope auth.AccessScope, filter Filter) (page BankPage, err error) {
	f := cleanFilter(filter)
	page = BankPage{Banks: []Bank{}, Limit: f.Limit, Offset: f.Offset}
	if !validScope(scope) {
		return page, auth.ErrForbidden
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	where := ` FROM question_bank b WHERE b.tenant_id=$1::uuid AND ` + bankSchoolScopeSQL("b.school_id", "$1", "$4", "$2", "$3") + `
AND EXISTS (SELECT 1 FROM actor_bank_actions a WHERE a.bank_id=b.id AND a.action IN ('read','manage'))
AND (b.name ILIKE '%'||$5||'%' ESCAPE E'\\' OR b.description ILIKE '%'||$5||'%' ESCAPE E'\\')`
	args := []any{scope.TenantID, scope.TenantWide, scope.SchoolIDs, scope.ActorID, db.EscapeLikePattern(f.Query)}
	if err = tx.QueryRowContext(ctx, actorBankActionsCTE+`SELECT count(*)`+where, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	rows, err := tx.QueryContext(ctx, actorBankActionsCTE+`SELECT `+bankCols+where+` ORDER BY b.created_at DESC,b.id LIMIT $6 OFFSET $7`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		b, e := scanBank(rows)
		if e != nil {
			return page, e
		}
		page.Banks = append(page.Banks, b)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, err
	}
	return page, tx.Commit()
}
func (s *PostgresStore) ListItems(ctx context.Context, scope auth.AccessScope, bankID string, filter Filter) (page ItemPage, err error) {
	f := cleanFilter(filter)
	page = ItemPage{Items: []Item{}, Limit: f.Limit, Offset: f.Offset}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	if _, err = s.bank(ctx, tx, scope, bankID, "read", ""); err != nil {
		return page, err
	}
	kind := f.Kind
	if kind == "" {
		kind = "question"
	}
	where := ` FROM question_bank_item WHERE tenant_id=$1::uuid AND bank_id=$2::uuid AND item_code ILIKE '%'||$3||'%' ESCAPE E'\\' AND kind=$4`
	query := db.EscapeLikePattern(f.Query)
	if err = tx.QueryRowContext(ctx, `SELECT count(*)`+where, scope.TenantID, bankID, query, kind).Scan(&page.Total); err != nil {
		return page, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+itemCols+where+` ORDER BY created_at DESC,id LIMIT $5 OFFSET $6`, scope.TenantID, bankID, query, kind, f.Limit, f.Offset)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		i, e := scanItem(rows)
		if e != nil {
			return page, e
		}
		page.Items = append(page.Items, i)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, err
	}
	return page, tx.Commit()
}
func (s *PostgresStore) ListVersions(ctx context.Context, scope auth.AccessScope, itemID string, filter Filter) (page VersionPage, err error) {
	f := cleanFilter(filter)
	page = VersionPage{Versions: []Version{}, Limit: f.Limit, Offset: f.Offset}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	if _, err = s.item(ctx, tx, scope, itemID, "read", ""); err != nil {
		return page, err
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM question_bank_item_version WHERE tenant_id=$1::uuid AND item_id=$2::uuid`, scope.TenantID, itemID).Scan(&page.Total); err != nil {
		return page, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+versionCols+` FROM question_bank_item_version WHERE tenant_id=$1::uuid AND item_id=$2::uuid ORDER BY version_no DESC LIMIT $3 OFFSET $4`, scope.TenantID, itemID, f.Limit, f.Offset)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanVersion(rows)
		if e != nil {
			return page, e
		}
		page.Versions = append(page.Versions, v)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return page, err
	}
	return page, tx.Commit()
}
