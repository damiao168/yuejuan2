package paper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// 独立 schema 让服务自行提交事务，也能从第二条连接核对行锁。
func openPaperUUIDPostgres(t *testing.T, ddl string) (*sql.DB, func(string, ...any)) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	schema := pgx.Identifier{"paper_uuid_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.ExecContext(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop paper fixture schema: %v", err)
		}
	})
	cfg.RuntimeParams["search_path"] = schema + ",pg_catalog"
	cfg.RuntimeParams["statement_timeout"] = "10s"
	database := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = database.Close() })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatalf("execute paper fixture SQL: %v", err)
		}
	}
	exec(ddl)
	return database, exec
}

const paperUUIDAssetDDL = `
CREATE TABLE file_asset (
 id uuid PRIMARY KEY, tenant_id uuid, exam_id uuid, school_id uuid, submission_id uuid,
 owner_type text DEFAULT 'exam', owner_id uuid, original_name text DEFAULT 'fixture',
 content_type text DEFAULT 'application/pdf', size_bytes bigint, hash_sha256 text,
 storage_bucket text DEFAULT 'fixture', storage_key text, uploaded_by uuid, visibility text DEFAULT 'private',
 lifecycle_status text DEFAULT 'active', revision bigint DEFAULT 1, last_storage_error text,
 delete_attempts int DEFAULT 0, last_storage_error_at timestamptz, retention_until timestamptz,
 legal_hold bool DEFAULT false, verified_at timestamptz, created_at timestamptz DEFAULT now(),
 reference_crop_json jsonb, deleted_at timestamptz
);
`

const paperUUIDManifestDDL = `
CREATE TABLE question_reference_manifest (
 id uuid PRIMARY KEY, tenant_id uuid, exam_id uuid, question_id uuid, revision int, mode text,
 content_hash text, authorization_revision int DEFAULT 1, use_state text DEFAULT 'active',
 created_by uuid, created_at timestamptz DEFAULT now(), origin_manifest_id uuid,
 previous_manifest_id uuid, command_id text, request_hash text, exam_use_grant_json jsonb
);
CREATE TABLE question_reference_manifest_item (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid, manifest_id uuid, ordinal int, role text,
 source_file_asset_id uuid, page_file_asset_id uuid, derived_file_asset_id uuid, payload jsonb
);
`

