package scorerelease

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/files"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresRetentionReportPreservesBusinessEvidence(t *testing.T) {
	f := newAnonymousRegistryFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	config, err := pgx.ParseConfig(os.Getenv("EDUGRADE_E2E_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRowContext(ctx, `SELECT current_database()`).Scan(&config.Database); err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["role"] = "edugrade_tenant_runtime"
	config.RuntimeParams["edugrade.tenant_id"] = "maintenance"
	reportDB := stdlib.OpenDB(*config)
	defer reportDB.Close()
	store := files.NewPostgresStore(reportDB)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}

	insertAsset := func(id, tenant, actor, owner, exam, submission, ownerID, key string, retention any, hold bool) (string, string) {
		t.Helper()
		if id == "" {
			id = uuid.NewString()
		}
		if key == "" {
			key = "tenant/" + tenant + "/" + id
		}
		exec(`INSERT INTO file_asset(id,tenant_id,uploaded_by,owner_type,exam_id,submission_id,owner_id,original_name,content_type,
  size_bytes,hash_sha256,storage_bucket,storage_key,visibility,retention_until,legal_hold)
VALUES($1::uuid,$2::uuid,$3::uuid,$4,NULLIF($5,'')::uuid,NULLIF($6,'')::uuid,NULLIF($7,'')::uuid,'synthetic.png','image/png',1,
  replace($1::text,'-','') || repeat('0',32),'retention-fixture',$8,'private',now()+$9::interval,$10)`,
			id, tenant, actor, owner, exam, submission, ownerID, key, retention, hold)
		return id, key
	}
	insertGeneric := func(tenant, actor, key string, retention any, hold bool) (string, string) {
		t.Helper()
		return insertAsset("", tenant, actor, "generic", "", "", "", key, retention, hold)
	}
	newExam := func() string {
		t.Helper()
		examID := uuid.NewString()
		exec(`INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
SELECT $1::uuid,tenant_id,school_id,'留存检查合成考试',subject,exam_type,total_score,status,grading_mode,publish_policy,created_by
FROM exam WHERE id=$2::uuid`, examID, f.exam)
		return examID
	}
	newCapture := func(exam string) (string, string) {
		t.Helper()
		batchID := uuid.NewString()
		exec(`INSERT INTO capture_batch(id,tenant_id,exam_id,name,source_type,operator_id)
VALUES($1::uuid,$2::uuid,$3::uuid,'合成批次','web_upload',$4::uuid)`, batchID, f.tenant, exam, f.actor)
		id, _ := insertAsset("", f.tenant, f.actor, "capture_batch", exam, "", batchID, "", "-1 hour", false)
		return id, batchID
	}

	// 固定首条排序，确保续页断言覆盖新建业务引用的采集原件。
	generic, _ := insertAsset("00000000-0000-0000-0000-000000000001", f.tenant, f.actor, "generic", "", "", "", "", "-1 hour", false)
	insertGeneric(f.tenant, f.actor, "", "-1 hour", true)
	insertGeneric(f.tenant, f.actor, "", "+1 hour", false)
	insertGeneric(f.tenant, f.actor, "", nil, false)
	insertGeneric(f.tenant, f.actor, "another-tenant/incorrect-prefix", "-1 hour", false)
	nonFinite, _ := insertGeneric(f.tenant, f.actor, "", "-1 hour", false)
	exec(`UPDATE file_asset SET retention_until='-infinity' WHERE id=$1::uuid`, nonFinite)
	insertAsset("", f.tenant, f.actor, "answer_page", f.exam, f.submission, f.submission, "", "-1 hour", false)
	insertAsset("", f.tenant, f.actor, "score_release_anonymous_page", f.exam, "", uuid.NewString(), "", "-1 hour", false)
	pending, _ := insertGeneric(f.tenant, f.actor, "", "-1 hour", false)
	exec(`UPDATE file_asset SET lifecycle_status='pending_upload' WHERE id=$1::uuid`, pending)

	otherTenant, otherActor := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO tenant(id,tenant_id,name,code,status) VALUES($1::uuid,$1::uuid,'留存检查合成租户',$1::text,'active')`, otherTenant)
	exec(`INSERT INTO app_user(id,tenant_id,username,display_name,password_hash,status)
VALUES($1::uuid,$2::uuid,'retention-fixture','合成操作员','fixture','active')`, otherActor, otherTenant)
	insertGeneric(otherTenant, otherActor, "", "-1 hour", false)
	_, sharedKey := insertGeneric(f.tenant, f.actor, "", "-1 hour", false)
	insertGeneric(otherTenant, otherActor, sharedKey, "-1 hour", true)
	scopedConfig := config.Copy()
	scopedConfig.RuntimeParams["edugrade.tenant_id"] = f.tenant
	scopedDB := stdlib.OpenDB(*scopedConfig)
	defer scopedDB.Close()
	if _, err := files.NewPostgresStore(scopedDB).ReportExpiredRetention(ctx, f.tenant, "", 20); err == nil {
		t.Fatal("retention report accepted a scope that hides cross-tenant aliases")
	}

	capture, batch := newCapture(newExam())
	gradedCapture, _ := newCapture(f.exam)
	assertRetentionReportIDs(t, store, ctx, f.tenant, generic, capture, gradedCapture)
	// 即使原件没有外键引用且考试还没有发布版本，正式题分仍需要原件供核验。
	question, segment := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES($1::uuid,$2::uuid,$3::uuid,'1','short_answer',10,1,'active')`, question, f.tenant, f.exam)
	exec(`INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5::uuid,'1','{"x":0,"y":0,"width":1,"height":1}','configured_answer_area','accepted')`,
		segment, f.tenant, f.submission, f.page.pageID, question)
	exec(`INSERT INTO final_grade(tenant_id,exam_id,question_id,question_no,answer_segment_id,submission_id,
  anonymous_code,score,max_score,source,status,created_by)
VALUES($1::uuid,$2::uuid,$3::uuid,'1',$4::uuid,$5::uuid,'001',8,10,'single_review','confirmed',$6::uuid)`,
		f.tenant, f.exam, question, segment, f.submission, f.actor)
	for _, status := range []string{"draft", "published", "discarded"} {
		exam := newExam()
		id, _ := newCapture(exam)
		exec(`INSERT INTO score_release(tenant_id,exam_id,version,source,reason,idempotency_key,status,created_by,published_at,published_by)
VALUES($1::uuid,$2::uuid,1,'initial','合成发布','retention-fixture',$3,$4::uuid,
  CASE WHEN $3='published' THEN now() END,CASE WHEN $3='published' THEN $4::uuid END)`, f.tenant, exam, status, f.actor)
		if status == "discarded" {
			// 作废草稿没有发布事实，这个无引用的原件仍符合本次报告条件。
			assertRetentionReportIDs(t, store, ctx, f.tenant, generic, capture, id)
			exec(`UPDATE file_asset SET legal_hold=true WHERE id=$1::uuid`, id)
		}
	}
	assertRetentionReportIDs(t, store, ctx, f.tenant, generic, capture)

	page, err := store.ReportExpiredRetention(ctx, f.tenant, "", 1)
	if err != nil || len(page.Candidates) != 1 || page.NextAfterID != generic || page.Candidates[0].AssetID != generic {
		t.Fatalf("first page: %+v, err=%v", page, err)
	}
	next, err := store.ReportExpiredRetention(ctx, f.tenant, page.NextAfterID, 1)
	if err != nil || len(next.Candidates) != 1 || next.NextAfterID != "" || next.Candidates[0].AssetID != capture {
		t.Fatalf("last page: %+v, err=%v", next, err)
	}

	writer, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(ctx, `INSERT INTO capture_file(tenant_id,capture_batch_id,file_asset_id,original_name,
  content_type,sha256,byte_size,idempotency_key,uploaded_by)
SELECT tenant_id,$1::uuid,id,original_name,content_type,hash_sha256,size_bytes,'new-evidence',uploaded_by
FROM file_asset WHERE id=$2::uuid`, batch, capture); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, `UPDATE file_asset SET legal_hold=true WHERE id=$1::uuid`, generic); err != nil {
		t.Fatal(err)
	}
	// 首次报告只能看到已提交事实。关联和 hold 提交后再查询，两份资产都必须从候选中消失。
	assertRetentionReportIDs(t, store, ctx, f.tenant, generic, capture)
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	// 续页重新读取已提交事实。前一页的游标仍可用，但原本排在后面的资产已受保护。
	next, err = store.ReportExpiredRetention(ctx, f.tenant, page.NextAfterID, 1)
	if err != nil || len(next.Candidates) != 0 || next.NextAfterID != "" {
		t.Fatalf("after concurrent protection: %+v, err=%v", next, err)
	}
	assertRetentionReportIDs(t, store, ctx, f.tenant)
}

func assertRetentionReportIDs(t *testing.T, store *files.PostgresStore, ctx context.Context, tenant string, want ...string) {
	t.Helper()
	page, err := store.ReportExpiredRetention(ctx, tenant, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(page.Candidates))
	for _, candidate := range page.Candidates {
		ids = append(ids, candidate.AssetID)
	}
	slices.Sort(want)
	if !slices.Equal(ids, want) || page.NextAfterID != "" {
		t.Fatalf("candidates = %v (next=%q), want %v", ids, page.NextAfterID, want)
	}
}
