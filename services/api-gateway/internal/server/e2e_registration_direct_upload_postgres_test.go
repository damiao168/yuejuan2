package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/capture"
	"edugrade-enterprise/services/api-gateway/internal/files"
	"edugrade-enterprise/services/api-gateway/internal/segment"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const registrationDirectGroupID = "shared-crop-2-3"

type registrationDirectFixture struct {
	tenant, admin, school, exam, template, templateHash string
	ordinary, child, missing                            string
}

func TestRegistrationDirectUploadWithPostgresAndMinIO(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" || os.Getenv("EDUGRADE_TEST_MINIO_TLS_ENDPOINT") == "" {
		t.Skip("isolated PostgreSQL and private TLS MinIO fixtures are required")
	}
	database := e2eOpenPostgresTestDB(t, dsn)
	e2eApplyPostgresMigrations(t, database)
	var schema string
	if err := database.QueryRowContext(t.Context(), `SELECT max(name) FROM edugrade_e2e_applied_migration`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	t.Logf("registration receipt fixture migration: %s", schema)
	e2eActivatePostgresDemoUsers(t, database, []string{"tenant_admin"})
	objects, bucket := e2ePrivateExportObjectStorage(t)
	// 任务跨租户领取后，上传票据、回执和读回都必须在受 RLS 限制的路由上完成。
	router := e2ePostgresRLSRouterWithFiles(panelRoleRLSPostgresDB(t, database, dsn), maintenanceRLSFixturePool(t, database, dsn), objects, e2ePostgresFileConfig(bucket))
	admin := e2eLoginWithTenant(t, router, "demo", "tenant_admin", e2ePassword)
	fixture := e2eCreateRegistrationDirectFixture(t, database, router, admin)
	sourcePNG := e2eRegistrationPNG(t, 100, 100, 10)
	submissionID, pageID, sourceID := e2eSeedRegistrationDirectSource(t, database, objects, bucket, fixture, sourcePNG)

	worker := auth.LocalWorkerInput{Username: "registration_direct_worker", Password: "SyntheticRegistration321!", RoleCode: auth.RolePageProcessingWorker}
	if err := auth.NewPostgresStore(database).ProvisionLocalWorkers(t.Context(), []auth.LocalWorkerInput{worker}); err != nil {
		t.Fatal(err)
	}
	login := story056JSON(t, map[string]string{"tenant_code": "platform", "username": worker.Username, "password": worker.Password, "client_type": "service"})
	workerToken := e2eString(t, e2ePostJSON(t, router, http.MethodPost, "/api/v1/auth/token", "", login, http.StatusOK), "access_token")
	runID, taskID, lease, headers := e2eClaimRegistrationDirectTask(t, router, fixture, admin, workerToken, submissionID, pageID)
	source := e2eExpectStatus(t, router, http.MethodGet, "/api/v1/files/"+sourceID+"/download", workerToken, "", http.StatusOK, headers)
	if !bytes.Equal(source.Body.Bytes(), sourcePNG) {
		t.Fatal("registration worker did not receive the exact normalized source image")
	}

	path := "/api/v1/internal/page-registration-runs/" + runID
	intentPath := path + "/upload-intents"
	commitBody := story056JSON(t, map[string]string{"lease_token": lease})
	objectClient := privateWorkerPutClient(t)
	type output struct {
		kind, key, id, digest string
		png                   []byte
	}
	outputs := []output{
		{kind: "registered_page", key: "page", png: e2eRegistrationPNG(t, 100, 100, 20)},
		{kind: "question_crop", key: fixture.ordinary, png: e2eRegistrationPNG(t, 20, 20, 30)},
		{kind: "question_crop", key: fixture.child, png: e2eRegistrationPNG(t, 20, 20, 40)},
		{kind: "grading_group_crop", key: registrationDirectGroupID, png: e2eRegistrationPNG(t, 80, 50, 50)},
	}
	prepareBody := func(kind, key string, png []byte) string {
		return story056JSON(t, map[string]any{"lease_token": lease, "slot_kind": kind, "slot_key": key,
			"content_type": "image/png", "byte_size": len(png), "sha256": fmt.Sprintf("%x", sha256.Sum256(png))})
	}
	// 缺子框成员只能引用组切图。在真实路由上发起逐题签发必须被拒绝。
	e2eRegistrationUploadJSON(t, router, intentPath, workerToken, prepareBody("question_crop", fixture.missing, outputs[2].png), http.StatusBadRequest, headers)
	ids := map[string]bool{}
	for index := range outputs {
		out := &outputs[index]
		body := prepareBody(out.kind, out.key, out.png)
		out.digest = fmt.Sprintf("%x", sha256.Sum256(out.png))
		signed := e2eRegistrationUploadJSON(t, router, intentPath, workerToken, body, http.StatusCreated, headers)
		out.id, _ = signed["intent_id"].(string)
		if out.id == "" || ids[out.id] || signed["verified"] != false || signed["expected_sha256"] != out.digest || signed["upload_method"] != http.MethodPut {
			t.Fatalf("slot %s/%s did not receive a new scoped PUT intent", out.kind, out.key)
		}
		ids[out.id] = true
		commitPath := intentPath + "/" + out.id + "/commit"
		if index == 0 {
			refused := e2eRegistrationUploadJSON(t, router, commitPath, workerToken, commitBody, http.StatusConflict, headers)
			if refused["error"].(map[string]any)["code"] != "worker_upload_object_unverified" {
				t.Fatal("registration commit did not reject the missing object at verification")
			}
		}
		e2ePutCaptureDirectImage(t, objectClient, signed, out.png)
		for range 2 {
			verified := e2eRegistrationUploadJSON(t, router, commitPath, workerToken, commitBody, http.StatusOK, headers)
			if verified["intent_id"] != out.id || verified["expected_sha256"] != out.digest || verified["verified"] != true || verified["upload_url"] != nil {
				t.Fatalf("slot %s/%s received a different commit receipt", out.kind, out.key)
			}
		}
		assetPath := "/api/v1/files/" + out.id
		e2eExpectStatus(t, router, http.MethodGet, assetPath, admin, "", http.StatusNotFound)
		e2eExpectStatus(t, router, http.MethodGet, assetPath+"/download", admin, "", http.StatusNotFound)
	}
	page, ordinary, child, group := outputs[0], outputs[1], outputs[2], outputs[3]
	sharedBox := map[string]any{"x": .10, "y": .40, "width": .80, "height": .50}
	sharedPixels := map[string]any{"x": 10, "y": 40, "width": 80, "height": 50}
	shared := map[string]any{"id": registrationDirectGroupID, "question_ids": []string{fixture.child, fixture.missing},
		"normalized_bbox": sharedBox, "pixel_bbox": sharedPixels, "upload_intent_id": group.id, "sha256": group.digest}
	result := capture.RegistrationResultInput{TaskID: taskID, LeaseToken: lease, ResultVersion: "registration-direct-tls-v1",
		RegisteredUploadIntentID: page.id, RegisteredSHA256: page.digest, Confidence: .99, Method: "fixture",
		SourceToTemplate: []any{}, TemplateToSource: []any{}, GuardReport: map[string]any{"alignment": "synthetic"},
		Segments: []capture.SegmentCropInput{
			{QuestionID: fixture.ordinary, UploadIntentID: ordinary.id, SHA256: ordinary.digest,
				NormalizedBBox: map[string]any{"x": .10, "y": .10, "width": .20, "height": .20}, PixelBBox: map[string]any{"x": 10, "y": 10, "width": 20, "height": 20}},
			{QuestionID: fixture.child, UploadIntentID: child.id, SHA256: child.digest,
				NormalizedBBox: map[string]any{"x": .20, "y": .50, "width": .20, "height": .20, "grading_group": shared}, PixelBBox: map[string]any{"x": 20, "y": 50, "width": 20, "height": 20}},
			{QuestionID: fixture.missing, UploadIntentID: group.id, SHA256: group.digest,
				NormalizedBBox: map[string]any{"x": .10, "y": .40, "width": .80, "height": .50, "grading_group": shared, "answer_scope": "grading_group"}, PixelBBox: sharedPixels},
		}}
	resultBody := story056JSON(t, result)
	t.Run("object_key_contention_rolls_back_without_revoking_lease", func(t *testing.T) {
		e2eCheckRegistrationObjectContention(t, database, router, fixture, runID, taskID, lease, page.id, path, workerToken, admin, resultBody, headers)
	})
	t.Run("pending_delete_alias_blocks_publication", func(t *testing.T) {
		var alias string
		var revision int64
		err := database.QueryRowContext(t.Context(), `INSERT INTO file_asset
 (tenant_id,owner_type,owner_id,original_name,content_type,size_bytes,hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
 SELECT tenant_id,'generic',gen_random_uuid(),'synthetic-alias.png',content_type,size_bytes,sha256,storage_bucket,storage_key,'private',$3::uuid,'active'
 FROM registration_upload_intent WHERE tenant_id=$1::uuid AND id=$2::uuid
 RETURNING id::text,revision`, fixture.tenant, page.id, fixture.admin).Scan(&alias, &revision)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := database.ExecContext(context.Background(), `DELETE FROM file_asset WHERE tenant_id=$1::uuid AND id=$2::uuid`, fixture.tenant, alias); err != nil {
				t.Error(err)
			}
		})
		// 只提交正式删除流程的数据库状态，不删除测试对象。结果路由应在新快照看到已提交的待删别名。
		scope := auth.AccessScope{TenantID: fixture.tenant, ActorID: fixture.admin, TenantWide: true}
		if asset, err := files.NewPostgresStore(database).BeginDelete(t.Context(), scope, alias, revision); err != nil || asset.Lifecycle != files.LifecyclePendingDelete {
			t.Fatalf("could not mark the synthetic alias pending delete: lifecycle=%q err=%v", asset.Lifecycle, err)
		}
		e2eAssertRegistrationPublicationBlocked(t, database, router, fixture, runID, taskID, lease, page.id, path, workerToken, admin, resultBody, headers)
	})
	completed := e2ePostJSON(t, router, http.MethodPost, path+"/result", workerToken, resultBody, http.StatusOK, headers)
	completedRun := completed["run"].(map[string]any)
	if completedRun["processing_status"] != "completed" || completedRun["registered_file_asset_id"] != page.id {
		t.Fatalf("registration did not publish the verified page: %+v", completedRun)
	}
	// 已完成的原租约仍可确认同一结果，不能再次修改答卷、产物或审计记录。
	if replay := e2ePostJSON(t, router, http.MethodPost, path+"/result", workerToken, resultBody, http.StatusOK, headers); !reflect.DeepEqual(completed, replay) {
		t.Fatal("identical registration callback replay changed the result")
	}
	for _, out := range outputs {
		download := e2eExpectStatus(t, router, http.MethodGet, "/api/v1/files/"+out.id+"/download", admin, "", http.StatusOK)
		if !bytes.Equal(download.Body.Bytes(), out.png) {
			t.Fatalf("published slot %s/%s returned the wrong PNG", out.kind, out.key)
		}
	}
	e2eAssertRegistrationDirectAssets(t, database, fixture, runID, ordinary.id, child.id, group.id)
	var intents, assets, crops, audits int
	err := database.QueryRowContext(t.Context(), `SELECT
 (SELECT count(*) FROM registration_upload_intent WHERE tenant_id=$1 AND registration_run_id=$2 AND status='committed'),
 (SELECT count(*) FROM file_asset WHERE tenant_id=$1 AND owner_id=$2 AND lifecycle_status='active'),
 (SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND registration_run_id=$2 AND deleted_at IS NULL),
 (SELECT count(*) FROM audit_log WHERE tenant_id=$1 AND action='page.registration_completed' AND target_id=$2)`, fixture.tenant, runID).
		Scan(&intents, &assets, &crops, &audits)
	if err != nil || intents != 4 || assets != 4 || crops != 3 || audits != 1 {
		t.Fatalf("registration has %d committed intents, %d assets, %d crops, %d audits: %v", intents, assets, crops, audits, err)
	}
	t.Log("four private registration PNGs published only with result; three independent answer links and one shared crop survived replay")
	t.Run("cleanup_expired_lease_and_late_put", func(t *testing.T) {
		e2eCheckRegistrationDirectCleanup(t, database, dsn, router, objects, bucket, fixture, admin, workerToken, ordinary.id, ordinary.png)
	})
}

