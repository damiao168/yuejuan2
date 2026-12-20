package subjective

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
)

func TestPostgresNativeSubjectiveQueueCompletesWithAudit(t *testing.T) {
	owner, seedDB, tenantID, fixture := diagnosticsPostgresRuntime(t)
	// 此处使用实际生产租户连接器。领取前是维护作用域，读取答案和结算时必须绑定任务租户。
	dsn := fixture.ConnString()
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		parsed, err := url.Parse(dsn)
		if err != nil {
			t.Fatal("invalid PostgreSQL fixture URL")
		}
		params := parsed.Query()
		for _, key := range []string{"database", "dbname", "user", "password"} {
			params.Del(key)
		}
		parsed.RawQuery = params.Encode()
		parsed.User = url.UserPassword(fixture.User, fixture.Password)
		parsed.Path = "/" + fixture.Database
		dsn = parsed.String()
	} else {
		// 三个覆盖值全由隔离测试生成，仅包含字母、数字、连接线和下划线。
		dsn = fmt.Sprintf("%s dbname=%s user=%s password=%s", dsn, fixture.Database, fixture.User, fixture.Password)
	}
	runtimeDB, closeDB, err := db.OpenMaintenancePostgres(config.PostgresConfig{
		DSN: dsn, TenantRLSEnabled: true, MaxOpenConns: 2, StatementTimeout: 10 * time.Second, LockTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatal("could not configure PostgreSQL fixture connection")
	}
	t.Cleanup(func() { _ = closeDB() })

	store := NewPostgresStore(runtimeDB)
	runtime := workerruntime.NewPostgresStore(runtimeDB)
	queue, err := NewHandler(store, NewMockLLMAdapter(), nil).WithWorkerRuntimeStore(runtime).NewWorkerQueue(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	tenantCtx := db.WithTenant(t.Context(), tenantID)

	t.Run("load context keeps canonical answer segment and tenant scope", func(t *testing.T) {
		run, _ := seedNativeSubjectiveRun(t, seedDB, tenantID)
		value, err := store.LoadContext(tenantCtx, tenantID, run.AnswerSegmentID)
		if err != nil || value.SegmentID != run.AnswerSegmentID || value.AnswerVersion != run.AnswerVersion {
			t.Fatalf("canonical segment read = %#v, %v", value, err)
		}
		for _, alternative := range []string{"{" + run.AnswerSegmentID + "}", "legacy-segment"} {
			if _, err := store.LoadContext(tenantCtx, tenantID, alternative); !errors.Is(err, ErrNotFound) {
				t.Fatalf("non-canonical segment %q returned %v", alternative, err)
			}
		}
		if _, err := store.LoadContext(tenantCtx, "00000000-0000-0000-0000-000000000000", run.AnswerSegmentID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("foreign tenant returned %v", err)
		}
	})

	for _, scenario := range []string{"complete", "expired Python lease", "audit rollback"} {
		t.Run(scenario, func(t *testing.T) {
			run, actor := seedNativeSubjectiveRun(t, seedDB, tenantID)
			created, err := runtime.CreateTask(tenantCtx, tenantID, actor, workerruntime.CreateTaskInput{
				TaskType: "ai_grade", QueueName: "subjective-grading", SourceType: "subjective_grading_run",
				SourceID: run.ID, PayloadSchemaVersion: "subjective-grade-v1", IdempotencyKey: run.ID,
				MaxAttempts: 3,
			})
			if err != nil {
				t.Fatal(err)
			}
			wantAttempts := 1
			if scenario == "expired Python lease" {
				wantAttempts = 2
				expireLegacySubjectiveLease(t, tenantCtx, runtime, seedDB, created, queue)
			}
			if scenario == "audit rollback" {
				// 审计是提交前的最后一个写入。注入故障时已经写好的成绩和完成回执要一起撤销。
				_, err := owner.ExecContext(t.Context(), `CREATE FUNCTION reject_native_completion_audit() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.action = 'subjective.worker_completed' AND NEW.user_agent = 'edugrade-worker' THEN
        IF NOT EXISTS (
            SELECT 1 FROM subjective_grading_run run
            JOIN ai_grade grade ON grade.tenant_id=run.tenant_id AND grade.id=run.grade_id
            JOIN agent_worker_task task ON task.tenant_id=run.tenant_id AND task.source_id=run.id
            WHERE run.tenant_id=NEW.tenant_id AND run.id=NEW.target_id
              AND run.status='succeeded' AND task.status='succeeded' AND task.result ? 'subjective_response_v1'
        ) THEN
            RAISE EXCEPTION 'native audit reached before pending grade and receipt';
        END IF;
        RAISE EXCEPTION 'synthetic native completion audit failure';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER reject_native_completion_audit BEFORE INSERT ON audit_log
FOR EACH ROW EXECUTE FUNCTION reject_native_completion_audit();`)
				if err != nil {
					t.Fatal(err)
				}
			}
			if claimed, err := queue.RunOnce(t.Context()); err != nil || !claimed {
				t.Fatalf("native queue claim: claimed=%v error=%v", claimed, err)
			}
			task, taskErr := runtime.Get(tenantCtx, tenantID, created.ID)
			result, runErr := store.GetRun(tenantCtx, tenantID, run.ID)
			grade, gradeErr := store.GetGradeByAdapterRequestID(tenantCtx, tenantID, run.RequestID)
			var audits int
			auditErr := seedDB.QueryRowContext(t.Context(), `
SELECT count(*) FROM audit_log WHERE tenant_id=$1 AND target_id=$2 AND action='subjective.worker_completed'
 AND actor_id IS NULL AND user_agent='edugrade-worker' AND request_id=$3`, tenantID, run.ID, run.RequestID).Scan(&audits)
			if taskErr != nil || runErr != nil || auditErr != nil || len(task.Attempts) != wantAttempts ||
				!strings.HasPrefix(task.Attempts[wantAttempts-1].WorkerInstanceID, "go-subjective-") {
				t.Fatalf("native attempt or audit lookup: task=%v, attempts=%#v, run=%v, audit=%v", taskErr, task.Attempts, runErr, auditErr)
			}
			if wantAttempts == 2 && (task.Attempts[0].Status != "lease_expired" || task.Attempts[0].CompletedAt == nil ||
				task.Attempts[0].WorkerInstanceID != "pre-cutover-python" || task.Attempts[0].LeaseToken == task.Attempts[1].LeaseToken) {
				t.Fatalf("the pre-cutover attempt was not fenced off: %#v", task.Attempts)
			}
			if scenario == "audit rollback" {
				if !errors.Is(gradeErr, ErrNotFound) || result.Status != RunFailed || result.GradeID != "" ||
					task.Status != workerruntime.StatusFailed || task.ResultPayloadHash != "" ||
					task.ErrorCode != "subjective_result_settlement_failed" || audits != 0 {
					t.Fatalf("rolled-back completion: grade=%s/%v run=%s task=%s/%s audit=%d", grade.ID, gradeErr, result.Status, task.Status, task.ErrorCode, audits)
				}
				return
			}
			if gradeErr != nil || grade.ID == "" || grade.ID != result.GradeID || grade.CreatedBy != actor || !grade.NeedsHumanReview ||
				result.Status != RunSucceeded || task.Status != workerruntime.StatusSucceeded ||
				task.ResultPayloadHash == "" || task.Result["grade_id"] != grade.ID || audits != 1 {
				t.Fatalf("settled completion: grade=%s/%v run=%s task=%s/%s audit=%d", grade.ID, gradeErr, result.Status, task.Status, task.ErrorCode, audits)
			}
			if claimed, err := queue.RunOnce(t.Context()); err != nil || claimed {
				t.Fatalf("finished task was consumed again: claimed=%v error=%v", claimed, err)
			}
		})
	}
}

func expireLegacySubjectiveLease(t *testing.T, tenantCtx context.Context, runtime *workerruntime.PostgresStore, seedDB *sql.DB, created workerruntime.Task, queue *WorkerQueue) {
	t.Helper()
	claimed, err := runtime.Claim(tenantCtx, created.TenantID, workerruntime.ClaimInput{
		QueueName: created.QueueName, WorkerService: "subjective-grading-worker",
		WorkerInstanceID: "pre-cutover-python", LeaseSeconds: 300, Limit: 1,
	})
	if err != nil || len(claimed) != 1 || claimed[0].ID != created.ID {
		t.Fatalf("seed pre-cutover attempt: %v, %v", claimed, err)
	}
	if taken, err := queue.RunOnce(t.Context()); err != nil || taken {
		t.Fatalf("Go consumer must wait for the previous lease: claimed=%v error=%v", taken, err)
	}
	// 用数据库时间构造过期租约，无需依赖睡眠或改动真实队列。
	if _, err := seedDB.ExecContext(t.Context(), `UPDATE agent_worker_task
SET lease_expires_at=now()-interval '1 second' WHERE tenant_id=$1 AND id=$2`, created.TenantID, created.ID); err != nil {
		t.Fatal(err)
	}
}

func seedNativeSubjectiveRun(t *testing.T, seedDB *sql.DB, tenantID string) (GradingRun, string) {
	t.Helper()
	fixture := seedCurrentAIFailure(t, seedDB, tenantID)
	var rubricVersionID string
	err := seedDB.QueryRowContext(t.Context(), `
INSERT INTO rubric_version (tenant_id, question_id, version, status, content_hash, created_by)
VALUES ($1,$2,$3,'approved',repeat('b',64),$4) RETURNING id::text`,
		tenantID, fixture.run.QuestionID, fixture.run.RubricVersion, fixture.actor).Scan(&rubricVersionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seedDB.ExecContext(t.Context(), `
INSERT INTO question_rubric (tenant_id, question_id, rubric_version_id, status, max_score, points, deductions, examples, created_by)
VALUES ($1,$2,$3,'approved',5,'[]','[]','[]',$4)`, tenantID, fixture.run.QuestionID, rubricVersionID, fixture.actor); err != nil {
		t.Fatal(err)
	}
	input := CreateRunInput{
		AnswerSegmentID: fixture.run.AnswerSegmentID, AnswerVersion: fixture.answer,
		ExamQuestionSnapshotID: fixture.snapshot, QuestionID: fixture.run.QuestionID, RubricVersion: fixture.run.RubricVersion,
		ModelVersion: fixture.run.ModelVersion, PromptVersion: fixture.run.PromptVersion,
		MinConfidence: fixture.run.MinConfidence, RequestID: "native-" + fixture.run.ID,
	}
	run, err := fixture.store.GetOrCreateRun(t.Context(), tenantID, fixture.actor, input)
	if err != nil {
		t.Fatal(err)
	}
	return run, fixture.actor
}