func TestPaperRegistrationUUIDPredicatesPostgres(t *testing.T) {
	database, exec := openPaperUUIDPostgres(t, paperUUIDAssetDDL+`
CREATE TABLE exam (id uuid PRIMARY KEY, tenant_id uuid, status text, deleted_at timestamptz);
CREATE TABLE exam_paper (
 id uuid PRIMARY KEY, tenant_id uuid, exam_id uuid, file_asset_id uuid,
 version_no int, status text, uploaded_by uuid, purpose text, deleted_at timestamptz
);
CREATE TABLE question (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), tenant_id uuid, exam_id uuid, exam_paper_id uuid, question_no text,
 question_type text, score numeric, stem text, knowledge_points jsonb, answer_area jsonb,
 sort_order int, status text, parent_question_no text, subquestion_no text, options jsonb
);
`)
	ctx := t.Context()
	tenant, exam, otherExam, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	const asset = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	exec(`INSERT INTO exam(id,tenant_id,status) VALUES($1,$3,'draft'),($2,$3,'draft')`, exam, otherExam, tenant)
	exec(`INSERT INTO file_asset(id,tenant_id,size_bytes,hash_sha256,storage_key) VALUES($1,$2,15,'uploaded-hash','paper.pdf')`, asset, tenant)

	store := NewPostgresStore(database)
	for _, badID := range []string{strings.ToUpper(asset), "{" + asset + "}", "bad-uuid", uuid.NewString()} {
		if _, err := store.CreatePaper(ctx, tenant, exam, actor, CreatePaperInput{FileAssetID: badID}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("create paper with asset %q: got %v, want ErrNotFound", badID, err)
		}
	}
	input := CreatePaperInput{FileAssetID: asset, File: FileAssetInput{OriginalName: "ignored"}}
	first, err := store.CreatePaper(ctx, tenant, exam, actor, input)
	if err != nil || first.ID == "" || first.FileAssetID != asset || first.VersionNo != 1 || first.Duplicate || first.File.OriginalName != "fixture" {
		t.Fatalf("first registration: %+v, %v", first, err)
	}
	replay, err := store.CreatePaper(ctx, tenant, exam, actor, input)
	if err != nil || replay.ID != first.ID || replay.VersionNo != 1 || !replay.Duplicate {
		t.Fatalf("registration replay: %+v, %v", replay, err)
	}
	var linkedExam, ownerID, ownerType string
	err = database.QueryRowContext(ctx, `SELECT exam_id::text,owner_id::text,owner_type FROM file_asset WHERE tenant_id=$1 AND id=$2`, tenant, asset).Scan(&linkedExam, &ownerID, &ownerType)
	if err != nil || linkedExam != exam || ownerID != first.ID || ownerType != "exam_paper" {
		t.Fatalf("asset link: %q %q %q, %v", linkedExam, ownerID, ownerType, err)
	}
	if _, err = store.CreatePaper(ctx, tenant, otherExam, actor, input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("different exam rebound registered asset: %v", err)
	}
	input.Purpose = PaperPurposeAnswerSheet
	if _, err = store.CreatePaper(ctx, tenant, exam, actor, input); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("different purpose reused registered asset: %v", err)
	}
	exec(`UPDATE file_asset SET deleted_at=now() WHERE id=$1`, asset)
	if _, err = store.CreatePaper(ctx, tenant, exam, actor, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted registered asset: %v", err)
	}

	question := CreateQuestionInput{QuestionNo: "1", QuestionType: "short_answer", Score: 1}
	for _, badID := range []string{"{" + first.ID + "}", "bad-uuid", uuid.NewString()} {
		question.ExamPaperID = badID
		if _, err := store.CreateQuestion(ctx, tenant, exam, actor, question); !errors.Is(err, ErrNotFound) {
			t.Fatalf("create question with paper %q: got %v, want ErrNotFound", badID, err)
		}
	}
	question.ExamPaperID = first.ID
	if _, err = store.CreateQuestion(ctx, tenant, otherExam, actor, question); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-exam paper: %v", err)
	}
	if created, err := store.CreateQuestion(ctx, tenant, exam, actor, question); err != nil || created.ExamPaperID != first.ID {
		t.Fatalf("canonical paper: %+v, %v", created, err)
	}
	question.ExamPaperID = ""
	if created, err := store.CreateQuestion(ctx, tenant, exam, actor, question); err != nil || created.ExamPaperID != "" {
		t.Fatalf("optional paper: %+v, %v", created, err)
	}
}

func TestReferenceSnapshotUUIDPredicatesPostgres(t *testing.T) {
	database, exec := openPaperUUIDPostgres(t, paperUUIDManifestDDL+`
CREATE TABLE exam_question_snapshot (id uuid PRIMARY KEY, tenant_id uuid, exam_id uuid, question_id uuid, content_hash text);
CREATE TABLE exam_readiness_snapshot (tenant_id uuid, exam_id uuid, status text, confirmed_at timestamptz, import_snapshot_json jsonb);
`)
	ctx := t.Context()
	tenant, exam, question, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	const snapshot = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeee01"
	const frozenManifest = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeee02"
	newestManifest := uuid.NewString()
	exec(`INSERT INTO question_reference_manifest(id,tenant_id,exam_id,question_id,revision,mode,content_hash,created_by)
	      VALUES($1,$3,$4,$5,1,'text_only','frozen',$6),($2,$3,$4,$5,2,'text_only','new',$6)`, frozenManifest, newestManifest, tenant, exam, question, actor)
	exec(`INSERT INTO exam_question_snapshot VALUES($1,$2,$3,$4,'assessment-hash')`, snapshot, tenant, exam, question)
	insert := `INSERT INTO exam_readiness_snapshot VALUES($1,$2,'passed',now(),jsonb_build_object('questions',jsonb_build_array(
	          jsonb_build_object('id',$3::text,'assessment_snapshot_id',$4::text,'assessment_snapshot_hash',$5::text,
	                             'reference_materials',jsonb_build_object('manifest_id',$6::text)))))`
	exec(insert, tenant, exam, question, snapshot, "assessment-hash", frozenManifest)
	exec(insert, tenant, exam, question, strings.ToUpper(snapshot), "assessment-hash", newestManifest)
	exec(insert, tenant, exam, question, snapshot, "old-assessment-hash", newestManifest)

	service := &ReferenceMaterialsService{db: database}
	// 参数由 UUID 列定位，可使用 PostgreSQL 接受的写法。已持久化 JSON 仍以标准文本核对。
	for _, providedSnapshot := range []string{snapshot, "{" + strings.ToUpper(snapshot) + "}"} {
		m, err := service.ForSnapshot(ctx, tenant, exam, question, providedSnapshot)
		if err != nil || !m.Frozen || m.ID != frozenManifest || m.Revision != 1 {
			t.Fatalf("frozen manifest for %q: %+v, %v", providedSnapshot, m, err)
		}
	}
	if m, err := loadReferenceMaterials(ctx, database, tenant, exam, question, ""); err != nil || m.ID != newestManifest {
		t.Fatalf("empty manifest selector: %+v, %v", m, err)
	}
	for _, legacyManifest := range []string{strings.ToUpper(frozenManifest), "not-a-uuid", uuid.NewString()} {
		exec(`TRUNCATE exam_readiness_snapshot`)
		exec(insert, tenant, exam, question, snapshot, "assessment-hash", legacyManifest)
		if m, err := service.ForSnapshot(ctx, tenant, exam, question, snapshot); !errors.Is(err, ErrNotFound) || !m.Frozen || m.Mode != "legacy_unrecorded" {
			t.Fatalf("bad legacy manifest %q: %+v, %v", legacyManifest, m, err)
		}
	}
	exec(`TRUNCATE exam_readiness_snapshot`)
	exec(insert, tenant, exam, question, strings.ToUpper(snapshot), "assessment-hash", newestManifest)
	if m, err := service.ForSnapshot(ctx, tenant, exam, question, snapshot); err != nil || !m.Frozen || m.Mode != "legacy_unrecorded" || m.ID != "" {
		t.Fatalf("noncanonical JSON snapshot should not bind: %+v, %v", m, err)
	}
}