func e2eCheckRegistrationObjectContention(t *testing.T, database *sql.DB, router http.Handler, fixture registrationDirectFixture,
	runID, taskID, lease, intentID, path, workerToken, admin, resultBody string, headers map[string]string) {
	t.Helper()
	tx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// 持有实际对象键，模拟删除端先进入临界区。这里无对象删除，也不改变资产、租约或意图状态。
	var acquired bool
	err = tx.QueryRowContext(t.Context(), `SELECT pg_try_advisory_xact_lock(hashtextextended(storage_bucket||':'||storage_key,81701))
FROM registration_upload_intent WHERE tenant_id=$1::uuid AND id=$2::uuid`, fixture.tenant, intentID).Scan(&acquired)
	if err != nil || !acquired {
		t.Fatalf("could not acquire fixture object key: %t %v", acquired, err)
	}
	e2eAssertRegistrationPublicationBlocked(t, database, router, fixture, runID, taskID, lease, intentID, path, workerToken, admin, resultBody, headers)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	// 外层测试用同一份请求和租约继续提交，并核对正式下载及重放。
}

func e2eAssertRegistrationPublicationBlocked(t *testing.T, database *sql.DB, router http.Handler, fixture registrationDirectFixture,
	runID, taskID, lease, intentID, path, workerToken, admin, resultBody string, headers map[string]string) {
	t.Helper()
	bounded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		router.ServeHTTP(w, r.WithContext(ctx))
	})
	refused := e2eExpectStatus(t, bounded, http.MethodPost, path+"/result", workerToken, resultBody, http.StatusServiceUnavailable, headers)
	if refused.Header().Get("X-EduGrade-Error-Code") != "registration_upload_object_unavailable" {
		t.Fatalf("expected object publication to be deferred with the lease preserved, got %s", refused.Body)
	}
	var verified, assets, crops, audits int
	var leaseStillCurrent bool
	err := database.QueryRowContext(t.Context(), `SELECT
  (SELECT count(*) FROM registration_upload_intent WHERE tenant_id=$1 AND registration_run_id=$2 AND status='verified' AND file_asset_id IS NULL),
  (SELECT count(*) FROM file_asset WHERE tenant_id=$1 AND owner_id=$2),
  (SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND registration_run_id=$2),
  (SELECT count(*) FROM audit_log WHERE tenant_id=$1 AND action='page.registration_completed' AND target_id=$2),
  EXISTS (SELECT 1 FROM agent_worker_task WHERE tenant_id=$1 AND id=$3 AND lease_token=$4 AND status IN ('leased','running'))`,
		fixture.tenant, runID, taskID, lease).Scan(&verified, &assets, &crops, &audits, &leaseStillCurrent)
	if err != nil || verified != 4 || assets != 0 || crops != 0 || audits != 0 || !leaseStillCurrent {
		t.Fatalf("contended transaction left inconsistent state: verified=%d assets=%d crops=%d audits=%d current_lease=%t err=%v",
			verified, assets, crops, audits, leaseStillCurrent, err)
	}
	e2eExpectStatus(t, router, http.MethodGet, "/api/v1/files/"+intentID+"/download", admin, "", http.StatusNotFound)
	t.Log("503 left four verified intents and the current lease intact, with no asset, segment or completion audit")
}

