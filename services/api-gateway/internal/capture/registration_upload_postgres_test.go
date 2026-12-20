package capture

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/segment"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPostgresRegistrationUploadIntentsCommitWithResult(t *testing.T) {
	f := newCaptureRegistrationFixture(t)
	// 事务只持有一个连接。物化时若绕开该事务读取文件资产，结果会在超时内失败。
	f.db.SetMaxOpenConns(1)
	for _, table := range []string{"exam", "registration_upload_intent"} {
		f.exec(t, "CREATE TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)")
	}
	school, child, missingChild := uuid.NewString(), uuid.NewString(), uuid.NewString()
	f.exec(t, `INSERT INTO exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
VALUES($1,$2,$3,'Synthetic direct registration','math','mock',100,'collecting','human_review_required','manual',$4)`, f.exam, f.tenant, school, f.actor)
	f.exec(t, `UPDATE file_asset SET lifecycle_status='active',school_id=$2 WHERE id=$1`, f.source, school)
	for index, id := range []string{child, missingChild} {
		f.exec(t, `INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
VALUES($1,$2,$3,$4::int::text,'short_answer',5,$4,'active')`, id, f.tenant, f.exam, index+2)
	}
	const groupID = "shared: frozen group"
	ordinaryBox := map[string]any{"x": .10, "y": .10, "width": .20, "height": .20}
	childBox := map[string]any{"x": .20, "y": .50, "width": .20, "height": .20}
	groupBox := map[string]any{"x": .10, "y": .40, "width": .80, "height": .50}
	regions := []map[string]any{
		{"question_id": f.question, "x": .10, "y": .10, "width": .20, "height": .20},
		{"question_id": child, "x": .20, "y": .50, "width": .20, "height": .20},
	}
	groupQuestions := []string{child, missingChild}
	layout := captureWorkflowBody(t, map[string]any{"pages": []map[string]any{{"page_no": 1, "width": 420, "height": 600,
		"question_regions": regions, "grading_groups": []map[string]any{{"group_id": groupID, "question_ids": groupQuestions, "bbox": groupBox}}}}})
	f.exec(t, `UPDATE answer_sheet_template SET layout=$2::jsonb WHERE id=$1`, f.template, layout)
	// 人工确认了实体页号，正常入队便冻结该页题框和组成员，无需模板识别任务。
	f.exec(t, `UPDATE capture_page SET manual_override='{"page_no":1}' WHERE id=$1`, f.page)
	store := NewPostgresStore(f.db)
	runs, err := store.QueueSubmissionPages(f.ctx, f.tenant, f.submission, f.actor)
	if err != nil || len(runs) != 1 {
		t.Fatalf("queue frozen registration: %d runs, %v", len(runs), err)
	}
	run := runs[0]
	claim := func(instance string) RegistrationUploadLease {
		t.Helper()
		tasks, err := f.runtime.Claim(f.ctx, f.tenant, workerruntime.ClaimInput{QueueName: "page-processing", WorkerService: "page-processing",
			WorkerInstanceID: instance, Limit: 1, LeaseSeconds: 300})
		if err != nil || len(tasks) != 1 || tasks[0].ID != run.RuntimeTaskID {
			t.Fatalf("claim registration: %d tasks, %v", len(tasks), err)
		}
		task := tasks[0]
		return RegistrationUploadLease{TenantID: f.tenant, RunID: run.ID, TaskID: task.ID, Token: task.LeaseToken,
			InstanceID: instance, AttemptNo: task.AttemptCount}
	}
	const bucket = "synthetic-registration"
	pageInput := RegistrationUploadInput{Bucket: bucket, SlotKind: "registered_page", SlotKey: "page", SHA256: strings.Repeat("c", 64), SizeBytes: 101}
	prepare := func(lease RegistrationUploadLease, input RegistrationUploadInput) DecodeUploadIntent {
		t.Helper()
		intent, err := store.PrepareRegistrationUpload(f.ctx, lease, input)
		if err != nil || intent.Asset.ID == "" || intent.Asset.OwnerID != run.ID || intent.Asset.SubmissionID != f.submission ||
			intent.Asset.SchoolID != school || intent.Asset.ExamID != f.exam {
			t.Fatalf("prepare %s/%s: %+v, %v", input.SlotKind, input.SlotKey, intent, err)
		}
		return intent
	}
	first := claim("registration-first")
	obsolete := prepare(first, pageInput)
	wrong := first
	wrong.InstanceID = "registration-other"
	if _, err := store.ReadRegistrationUpload(f.ctx, wrong, obsolete.Asset.ID); !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("different instance read first intent: %v", err)
	}
	f.exec(t, `UPDATE agent_worker_task SET lease_expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, first.TaskID)
	current := claim("registration-current")
	if current.AttemptNo != 2 || current.Token == first.Token {
		t.Fatal("registration lease was not renewed under a new attempt")
	}
	if _, err := store.VerifyRegistrationUpload(f.ctx, first, obsolete.Asset.ID); !errors.Is(err, workerruntime.ErrLeaseMismatch) {
		t.Fatalf("expired lease verified previous object: %v", err)
	}
	if _, err := store.VerifyRegistrationUpload(f.ctx, current, obsolete.Asset.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("new lease verified previous attempt's object: %v", err)
	}
	wrong = current
	wrong.RunID = uuid.NewString()
	if _, err := store.PrepareRegistrationUpload(f.ctx, wrong, pageInput); !errors.Is(err, ErrNotFound) {
		t.Fatalf("registration lease prepared a different run: %v", err)
	}
	for _, denied := range []RegistrationUploadInput{
		{Bucket: bucket, SlotKind: "question_crop", SlotKey: missingChild, SHA256: pageInput.SHA256, SizeBytes: 101},
		{Bucket: bucket, SlotKind: "question_crop", SlotKey: uuid.NewString(), SHA256: pageInput.SHA256, SizeBytes: 101},
		{Bucket: bucket, SlotKind: "grading_group_crop", SlotKey: "unfrozen group", SHA256: pageInput.SHA256, SizeBytes: 101},
	} {
		if _, err := store.PrepareRegistrationUpload(f.ctx, current, denied); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("prepared non-layout slot %s/%s: %v", denied.SlotKind, denied.SlotKey, err)
		}
	}
	page := prepare(current, pageInput)
	f.exec(t, `UPDATE file_asset SET hash_sha256=$2 WHERE id=$1`, f.source, strings.Repeat("0", 64))
	if _, err := store.VerifyRegistrationUpload(f.ctx, current, page.Asset.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("changed normalized source verified a pending object: %v", err)
	}
	f.exec(t, `UPDATE file_asset SET hash_sha256=$2 WHERE id=$1`, f.source, f.sourceHash)
	f.exec(t, `UPDATE page_registration_run SET template_content_hash=$2 WHERE id=$1`, run.ID, strings.Repeat("1", 64))
	if _, err := store.ReadRegistrationUpload(f.ctx, current, page.Asset.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed frozen template authorized upload: %v", err)
	}
	f.exec(t, `UPDATE page_registration_run SET template_content_hash=$2 WHERE id=$1`, run.ID, f.templateHash)
	verify := func(intent DecodeUploadIntent) {
		t.Helper()
		verified, err := store.VerifyRegistrationUpload(f.ctx, current, intent.Asset.ID)
		if err != nil || !verified.Verified || verified.Asset.ID != intent.Asset.ID {
			t.Fatalf("verify %s: %+v, %v", intent.Asset.ID, verified, err)
		}
	}
	verify(page)
	f.exec(t, `UPDATE registration_upload_intent SET created_at=clock_timestamp()-interval '10 minutes',expires_at=clock_timestamp()-interval '8 minutes' WHERE id=$1`, page.Asset.ID)
	if again := prepare(current, pageInput); again.Asset.ID != page.Asset.ID || !again.Verified {
		t.Fatal("verified page was replaced after the signing window")
	}
	// 两个合法逐题槽位可以有相同内容。先证明其对象不同，交叉回调不能借去重通过。
	const cropSize = 82
	cropSHA := strings.Repeat("d", 64)
	ordinary := prepare(current, RegistrationUploadInput{Bucket: bucket, SlotKind: "question_crop", SlotKey: f.question, SHA256: cropSHA, SizeBytes: cropSize})
	individual := prepare(current, RegistrationUploadInput{Bucket: bucket, SlotKind: "question_crop", SlotKey: child, SHA256: cropSHA, SizeBytes: cropSize})
	group := prepare(current, RegistrationUploadInput{Bucket: bucket, SlotKind: "grading_group_crop", SlotKey: groupID, SHA256: strings.Repeat("e", 64), SizeBytes: 145})
	keys := map[string]bool{}
	for _, intent := range []DecodeUploadIntent{page, ordinary, individual, group} {
		if intent.Asset.StorageKey == "" || keys[intent.Asset.StorageKey] {
			t.Fatal("registration slots shared a storage key before publication")
		}
		keys[intent.Asset.StorageKey] = true
	}
	verify(ordinary)
	verify(individual)
	verify(group)
	groupPixels := map[string]any{"x": 42, "y": 240, "width": 336, "height": 300}
	groupReceipt := map[string]any{"id": groupID, "question_ids": groupQuestions, "normalized_bbox": groupBox,
		"pixel_bbox": groupPixels, "upload_intent_id": group.Asset.ID, "sha256": group.Asset.HashSHA256}
	childBox["grading_group"] = groupReceipt
	missingBox := map[string]any{"x": .10, "y": .40, "width": .80, "height": .50, "answer_scope": "grading_group", "grading_group": groupReceipt}
	input := RegistrationResultInput{TaskID: current.TaskID, LeaseToken: current.Token, ResultVersion: "synthetic-registration-direct-v1",
		DurationMS: 15, RegisteredUploadIntentID: page.Asset.ID, RegisteredSHA256: page.Asset.HashSHA256, Confidence: .74, Method: "fixture",
		SourceToTemplate: []any{}, TemplateToSource: []any{}, GuardReport: map[string]any{"alignment": "review"}, Segments: []SegmentCropInput{
			{QuestionID: f.question, UploadIntentID: ordinary.Asset.ID, SHA256: cropSHA, NormalizedBBox: ordinaryBox,
				PixelBBox: map[string]any{"x": 42, "y": 60, "width": 84, "height": 120}},
			{QuestionID: child, UploadIntentID: individual.Asset.ID, SHA256: cropSHA, NormalizedBBox: childBox,
				PixelBBox: map[string]any{"x": 84, "y": 300, "width": 84, "height": 120}},
			{QuestionID: missingChild, UploadIntentID: group.Asset.ID, SHA256: group.Asset.HashSHA256, NormalizedBBox: missingBox, PixelBBox: groupPixels},
		}}
	submit := func(result RegistrationResultInput) (RegistrationRun, bool, error) {
		ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
		defer cancel()
		return store.SubmitRegistrationResultCommand(ctx, f.tenant, run.ID, result, f.runtime)
	}
	assertFacts := func(want [5]int) {
		t.Helper()
		var observed [5]int
		err := f.db.QueryRowContext(f.ctx, `SELECT
 (SELECT count(*) FROM file_asset WHERE tenant_id=$1 AND owner_id=$2 AND lifecycle_status='active'),
 (SELECT count(*) FROM answer_segment WHERE tenant_id=$1 AND registration_run_id=$2 AND deleted_at IS NULL),
 (SELECT count(*) FROM registration_upload_intent WHERE tenant_id=$1 AND task_id=$3 AND status='verified'),
 (SELECT count(*) FROM registration_upload_intent WHERE tenant_id=$1 AND task_id=$3 AND status='committed'),
 (SELECT count(*) FROM agent_worker_task WHERE tenant_id=$1 AND id=$3 AND status='succeeded')`, f.tenant, run.ID, current.TaskID).
			Scan(&observed[0], &observed[1], &observed[2], &observed[3], &observed[4])
		if err != nil || observed != want {
			t.Fatalf("assets, segments, verified, committed, succeeded = %v want %v: %v", observed, want, err)
		}
	}
	assertFacts([5]int{0, 0, 4, 0, 0})
	crossed := input
	crossed.Segments = slices.Clone(input.Segments)
	crossed.Segments[0].UploadIntentID, crossed.Segments[1].UploadIntentID = individual.Asset.ID, ordinary.Asset.ID
	if _, applied, err := submit(crossed); applied || !errors.Is(err, ErrConflict) {
		t.Fatalf("crossed IDs with identical SHA-256 were not rejected: applied=%v err=%v", applied, err)
	}
	legacy := input
	legacy.RegisteredFileAssetID, legacy.RegisteredUploadIntentID, legacy.Segments = f.source, "", nil
	if _, applied, err := submit(legacy); applied || !errors.Is(err, ErrConflict) {
		t.Fatalf("registration changed upload mode mid-attempt: applied=%v err=%v", applied, err)
	}
	// 任务尝试到终态时，资产、切图和业务状态已经写入当前事务。此处报错证明它们能一起回滚。
	f.exec(t, `CREATE FUNCTION fail_direct_registration_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NOT EXISTS (SELECT 1 FROM page_registration_run WHERE runtime_task_id=NEW.task_id AND processing_status='completed')
    OR (SELECT count(*) FROM registration_upload_intent WHERE task_id=NEW.task_id AND status='committed') <> 4 THEN
  RAISE EXCEPTION 'registration fixture did not reach materialization';
 END IF;
 RAISE EXCEPTION 'synthetic late registration receipt failure';
END $$`)
	f.exec(t, `CREATE TRIGGER fail_direct_registration_receipt BEFORE UPDATE ON agent_worker_task_attempt
FOR EACH ROW WHEN (NEW.status='succeeded') EXECUTE FUNCTION fail_direct_registration_receipt()`)
	var pgErr *pgconn.PgError
	if _, applied, err := submit(input); applied || !errors.As(err, &pgErr) || pgErr.Message != "synthetic late registration receipt failure" {
		t.Fatalf("did not reach late receipt failure: applied=%v err=%v", applied, err)
	}
	assertFacts([5]int{0, 0, 4, 0, 0})
	rolledBack, err := store.GetRegistrationRun(f.ctx, f.tenant, run.ID)
	if err != nil || rolledBack.ProcessingStatus != "processing" || rolledBack.RegisteredFileAssetID != "" {
		t.Fatalf("failed receipt left registration state: %+v %v", rolledBack, err)
	}
	f.exec(t, `DROP TRIGGER fail_direct_registration_receipt ON agent_worker_task_attempt`)
	completed, applied, err := submit(input)
	if err != nil || !applied || completed.ProcessingStatus != "completed" || completed.MatchStatus != "needs_review" || completed.RegisteredFileAssetID != page.Asset.ID {
		t.Fatalf("complete direct registration: %+v %v %v", completed, applied, err)
	}
	assertFacts([5]int{3, 3, 0, 4, 1})
	assertRegistrationUploadSegments(t, f, run.ID, groupID, f.question, child, missingChild, group.Asset.ID)
	before, err := f.runtime.Get(f.ctx, f.tenant, current.TaskID)
	if err != nil || before.Status != workerruntime.StatusSucceeded || before.ResultPayloadHash == "" {
		t.Fatalf("registration receipt was not persisted: %v", err)
	}
	var originalRef string
	if err := f.db.QueryRowContext(f.ctx, `SELECT result->'registration'->'segments'->1->'normalized_bbox'->'grading_group'->>'upload_intent_id'
FROM agent_worker_task WHERE id=$1`, current.TaskID).Scan(&originalRef); err != nil || originalRef != group.Asset.ID {
		t.Fatalf("receipt replaced the original shared intent: %q %v", originalRef, err)
	}
	// 重放不依赖当前来源资产，且仍拒绝等摘要但不同原始意图的回执。
	f.exec(t, `UPDATE file_asset SET hash_sha256=$2 WHERE id=$1`, f.source, strings.Repeat("0", 64))
	if replayed, replayApplied, err := submit(input); err != nil || replayApplied || replayed.RegisteredFileAssetID != completed.RegisteredFileAssetID {
		t.Fatalf("same registration result replay: %+v %v %v", replayed, replayApplied, err)
	}
	if _, applied, err := submit(crossed); applied || !errors.Is(err, workerruntime.ErrConflict) {
		t.Fatalf("changed registration result replayed a receipt: applied=%v err=%v", applied, err)
	}
	assertFacts([5]int{3, 3, 0, 4, 1})
	after, err := f.runtime.Get(f.ctx, f.tenant, current.TaskID)
	if err != nil || after.Revision != before.Revision || after.ResultPayloadHash != before.ResultPayloadHash {
		t.Fatalf("replay modified the completed task receipt: %v", err)
	}
	t.Log("registration direct upload proof passed: four independent intents, three answer links, shared group geometry, atomic rollback and exact receipt replay")
}

func assertRegistrationUploadSegments(t *testing.T, f captureRegistrationFixture, runID, groupID, ordinary, child, missingChild, groupAsset string) {
	t.Helper()
	assets := map[string]string{}
	for _, question := range []string{ordinary, child, missingChild} {
		var assetID string
		var raw []byte
		err := f.db.QueryRowContext(f.ctx, `SELECT crop_file_asset_id::text,normalized_bbox FROM answer_segment
WHERE tenant_id=$1 AND registration_run_id=$2 AND question_id=$3 AND deleted_at IS NULL`, f.tenant, runID, question).Scan(&assetID, &raw)
		if err != nil {
			t.Fatal(err)
		}
		var bbox map[string]any
		if err := json.Unmarshal(raw, &bbox); err != nil {
			t.Fatal(err)
		}
		assets[question] = assetID
		group, err := segment.ParseGradingGroupCrop(bbox, question)
		if question == ordinary {
			if err != nil || group != nil {
				t.Fatalf("unrelated question gained a shared asset: %+v %v", group, err)
			}
			continue
		}
		storedGroup, _ := bbox["grading_group"].(map[string]any)
		if err != nil || group == nil || group.ID != groupID || group.FileAssetID != groupAsset || storedGroup["upload_intent_id"] != nil ||
			!slices.Equal(group.QuestionIDs, []string{child, missingChild}) {
			t.Fatalf("stored group is not compatible with review for %s: %+v %v", question, group, err)
		}
		wantScope := "question"
		if question == missingChild {
			wantScope = "grading_group"
		}
		if segment.AnswerScope(bbox) != wantScope {
			t.Fatalf("question %s has incorrect answer scope", question)
		}
	}
	if assets[ordinary] == "" || assets[ordinary] != assets[child] || assets[child] == groupAsset || assets[missingChild] != groupAsset {
		t.Fatalf("deduplicated child and shared-crop assets are not linked as expected: %+v", assets)
	}
}