func TestReferenceSourcesAndCropUUIDPredicatesPostgres(t *testing.T) {
	database, exec := openPaperUUIDPostgres(t, paperUUIDAssetDDL+paperUUIDManifestDDL+`
CREATE TABLE exam (id uuid PRIMARY KEY, tenant_id uuid, status text, deleted_at timestamptz);
CREATE TABLE question (id uuid PRIMARY KEY, tenant_id uuid, exam_id uuid, bank_content jsonb, source_content_hash text, source_type text, deleted_at timestamptz);
CREATE TABLE paper_import_job (id uuid PRIMARY KEY, tenant_id uuid, exam_id uuid, current_generation int, source_revision text, deleted_at timestamptz);
CREATE TABLE paper_import_source (id uuid PRIMARY KEY, tenant_id uuid, paper_import_id uuid, file_asset_id uuid, deleted_at timestamptz);
CREATE TABLE paper_import_parse_input (run_id uuid PRIMARY KEY, tenant_id uuid, paper_import_id uuid, generation int, source_revision text, pages jsonb);
CREATE TABLE submission (tenant_id uuid, id uuid, student_id uuid, deleted_at timestamptz);
CREATE TABLE question_bank_item_asset (tenant_id uuid, file_asset_id uuid, version_id uuid);
CREATE TABLE question_bank_item_version (tenant_id uuid, id uuid, item_id uuid);
CREATE TABLE question_bank_item (tenant_id uuid, id uuid, bank_id uuid);
CREATE FUNCTION question_bank_actor_has_action(uuid,uuid,uuid,text) RETURNS bool LANGUAGE sql AS 'SELECT false';
CREATE FUNCTION reference_authorization_active(uuid,uuid) RETURNS bool LANGUAGE sql AS 'SELECT true';
CREATE TABLE business_command_receipt (
 tenant_id uuid, actor_id uuid, command_id text, operation text, target_id text, request_hash text, result jsonb,
 PRIMARY KEY(tenant_id,actor_id,command_id)
);
`)
	ctx := t.Context()
	tenant, exam, question, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	job, run, page, legacyPage := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	const asset = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeee03"
	const source = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeee04"
	const crop = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeee05"
	scope := auth.AccessScope{TenantID: tenant, ActorID: actor, TenantWide: true}
	objects := files.NewMemoryObjectStorage()
	service := NewReferenceMaterialsService(database, files.NewPostgresStore(database), objects, "fixture")
	exec(`INSERT INTO exam(id,tenant_id,status) VALUES($1,$2,'draft')`, exam, tenant)
	exec(`INSERT INTO question(id,tenant_id,exam_id) VALUES($1,$2,$3)`, question, tenant, exam)
	exec(`INSERT INTO paper_import_job VALUES($1,$2,$3,1,'current',NULL)`, job, tenant, exam)
	exec(`INSERT INTO paper_import_source VALUES($1,$2,$3,$4,NULL)`, source, tenant, job, asset)

	var imageBody bytes.Buffer
	if err := png.Encode(&imageBody, image.NewNRGBA(image.Rect(0, 0, 6, 4))); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(imageBody.Bytes()))
	for _, id := range []string{asset, page, legacyPage} {
		if err := objects.Put(ctx, "fixture", id, bytes.NewReader(imageBody.Bytes()), int64(imageBody.Len()), "image/png"); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO file_asset(id,tenant_id,exam_id,content_type,size_bytes,hash_sha256,storage_key)
		      VALUES($1,$2,$3,'image/png',$4,$5,$6)`, id, tenant, exam, imageBody.Len(), hash, id)
	}
	pages, err := json.Marshal([]map[string]any{
		{"source_id": source, "file_asset_id": page, "page_no": 1},
		{"source_id": strings.ToUpper(source), "file_asset_id": legacyPage, "page_no": 2},
		{"source_id": "{" + source + "}", "file_asset_id": legacyPage, "page_no": 3},
		{"source_id": "bad-uuid", "file_asset_id": legacyPage, "page_no": 4},
		{"file_asset_id": legacyPage, "page_no": 5},
		{"source_id": source + "\n", "file_asset_id": legacyPage, "page_no": 6},
	})
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO paper_import_parse_input VALUES($1,$2,$3,1,'current',$4::jsonb)`, run, tenant, job, pages)
	sources, err := service.Sources(ctx, scope, exam)
	if err != nil || len(sources) != 2 {
		t.Fatalf("reference sources: %+v, %v", sources, err)
	}
	byKind := make(map[string]ReferenceMaterialSource)
	for _, item := range sources {
		byKind[item.Kind] = item
	}
	decoded := byKind["decoded_page"]
	if decoded.SourceAssetID != asset || decoded.PageAssetID != page || decoded.PageNo != 1 || byKind["import_image"].PageAssetID != asset {
		t.Fatalf("reference source identities: %+v", sources)
	}
	// 两种来源都做事务内复核。JSON 页即使指向一张实际存在的图，也必须匹配原来源 ID。
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, item := range sources {
		if err := referenceSourceCurrentTx(ctx, tx, tenant, exam, item); err != nil {
			t.Fatalf("current %s: %v", item.Kind, err)
		}
		for _, badID := range []string{strings.ToUpper(asset), "{" + asset + "}", "bad-uuid"} {
			altered := item
			altered.SourceAssetID = badID
			if err := referenceSourceCurrentTx(ctx, tx, tenant, exam, altered); !errors.Is(err, ErrConflict) {
				t.Fatalf("%s with source asset %q: got %v, want ErrConflict", item.Kind, badID, err)
			}
		}
	}
	legacy := decoded
	legacy.PageAssetID = legacyPage
	if err := referenceSourceCurrentTx(ctx, tx, tenant, exam, legacy); !errors.Is(err, ErrConflict) {
		t.Fatalf("decoded page with legacy source ID: got %v, want ErrConflict", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	item := ReferenceMaterialItem{CropRef: crop, Source: decoded, SHA256: hash, SizeBytes: int64(imageBody.Len())}
	cropJSON, err := json.Marshal(map[string]any{
		"item": item, "source_id": asset, "page_id": page, "source_hash": hash, "question_id": question,
	})
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO file_asset(id,tenant_id,exam_id,owner_type,hash_sha256,reference_crop_json)
	      VALUES($1,$2,$3,'question_reference_crop',$4,$5::jsonb)`, crop, tenant, exam, hash, cropJSON)
	saveCrop := func(cropID string, revision int) (ReferenceMaterials, error) {
		t.Helper()
		var input SaveReferenceMaterialsInput
		body := fmt.Sprintf(`{"command_id":%q,"expected_revision":%d,"mode":"reference_images","items":[{"crop_ref":%q,"role":"question_diagram","ordinal":1}]}`, uuid.NewString(), revision, cropID)
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			t.Fatal(err)
		}
		return service.Save(ctx, scope, exam, question, input)
	}
	for _, cropID := range []string{strings.ToUpper(crop), "{" + crop + "}", "bad-uuid"} {
		if _, err := saveCrop(cropID, 0); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("legacy crop %q: got %v, want sql.ErrNoRows", cropID, err)
		}
	}
	m, err := saveCrop(crop, 0)
	if err != nil || m.Revision != 1 || len(m.Items) != 1 || m.Items[0].FileAssetID != crop {
		t.Fatalf("canonical crop: %+v, %v", m, err)
	}

	// 模拟历史清单中记录的非规范裁图引用。继续保存只能继承前一版授权。
	legacyCrop := strings.ToUpper(crop)
	exec(`UPDATE question_reference_manifest_item SET payload=jsonb_set(payload,'{crop_ref}',to_jsonb($2::text)) WHERE manifest_id=$1`, m.ID, legacyCrop)
	revised, err := saveCrop(legacyCrop, m.Revision)
	if err != nil || revised.Revision != 2 || len(revised.Items) != 1 || revised.Items[0].FileAssetID != crop {
		t.Fatalf("inherited crop: %+v, %v", revised, err)
	}
	var origin string
	err = database.QueryRowContext(ctx, `SELECT COALESCE(origin_manifest_id::text,'') FROM question_reference_manifest WHERE id=$1`, revised.ID).Scan(&origin)
	if err != nil || origin != m.ID {
		t.Fatalf("inherited origin = %q, %v, want %q", origin, err, m.ID)
	}
}

func TestReferenceReadinessUUIDLocksPostgres(t *testing.T) {
	database, exec := openPaperUUIDPostgres(t, paperUUIDAssetDDL+paperUUIDManifestDDL+`
CREATE FUNCTION reference_authorization_active(uuid,uuid) RETURNS bool LANGUAGE sql AS 'SELECT true';
`)
	ctx := t.Context()
	tenant, exam, originExam, question, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	manifest, parent, other, source, page, cropped := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO question_reference_manifest(id,tenant_id,exam_id,question_id,revision,mode,content_hash,created_by,origin_manifest_id)
	      VALUES($1,$4,$5,$7,1,'reference_images','bound',$8,$2),($2,$4,$6,$7,1,'reference_images','parent',$8,NULL),
	            ($3,$4,$5,$7,2,'text_only','unbound',$8,NULL)`, manifest, parent, other, tenant, exam, originExam, question, actor)
	exec(`INSERT INTO file_asset(id,tenant_id,hash_sha256) VALUES($1,$4,'src'),($2,$4,'page'),($3,$4,'crop')`, source, page, cropped, tenant)
	exec(`INSERT INTO question_reference_manifest_item(tenant_id,manifest_id,source_file_asset_id,page_file_asset_id,derived_file_asset_id,payload)
	      VALUES($1,$2,$3,$4,$5,'{"source":{"source_sha256":"src","sha256":"page"},"sha256":"crop"}')`, tenant, manifest, source, page, cropped)
	questions := []Question{{ID: question, ReferenceMaterials: &ReferenceMaterialBinding{
		ID: manifest, Mode: "reference_images", Revision: 1, ContentHash: "bound", ImageCount: 1,
	}}}
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := lockReadinessReferenceMaterials(ctx, tx, tenant, exam, questions); err != nil {
		t.Fatal(err)
	}
	// NOWAIT 在第二条连接区分目标清单、跨考试祖先、引用资产与无关清单。
	for _, row := range []struct{ table, id string }{
		{"question_reference_manifest", manifest},
		{"question_reference_manifest", parent},
		{"file_asset", source},
		{"file_asset", page},
		{"file_asset", cropped},
	} {
		var id string
		err := database.QueryRowContext(ctx, "SELECT id::text FROM "+row.table+" WHERE id=$1 FOR UPDATE NOWAIT", row.id).Scan(&id)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			t.Fatalf("expected shared lock for %s %s: %v", row.table, row.id, err)
		}
	}
	var id string
	if err := database.QueryRowContext(ctx, `SELECT id::text FROM question_reference_manifest WHERE id=$1 FOR UPDATE NOWAIT`, other).Scan(&id); err != nil || id != other {
		t.Fatalf("unbound manifest unexpectedly locked: %q, %v", id, err)
	}
}