func e2eClaimRegistrationDirectTask(t *testing.T, router http.Handler, fixture registrationDirectFixture, admin, workerToken, submissionID, pageID string) (runID, taskID, lease string, headers map[string]string) {
	t.Helper()
	queued := e2ePostJSON(t, router, http.MethodPost, "/api/v1/submissions/"+submissionID+"/process-pages", admin, `{}`, http.StatusAccepted)["runs"].([]any)
	if len(queued) != 1 {
		t.Fatalf("queued registration runs = %d, want 1", len(queued))
	}
	run := queued[0].(map[string]any)
	if run["capture_page_id"] != pageID || run["template_id"] != fixture.template || run["template_content_hash"] != fixture.templateHash {
		t.Fatal("registration task did not freeze the group's locked template and source page")
	}
	runID = e2eString(t, run, "id")
	const instance = "registration-direct-instance"
	claim := story056JSON(t, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing",
		WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300})
	tasks := e2ePostJSON(t, router, http.MethodPost, "/api/v1/internal/worker/tasks/claim", workerToken, claim, http.StatusOK)["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["source_id"] != runID || tasks[0].(map[string]any)["task_type"] != "page_registration" {
		t.Fatal("page-processing worker did not claim the registration task")
	}
	task := tasks[0].(map[string]any)
	taskID, lease = e2eString(t, task, "id"), e2eString(t, task, "lease_token")
	headers = map[string]string{workerruntime.TaskIDHeader: taskID, workerruntime.TaskLeaseHeader: lease,
		workerruntime.WorkerServiceHeader: "page-processing", workerruntime.WorkerInstanceIDHeader: instance}
	return runID, taskID, lease, headers
}

