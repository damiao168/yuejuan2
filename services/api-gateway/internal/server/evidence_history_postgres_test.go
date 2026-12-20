package server

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"edugrade-enterprise/services/api-gateway/internal/assessment"
	"edugrade-enterprise/services/api-gateway/internal/auth"
	database "edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/evidence"
	"edugrade-enterprise/services/api-gateway/internal/grading"
	"edugrade-enterprise/services/api-gateway/internal/pagination"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"edugrade-enterprise/services/api-gateway/internal/subjective"
	"github.com/google/uuid"
)

func TestPostgresEvidenceHistoryUsesFrozenGroupedMember(t *testing.T) {
	dsn := os.Getenv("EDUGRADE_E2E_DATABASE_URL")
	if dsn == "" {
		t.Skip("EDUGRADE_E2E_DATABASE_URL is required for PostgreSQL evidence history verification")
	}
	db := e2eOpenMigratedPostgresTestDB(t, dsn)
	e2eActivatePostgresDemoUsers(t, db, []string{"grader", "teacher"})
	fixture := seedBookmarkPostgresFixture(t, db)
	ctx := t.Context()

	var submission, page, asset, question string
	err := db.QueryRowContext(ctx, `SELECT s.submission_id::text,s.submission_page_id::text,p.file_asset_id::text,s.question_id::text
FROM answer_segment s JOIN submission_page p ON p.tenant_id=s.tenant_id AND p.id=s.submission_page_id WHERE s.id=$1`, fixture.segment).
		Scan(&submission, &page, &asset, &question)
	if err != nil {
		t.Fatal(err)
	}
	otherQuestion, anchor, input, snapshot, runID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	bookmarkExec(t, db, `INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,stem,sort_order,status)
VALUES($1,$2,$3,'Q0','short_answer',5,'同区另一题',2,'draft')`, otherQuestion, fixture.tenant, fixture.exam)
	bookmarkExec(t, db, `INSERT INTO answer_segment(id,tenant_id,submission_id,submission_page_id,question_id,question_no,bbox,source,status)
VALUES($1,$2,$3,$4,$5,'Q0','{}','manual','accepted')`, anchor, fixture.tenant, submission, page, otherQuestion)
	bookmarkExec(t, db, `INSERT INTO exam_question_snapshot(id,tenant_id,exam_id,question_id,subject_profile_id,subject_profile_version,archetype_code,allowed_evidence_types,risk_tier,profile_snapshot_json,archetype_snapshot_json,rubric_snapshot_json,scoring_policy_snapshot_json,content_hash)
SELECT $1,$2,$3,$4,id,version,'structured_steps','["image_region","text_span"]','R2','{}','{}','{"max_score":5}','{"mode":"AI_ASSIST"}',repeat('c',64)
FROM subject_profile WHERE tenant_id=$2 AND subject_code='physics' AND education_stage='senior' LIMIT 1`,
		snapshot, fixture.tenant, fixture.exam, question)

	t.Run("evidence write uses the original UUID scope", func(t *testing.T) {
		// 正式存储以运行角色写入证据；改用其他租户或清除上下文后，同一连接也不能读回原行。
		runtime := panelRoleRLSPostgresDB(t, db, dsn)
		ctx := database.WithTenant(t.Context(), fixture.tenant)
		store := assessment.NewPostgresStore(runtime)
		request := assessment.CreateScoringEvidenceInput{
			SubmissionID: submission, QuestionID: question, ExamQuestionSnapshotID: snapshot,
			SourceArtifactID: asset, EvidenceType: assessment.EvidenceTextSpan,
			Payload: map[string]any{"text": "原答卷证据"},
		}
		wrongArtifact := request
		wrongArtifact.SourceArtifactID = "{" + asset + "}"
		if _, err := store.CreateScoringEvidence(ctx, fixture.tenant, wrongArtifact); !errors.Is(err, assessment.ErrNotFound) {
			t.Fatalf("alternate artifact ID must retain its previous no-match result: %v", err)
		}
		if _, err := store.CreateScoringEvidence(ctx, uuid.NewString(), request); !errors.Is(err, assessment.ErrNotFound) {
			t.Fatalf("evidence write escaped its tenant: %v", err)
		}
		item, err := store.CreateScoringEvidence(ctx, fixture.tenant, request)
		if err != nil || item.SourceArtifactID != asset || item.ExamQuestionSnapshotID != snapshot {
			t.Fatalf("matching artifact and snapshot must be recorded together: %+v %v", item, err)
		}
		page, err := store.ListScoringEvidence(ctx, fixture.tenant, submission, question, pagination.Cursor{}, 1)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != item.ID {
			t.Fatalf("tenant evidence page lost its source: %+v %v", page, err)
		}
		for _, scope := range []string{auth.PlatformTenantID, ""} {
			page, err := store.ListScoringEvidence(database.WithTenant(t.Context(), scope), fixture.tenant, submission, question, pagination.Cursor{}, 1)
			if err != nil || len(page.Items) != 0 {
				t.Fatalf("scope %q read protected scoring evidence: %+v %v", scope, page, err)
			}
		}
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM scoring_evidence WHERE source_artifact_id=$1", asset).Scan(&count); err != nil || count != 1 {
			t.Fatalf("rejected inputs must not leave evidence rows: count=%d err=%v", count, err)
		}
	})

	encode := func(value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	hash := strings.Repeat("a", 64)
	members := []grading.ObservationMember{
		{SegmentID: anchor, QuestionID: otherQuestion},
		{SegmentID: fixture.segment, QuestionID: question},
	}
	bookmarkExec(t, db, `INSERT INTO answer_input_version(id,tenant_id,answer_segment_id,submission_id,crop_file_asset_id,crop_sha256,template_content_hash,answer_scope,members_json,input_hash)
VALUES($1,$2,$3,$4,$5,$6,$6,'grading_group',$7::jsonb,repeat('d',64))`,
		input, fixture.tenant, anchor, submission, asset, hash, encode(members))
	const evidenceText = "动能等于功"
	cropBox := []float64{.62, .65, .2, .2}
	observation := subjective.StudentObservation{
		SchemaVersion: subjective.ImageProtocolVersion, PromptVersion: subjective.ImageObservationPromptVersion,
		InputVersionID: input, CropSHA256: hash, ModelBinding: "bound-original-model",
		Members: []subjective.ObservedMember{{QuestionID: question, Presence: "present", Association: "matched", Confidence: .95,
			Answer:   &subjective.ObservedAnswer{Type: "text", Value: evidenceText},
			Evidence: []subjective.ObservationEvidence{{EvidenceID: "step", Text: evidenceText, BBox: cropBox}}}},
	}
	frozen := subjective.Context{SegmentID: fixture.segment, InputVersionID: input, CropSHA256: hash,
		AssessmentSnapshot: assessment.ExamQuestionSnapshot{ID: snapshot},
		Question:           paper.Question{ID: question, QuestionType: "short_answer", Score: 5},
		Rubric:             paper.Rubric{Version: "frozen-v1", Points: []paper.RubricPoint{{ID: "p1", Description: "定理", Score: 5}}},
		Observation:        &observation}
	const request = "frozen-image-history"
	bookmarkExec(t, db, `INSERT INTO subjective_grading_run(id,tenant_id,answer_segment_id,question_id,answer_version,rubric_version,model_version,prompt_version,request_id,status,exam_question_snapshot_id,input_version_id,input_mode,input_protocol,image_context_json)
VALUES($1,$2,$3,$4,$5::uuid::text,'frozen-v1','frozen-model',$6,$7,'succeeded',$8,$5::uuid,'image','grading-image-v3',$9::jsonb)`,
		runID, fixture.tenant, fixture.segment, question, input, subjective.ImageComparisonPromptVersion, request, snapshot, encode(frozen))
	// 图像协议仍展示最新 OCR，文本 v1 必须读取较早的原稿。固定带字母的编号也能稳定测试大写变体。
	const answerID = "abcdef00-0000-4000-8000-000000000001"
	const originalText = "文本回答给出了完整推导"
	bookmarkExec(t, db, `INSERT INTO answer_segment_answer(id,tenant_id,answer_segment_id,answer_text,source,recorded_by,confidence,created_at)
VALUES($1,$2,$3,$4,'ocr_text',$5,.90,now()-interval '1 minute'),
      ($6,$2,$3,'后来重新识别的文字','ocr_text',$5,.95,now())`, answerID, fixture.tenant, fixture.segment, originalText, fixture.grader, uuid.NewString())

	judgments := []subjective.ImageCriterionJudgment{{CriterionID: "p1", Status: "supported", Reason: "引用原图", EvidenceIDs: []string{"step"}}}
	raw := map[string]any{"schema_version": subjective.ImageProtocolVersion, "input_version_id": input,
		"assessment_snapshot_id": snapshot, "observation": observation, "judgments": judgments}
	matched := []grading.PointResult{{Code: "p1", Label: "定理", Reason: "引用原图", Score: 5, EvidenceIDs: []string{"p1:step"}}}
	source := []grading.Evidence{{Type: "observation", EvidenceID: "p1:step", RubricPointID: "p1",
		AnswerSegment: fixture.segment, AnswerText: evidenceText, Location: "student_image:" + hash, BBox: cropBox}}
	gradeID := uuid.NewString()
	bookmarkExec(t, db, `INSERT INTO ai_grade(id,tenant_id,answer_segment_id,question_id,question_no,question_type,answer_version,grader_type,rule_version,
suggested_score,max_score,confidence,matched_points,evidence,needs_human_review,raw_output,created_by,exam_question_snapshot_id,subjective_grading_run_id,
rubric_version,model_version,prompt_version,adapter_request_id)
VALUES($1,$2,$3,$4,'Q1','short_answer',$5,'llm_subjective','fixture',5,5,.95,$6::jsonb,$7::jsonb,true,$8::jsonb,$9,$10,$11,
'frozen-v1','frozen-model',$12,$13)`, gradeID, fixture.tenant, fixture.segment, question, input,
		encode(matched), encode(source), encode(raw), fixture.grader, snapshot, runID, subjective.ImageComparisonPromptVersion, request)

	store := evidence.NewPostgresStore(db)
	proof, err := store.LoadContext(ctx, fixture.tenant, gradeID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.CreateJob(ctx, fixture.tenant, fixture.grader, gradeID, evidence.NewEngine().Verify(proof))
	if err != nil || !job.Result.Passed || !job.NeedsHumanReview || proof.AnswerText != "后来重新识别的文字" ||
		proof.OCRConfidence == nil || *proof.OCRConfidence != .95 {
		t.Fatalf("historical evidence must anchor to the frozen group member: job=%+v err=%v", job, err)
	}
	if _, err := store.LoadContext(ctx, uuid.NewString(), gradeID); !errors.Is(err, evidence.ErrNotFound) {
		t.Fatalf("frozen evidence escaped its tenant: %v", err)
	}
	if _, err := store.LoadContext(ctx, fixture.tenant, strings.ReplaceAll(gradeID, "-", "")); !errors.Is(err, evidence.ErrNotFound) {
		t.Fatalf("alternate grade ID must retain its previous no-match result: %v", err)
	}

	t.Run("text reads its original answer and rubric", func(t *testing.T) {
		previousVersion, otherVersion := uuid.NewString(), uuid.NewString()
		otherAnswerID := uuid.NewString()
		bookmarkExec(t, db, `INSERT INTO answer_segment_answer(id,tenant_id,answer_segment_id,answer_text,source,recorded_by)
VALUES($1,$2,$3,$4,'ocr_text',$5)`, otherAnswerID, fixture.tenant, anchor, originalText, fixture.grader)
		for _, version := range []struct{ id, name, code string }{
			{previousVersion, "text-v1", "original-point"}, {otherVersion, "text-v2", "another-point"},
		} {
			bookmarkExec(t, db, `INSERT INTO rubric_version(id,tenant_id,question_id,version,status,content_hash,created_by)
VALUES($1,$2,$3,$4,'approved',repeat('e',64),$5)`, version.id, fixture.tenant, question, version.name, fixture.grader)
			bookmarkExec(t, db, `INSERT INTO question_rubric(tenant_id,question_id,rubric_version_id,status,max_score,points,created_by)
VALUES($1,$2,$3,'approved',5,$4::jsonb,$5)`, fixture.tenant, question, version.id,
				encode([]paper.RubricPoint{{ID: version.code, Score: 5}}), fixture.grader)
		}
		// 运行和成绩保存相同的版本号，排除运行不一致导致的拒绝，单独验证原稿能否绑定。
		seedTextGrade := func(t *testing.T, version string) string {
			t.Helper()
			textRun, textGrade, textRequest := uuid.NewString(), uuid.NewString(), uuid.NewString()
			bookmarkExec(t, db, `INSERT INTO subjective_grading_run(id,tenant_id,answer_segment_id,question_id,answer_version,rubric_version,model_version,prompt_version,request_id,status,exam_question_snapshot_id)
VALUES($1,$2,$3,$4,$5,'text-v1','text-model','text-prompt',$6,'succeeded',$7)`, textRun, fixture.tenant, fixture.segment, question, version, textRequest, snapshot)
			bookmarkExec(t, db, `INSERT INTO ai_grade(id,tenant_id,answer_segment_id,question_id,question_no,question_type,answer_version,grader_type,rule_version,
suggested_score,max_score,confidence,matched_points,evidence,needs_human_review,raw_output,created_by,exam_question_snapshot_id,subjective_grading_run_id,
rubric_version,model_version,prompt_version,adapter_request_id)
VALUES($1,$2,$3,$4,'Q1','short_answer',$5,'llm_subjective','fixture',5,5,.95,$6::jsonb,$7::jsonb,true,'{"schema_version":"grading-agent-v1"}',$8,$9,$10,
'text-v1','text-model','text-prompt',$11)`, textGrade, fixture.tenant, fixture.segment, question, version,
				encode([]grading.PointResult{{Code: "original-point", Score: 5, EvidenceIDs: []string{"quote-1"}}}),
				encode([]grading.Evidence{{Type: "text", Location: "answer_text", EvidenceID: "quote-1", RubricPointID: "original-point", AnswerText: "完整推导"}}),
				fixture.grader, snapshot, textRun, textRequest)
			return textGrade
		}
		textGrade := seedTextGrade(t, answerID)
		proof, err := store.LoadContext(ctx, fixture.tenant, textGrade)
		if err != nil {
			t.Fatal(err)
		}
		if result := evidence.NewEngine().Verify(proof); !result.Passed || proof.AnswerText != originalText ||
			proof.OCRConfidence == nil || *proof.OCRConfidence != .90 || proof.Rubric.Version != "text-v1" {
			t.Fatalf("new OCR or rubric replaced the original text source: %+v", result)
		}
		assertUnavailable := func(t *testing.T, grade string) {
			t.Helper()
			proof, err := store.LoadContext(ctx, fixture.tenant, grade)
			if err != nil {
				t.Fatal(err)
			}
			result := evidence.NewEngine().Verify(proof)
			if proof.AnswerText != "" || proof.OCRConfidence != nil || result.Passed || !result.NeedsHumanReview ||
				len(result.Failed) != 1 || result.Failed[0].Code != "text_evidence_source_unavailable" {
				t.Fatalf("unavailable original must leave the answer empty and require review: answer=%q result=%+v", proof.AnswerText, result)
			}
		}
		for _, tc := range []struct{ name, version string }{
			{"malformed version", "legacy-text-v1"},
			{"empty version", ""},
			{"uppercase UUID", strings.ToUpper(answerID)},
			{"compact UUID", strings.ReplaceAll(answerID, "-", "")},
			{"braced UUID", "{" + answerID + "}"},
			{"same text on another segment", otherAnswerID},
		} {
			t.Run(tc.name, func(t *testing.T) {
				assertUnavailable(t, seedTextGrade(t, tc.version))
			})
		}
		t.Run("deleted original never falls back to latest OCR", func(t *testing.T) {
			bookmarkExec(t, db, `UPDATE answer_segment_answer SET deleted_at=now() WHERE id=$1`, answerID)
			assertUnavailable(t, textGrade)
		})
	})
}
