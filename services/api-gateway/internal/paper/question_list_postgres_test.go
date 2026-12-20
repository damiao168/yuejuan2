package paper

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

type questionListQueryCount struct{}

func (questionListQueryCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if count, ok := ctx.Value(questionListQueryCount{}).(*int); ok {
		*count++
	}
	return ctx
}

func (questionListQueryCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresQuestionListBatchesCurrentMaterials(t *testing.T) {
	dsn := os.Getenv("YUEJUAN_BINDING_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("YUEJUAN_BINDING_TEST_DATABASE_URL requires isolated migrated PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Tracer = questionListQueryCount{}
	database := stdlib.OpenDB(*cfg)
	defer database.Close()
	database.SetMaxOpenConns(1)
	store := NewPostgresStore(database)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// 复制正式迁移的字段和约束。同一连接内使用临时表，便于单独构造历史行和跨租户干扰数据。
	for _, table := range []string{"question", "question_assessment_config", "question_answer_key", "rubric_version",
		"question_rubric", "question_solution", "question_reference_manifest", "question_reference_manifest_item"} {
		exec("CREATE TEMP TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}

	tenant, exam, otherTenant, otherExam, actor := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	question, bankItem, bankVersion, paperImport := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	keyID, rubricID, solutionID, manifestID := uuid.NewString(), uuid.NewString(), "ffffffff-ffff-ffff-ffff-ffffffffffff", uuid.NewString()
	exec(`
INSERT INTO question(id,tenant_id,exam_id,question_no,question_type,score,stem,knowledge_points,answer_area,sort_order,status,
                     parent_question_no,subquestion_no,options,score_source,source_type,source_bank_item_id,source_bank_item_version_id,
                     source_content_hash,bank_content,assessment_archetype,paper_import_id,paper_import_candidate_id,paper_import_source_refs)
VALUES($1,$2,$3,'z','single_choice',2,'frozen prompt','["number"]','{"page":1}',0,'active','9','b','["A","B"]','material',
       'question_bank',$4,$5,repeat('a',64),'{"stem":"frozen"}','selected_response',$6,'question-candidate','[{"source_id":"question-source"}]')
`, question, tenant, exam, bankItem, bankVersion, paperImport)
	exec(`
INSERT INTO question(tenant_id,exam_id,question_no,question_type,score,sort_order,status,deleted_at)
VALUES($1,$2,'001','short_answer',1,1,'active',NULL),($1,$2,'skip-deleted','short_answer',1,1,'deleted',NULL),
      ($1,$2,'skip-tombstone','short_answer',1,1,'active',now()),($1,$3,'skip-exam','short_answer',1,1,'active',NULL),
      ($4,$2,'skip-tenant','short_answer',1,1,'active',NULL)
`, tenant, exam, otherExam, otherTenant)
	exec(`
INSERT INTO question_assessment_config(tenant_id,exam_id,question_id,subject_profile_id,archetype_code,risk_tier,scoring_policy_json)
VALUES($1,$2,$3,gen_random_uuid(),'exact_text','R1','{}'),($4,$2,$3,gen_random_uuid(),'numeric_expression','R1','{}')
`, tenant, exam, question, otherTenant)
	exec(`
INSERT INTO question_answer_key(id,tenant_id,question_id,answer_version,standard_answer,equivalent_answers,tolerance,
                                paper_import_id,paper_import_candidate_id,paper_import_source_refs,created_by,created_at,deleted_at)
VALUES($1,$2,$3,'current','"B"','["乙"]','{"range":0.1}',$4,'key-candidate','[{"source_id":"key-source"}]',$5,'2026-11-02',NULL),
      (gen_random_uuid(),$2,$3,'older','"A"','[]','{}',NULL,NULL,'[]',$5,'2026-11-01',NULL),
      (gen_random_uuid(),$2,$3,'deleted','"C"','[]','{}',NULL,NULL,'[]',$5,'2026-11-03',now()),
      (gen_random_uuid(),$6,$3,'foreign','"D"','[]','{}',NULL,NULL,'[]',$5,'2026-11-04',NULL)
`, keyID, tenant, question, paperImport, actor, otherTenant)
	versionID := uuid.NewString()
	exec(`INSERT INTO rubric_version(id,tenant_id,question_id,version,status,content_hash,created_by)
VALUES($1,$2,$3,'current-rubric','draft',repeat('b',64),$4)`, versionID, tenant, question, actor)
	exec(`
INSERT INTO question_rubric(id,tenant_id,question_id,rubric_version_id,status,max_score,points,deductions,examples,
                            paper_import_id,paper_import_candidate_id,paper_import_source_refs,created_by,created_at,deleted_at)
VALUES($1,$2,$3,$4,'draft',2,'[{"id":"p","description":"point","score":2,"required":true}]','[]','["example"]',
       $5,'rubric-candidate','[{"source_id":"rubric-source"}]',$6,'2026-11-02',NULL),
      (gen_random_uuid(),$2,$3,$4,'draft',1,'[]','[]','[]',NULL,NULL,'[]',$6,'2026-11-01',NULL),
      (gen_random_uuid(),$2,$3,$4,'draft',0,'[]','[]','[]',NULL,NULL,'[]',$6,'2026-11-03',now())
`, rubricID, tenant, question, versionID, paperImport, actor)
	exec(`
INSERT INTO question_solution(id,tenant_id,question_id,paper_import_id,solution_version,raw_text,steps,source_refs,verification_status,
                              created_by,created_at,deleted_at)
VALUES($1,$2,$3,$4,'current-solution','current','[{"step_no":1,"content":"step"}]','[{"source_id":"solution-source"}]',
       'human_confirmed',$5,'2026-11-02',NULL),
      ('00000000-0000-0000-0000-000000000001',$2,$3,NULL,'tied','old','[]','[]','machine',$5,'2026-11-02',NULL),
      (gen_random_uuid(),$2,$3,NULL,'deleted','deleted','[]','[]','machine',$5,'2026-11-03',now())
`, solutionID, tenant, question, paperImport, actor)
	exec(`
INSERT INTO question_reference_manifest(id,tenant_id,exam_id,question_id,revision,mode,content_hash,command_id,request_hash,created_by)
VALUES(gen_random_uuid(),$1,$2,$3,1,'text_only',repeat('c',64),'old-revision',repeat('c',64),$4),
      ($5,$1,$2,$3,2,'reference_images',repeat('d',64),'new-revision',repeat('d',64),$4),
      (gen_random_uuid(),$6,$2,$3,3,'text_only',repeat('e',64),'foreign-tenant',repeat('e',64),$4)
`, tenant, exam, question, actor, manifestID, otherTenant)
	exec(`
INSERT INTO question_reference_manifest_item(tenant_id,manifest_id,ordinal,role,source_file_asset_id,page_file_asset_id,derived_file_asset_id,payload)
SELECT $1,$2,n,'question_diagram',gen_random_uuid(),gen_random_uuid(),gen_random_uuid(),jsonb_build_object('ordinal',n)
FROM generate_series(1,2) AS n
`, tenant, manifestID)

	want := Question{
		ID: question, TenantID: tenant, ExamID: exam, QuestionNo: "z", QuestionType: "single_choice", Score: 2, Stem: "frozen prompt",
		KnowledgePoints: []string{"number"}, AnswerArea: map[string]any{"page": float64(1)}, Status: "active", ParentQuestionNo: "9", SubquestionNo: "b",
		Options: []string{"A", "B"}, ScoreSource: "material", SourceType: "question_bank", SourceBankItemID: bankItem, SourceBankItemVersionID: bankVersion,
		SourceContentHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", BankContent: map[string]any{"stem": "frozen"},
		AssessmentArchetype: "exact_text", PaperImportID: paperImport, PaperImportCandidateID: "question-candidate",
		PaperImportSourceRefs: []PaperImportSourceRef{{SourceID: "question-source"}},
		AnswerKey: &AnswerKey{ID: keyID, QuestionID: question, AnswerVersion: "current", StandardAnswer: "B", EquivalentAnswers: []any{"乙"},
			Tolerance: map[string]any{"range": 0.1}, PaperImportID: paperImport, PaperImportCandidateID: "key-candidate",
			PaperImportSourceRefs: []PaperImportSourceRef{{SourceID: "key-source"}}},
		Rubric: &Rubric{ID: rubricID, QuestionID: question, Version: "current-rubric", Status: "draft", MaxScore: 2,
			Points: []RubricPoint{{ID: "p", Description: "point", Score: 2, Required: true}}, Deductions: []any{}, Examples: []any{"example"},
			PaperImportID: paperImport, PaperImportCandidateID: "rubric-candidate", PaperImportSourceRefs: []PaperImportSourceRef{{SourceID: "rubric-source"}}},
		Solution: &QuestionSolution{ID: solutionID, QuestionID: question, PaperImportID: paperImport, SolutionVersion: "current-solution", RawText: "current",
			Steps: []SolutionStep{{StepNo: 1, Content: "step"}}, SourceRefs: []PaperImportSourceRef{{SourceID: "solution-source"}}, VerificationStatus: "human_confirmed"},
		ReferenceMaterials: &ReferenceMaterialBinding{ID: manifestID, Mode: "reference_images", Revision: 2, ContentHash: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", ImageCount: 2},
	}
	for _, count := range []int{2, 128} {
		if count > 2 {
			exec(`INSERT INTO question(tenant_id,exam_id,question_no,question_type,score,sort_order,status,assessment_archetype)
SELECT $1,$2,lpad(n::text,3,'0'),'short_answer',1,1,'active','short_constructed' FROM generate_series(2,$3::int-1) AS n`, tenant, exam, count)
			exec(`INSERT INTO question_reference_manifest(tenant_id,exam_id,question_id,revision,mode,content_hash,command_id,request_hash,created_by)
SELECT tenant_id,exam_id,id,1,'text_only',repeat('f',64),'text-only',repeat('f',64),$3 FROM question WHERE tenant_id=$1 AND exam_id=$2 AND question_no='002'`, tenant, exam, actor)
		}
		t.Run(fmt.Sprintf("%d_questions", count), func(t *testing.T) {
			statements := 0
			ctx := context.WithValue(t.Context(), questionListQueryCount{}, &statements)
			items, err := store.ListQuestions(ctx, tenant, exam)
			t.Logf("questions=%d statements=%d", len(items), statements)
			if err != nil || len(items) != count {
				t.Fatalf("list: %v, got %d questions, want %d", err, len(items), count)
			}
			if !reflect.DeepEqual(items[0], want) {
				t.Fatalf("rich question: %#v, want %#v", items[0], want)
			}
			for i, item := range items[1:] {
				if item.QuestionNo != fmt.Sprintf("%03d", i+1) || item.AnswerKey != nil || item.Rubric != nil || item.Solution != nil ||
					item.SourceType != "manual" || !reflect.DeepEqual(item.Options, []string{}) {
					t.Fatalf("out of order or unexpected details: %#v", item)
				}
				if item.QuestionNo == "002" {
					if m := item.ReferenceMaterials; m == nil || m.Mode != "text_only" || m.ImageCount != 0 || item.AssessmentArchetype != "short_constructed" {
						t.Fatalf("text-only manifest and stored archetype changed: %#v", item)
					}
				} else if item.ReferenceMaterials != nil {
					t.Fatalf("unexpected manifest: %#v", item.ReferenceMaterials)
				}
			}
			if statements != 1 {
				t.Errorf("list executed %d SQL statements, want 1", statements)
			}
		})
	}

	tx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	empty, err := listQuestions(t.Context(), tx, tenant, uuid.NewString())
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty list inside existing transaction: %#v, %v", empty, err)
	}
	// 清单的图片只投影数量，损坏的图片字段仍须使整次读取失败。
	if _, err := tx.ExecContext(t.Context(), `UPDATE question_reference_manifest_item SET payload='{"ordinal":"invalid"}' WHERE tenant_id=$1 AND manifest_id=$2 AND ordinal=2`, tenant, manifestID); err != nil {
		t.Fatal(err)
	}
	items, err := listQuestions(t.Context(), tx, tenant, exam)
	if err == nil || items != nil {
		t.Fatalf("invalid reference item returned a partial list: %#v, %v", items, err)
	}
}