func e2eCreateRegistrationDirectFixture(t *testing.T, database *sql.DB, router http.Handler, admin string) registrationDirectFixture {
	t.Helper()
	f := registrationDirectFixture{admin: e2eLookupUserID(t, database, "demo", "tenant_admin")}
	if err := database.QueryRowContext(t.Context(), `SELECT id::text FROM tenant WHERE code='demo'`).Scan(&f.tenant); err != nil {
		t.Fatal(err)
	}
	school := e2ePostJSON(t, router, http.MethodPost, "/api/v1/schools", admin,
		`{"name":"Synthetic Registration School","code":"synthetic-registration-e2e"}`, http.StatusCreated)["school"].(map[string]any)
	f.school = e2eString(t, school, "id")
	if err := database.QueryRowContext(t.Context(), `INSERT INTO exam(tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,'Synthetic registration exam','math','quiz',3,'draft','human_review_required','manual_after_confirmation',$3) RETURNING id::text`, f.tenant, f.school, f.admin).Scan(&f.exam); err != nil {
		t.Fatal(err)
	}
	paperFile := e2eUploadSyntheticPDF(t, router, admin, "registration-template.pdf", e2eStory056PrintSource(t, "registration-direct"))
	examPath := "/api/v1/exams/" + f.exam
	paper := e2ePostJSON(t, router, http.MethodPost, examPath+"/papers", admin, story056JSON(t, map[string]string{"file_asset_id": paperFile}), http.StatusCreated)["paper"].(map[string]any)
	paperID := e2eString(t, paper, "id")
	question := func(number, kind string, order int) string {
		t.Helper()
		return e2eCreateStory056Question(t, router, admin, story056QuestionSpec{ExamID: f.exam, PaperID: paperID,
			QuestionNo: number, QuestionType: kind, StandardAnswer: "fixture", SortOrder: order})
	}
	// 正式锁版仅允许填空题共用答题区，第三题由组区域覆盖，无独立题框。
	f.ordinary, f.child, f.missing = question("1", "short_answer", 1), question("2", "fill_blank", 2), question("3", "fill_blank", 3)
	layout := map[string]any{"pages": []map[string]any{{"page_no": 1, "width": 100, "height": 100,
		"question_regions": []map[string]any{
			{"question_id": f.ordinary, "x": .10, "y": .10, "width": .20, "height": .20},
			{"question_id": f.child, "x": .20, "y": .50, "width": .20, "height": .20},
		},
		"grading_groups": []map[string]any{{"group_id": registrationDirectGroupID, "question_ids": []string{f.child, f.missing},
			"bbox": map[string]any{"x": .10, "y": .40, "width": .80, "height": .50}}},
	}}}
	template := e2ePostJSON(t, router, http.MethodPost, examPath+"/answer-sheet-templates", admin, story056JSON(t, map[string]any{
		"exam_paper_id": paperID, "name": "Synthetic grouped registration", "page_count": 1, "layout": layout,
	}), http.StatusCreated)["template"].(map[string]any)
	f.template = e2eString(t, template, "id")
	locked := e2ePostJSON(t, router, http.MethodPost, "/api/v1/answer-sheet-templates/"+f.template+"/lock", admin,
		story056JSON(t, map[string]any{"expected_revision": template["revision"]}), http.StatusOK)["template"].(map[string]any)
	f.templateHash = e2eString(t, locked, "content_hash")
	return f
}

func e2eSeedRegistrationDirectSource(t *testing.T, database *sql.DB, objects files.ObjectStorage, bucket string, f registrationDirectFixture, source []byte) (submissionID, pageID, sourceID string) {
	t.Helper()
	ctx := t.Context()
	if err := database.QueryRowContext(ctx, `INSERT INTO submission(tenant_id,exam_id,source_type,status,expected_page_count,actual_page_count,
quality_status,collected_by,identity_status) VALUES($1,$2,'scanner_upload','pages_uploaded',1,1,'passed',$3,'matched') RETURNING id::text`,
		f.tenant, f.exam, f.admin).Scan(&submissionID); err != nil {
		t.Fatal(err)
	}
	submissionPage := uuid.NewString()
	const name = "registration-normalized-source.png"
	key := "tenant/" + f.tenant + "/files/" + submissionPage + "/" + name
	digest := fmt.Sprintf("%x", sha256.Sum256(source))
	if err := objects.Put(ctx, bucket, key, bytes.NewReader(source), int64(len(source)), "image/png"); err != nil {
		t.Fatal(err)
	}
	asset, err := files.NewPostgresStore(database).Create(ctx, files.CreateAssetInput{TenantID: f.tenant, SchoolID: f.school, ExamID: f.exam,
		SubmissionID: submissionID, OwnerType: "submission_page_normalized", OwnerID: submissionPage, OriginalName: name, ContentType: "image/png",
		SizeBytes: int64(len(source)), HashSHA256: digest, StorageBucket: bucket, StorageKey: key, Visibility: "private", UploadedBy: f.admin})
	if err != nil {
		t.Fatal(err)
	}
	// 从已完成质检的合成页开始。其来源实际写入同一个私有 MinIO 桶，配准仍由正式入队路由生成任务。
	if err := database.QueryRowContext(ctx, `WITH source_page AS (
 INSERT INTO submission_page(id,tenant_id,submission_id,file_asset_id,normalized_file_asset_id,page_no,status,quality_status)
 VALUES($1,$2,$3,$4,$4,1,'accepted','passed') RETURNING id
), batch AS (
 INSERT INTO capture_batch(tenant_id,exam_id,name,source_type,status,operator_id)
 VALUES($2,$5,'Synthetic registration batch','web_upload','processing',$6) RETURNING id
), captured_file AS (
 INSERT INTO capture_file(tenant_id,capture_batch_id,file_asset_id,original_name,content_type,sha256,byte_size,page_count,status,idempotency_key,uploaded_by)
 SELECT $2,batch.id,$4,$7,'image/png',$8,$9,1,'completed','registration-direct-source',$6 FROM batch
 RETURNING id,capture_batch_id
)
INSERT INTO capture_page(tenant_id,capture_batch_id,capture_file_id,source_index,submission_id,submission_page_id,assigned_page_no,sequence_no,decoded_file_asset_id,status,manual_override)
SELECT $2,captured_file.capture_batch_id,captured_file.id,1,$3,source_page.id,1,1,$4,'normalized','{"page_no":1}'::jsonb
FROM captured_file CROSS JOIN source_page RETURNING id::text`, submissionPage, f.tenant, submissionID, asset.ID, f.exam, f.admin,
		name, digest, len(source)).Scan(&pageID); err != nil {
		t.Fatal(err)
	}
	return submissionID, pageID, asset.ID
}

func e2eAssertRegistrationDirectAssets(t *testing.T, database *sql.DB, f registrationDirectFixture, runID, ordinaryAsset, childAsset, groupAsset string) {
	t.Helper()
	for _, expected := range []struct{ question, asset, scope string }{{f.ordinary, ordinaryAsset, "question"}, {f.child, childAsset, "question"}, {f.missing, groupAsset, "grading_group"}} {
		var raw []byte
		var assetID string
		err := database.QueryRowContext(t.Context(), `SELECT normalized_bbox,crop_file_asset_id::text FROM answer_segment
WHERE tenant_id=$1 AND registration_run_id=$2 AND question_id=$3 AND deleted_at IS NULL`, f.tenant, runID, expected.question).Scan(&raw, &assetID)
		if err != nil || assetID != expected.asset {
			t.Fatalf("question %s has the wrong materialized crop: %s %v", expected.question, assetID, err)
		}
		var bbox map[string]any
		if err := json.Unmarshal(raw, &bbox); err != nil || segment.AnswerScope(bbox) != expected.scope {
			t.Fatalf("question %s has incorrect scope: %v %v", expected.question, bbox, err)
		}
		shared, err := segment.ParseGradingGroupCrop(bbox, expected.question)
		if expected.question == f.ordinary {
			if err != nil || shared != nil {
				t.Fatalf("ordinary question inherited an unrelated crop: %+v %v", shared, err)
			}
			continue
		}
		stored, _ := bbox["grading_group"].(map[string]any)
		if err != nil || shared == nil || shared.ID != registrationDirectGroupID || shared.FileAssetID != groupAsset || stored["upload_intent_id"] != nil {
			t.Fatalf("question %s did not persist actual shared group asset: %+v %v", expected.question, shared, err)
		}
	}
}

func e2eRegistrationPNG(t *testing.T, width, height int, shade uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, width, height))
	img.SetGray(0, 0, color.Gray{Y: shade})
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
