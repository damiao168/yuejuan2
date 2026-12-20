package capture

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	captureTxTenant = "tenant"
	captureTxBatch  = "batch"
	captureTxExam   = "exam"
	captureTxActor  = "manager"
)

func captureTxQuery(columns int, values [][]driver.Value, args []driver.Value, fragments ...string) collectionSQLStep {
	return collectionSQLStep{kind: "query", printLedgerQuery: printLedgerQuery{
		columns: columns, values: values, args: args, fragments: fragments,
	}}
}

func captureTxExec(args []driver.Value, fragments ...string) collectionSQLStep {
	return collectionSQLStep{kind: "exec", printLedgerQuery: printLedgerQuery{args: args, fragments: fragments}}
}

func captureTxBatchRow(status string, revision, files, pages int64) []driver.Value {
	return []driver.Value{captureTxBatch, captureTxTenant, captureTxExam, "答卷一批", "web_upload", status,
		revision, captureTxActor, "", files, pages, int64(0), int64(0), int64(0), int64(0), nil, nil,
		time.Date(2026, 11, 17, 1, 0, 0, 0, time.UTC), "initial"}
}

func captureTxWritable(status string) collectionSQLStep {
	return captureTxQuery(1, [][]driver.Value{{status}}, []driver.Value{captureTxTenant, captureTxBatch},
		"SELECT status FROM capture_batch", "tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE")
}

func captureTxAggregate() collectionSQLStep {
	return captureTxExec([]driver.Value{captureTxTenant, captureTxBatch},
		"UPDATE capture_batch b SET", "file_count=", "page_count=", "p.status<>'deleted'",
		"b.tenant_id=$1 AND b.id=$2::uuid AND b.status NOT IN ('completed','cancelled')")
}

const (
	excludeTxFile        = "10000000-0000-0000-0000-000000000001"
	excludeTxOtherFile   = "10000000-0000-0000-0000-000000000002"
	excludeTxGroup       = "10000000-0000-0000-0000-000000000003"
	excludeTxReplacement = "10000000-0000-0000-0000-000000000004"
	excludeTxPage        = "10000000-0000-0000-0000-000000000005"
	excludeTxReason      = "扫描顺序错误"
)

func exclusionTxLookup(excludedAt driver.Value, reason, actor, replacement string) collectionSQLStep {
	return captureTxQuery(7, [][]driver.Value{{captureTxBatch, captureTxExam, excludeTxGroup, excludedAt, reason, actor, replacement}},
		[]driver.Value{captureTxTenant, excludeTxFile},
		"SELECT f.capture_batch_id::text,b.exam_id::text,COALESCE(f.upload_group_id::text,'')", "exclusion_reason",
		"WHERE f.tenant_id=$1 AND f.id=$2::uuid")
}

func exclusionTxReplacement(valid bool) collectionSQLStep {
	return captureTxQuery(1, [][]driver.Value{{valid}},
		[]driver.Value{captureTxTenant, captureTxBatch, excludeTxReplacement, excludeTxFile, excludeTxGroup},
		"old.tenant_id=b.tenant_id AND old.exam_id=b.exam_id", "f.tenant_id=$1 AND f.id=$3::uuid AND f.id<>$4::uuid",
		"f.deleted_at IS NULL", "f.upload_group_id IS DISTINCT FROM")
}

func exclusionTxGroupLock() collectionSQLStep {
	return captureTxQuery(1, [][]driver.Value{{excludeTxFile}, {excludeTxOtherFile}},
		[]driver.Value{captureTxTenant, captureTxBatch, excludeTxFile, excludeTxGroup},
		"WHERE tenant_id=$1 AND capture_batch_id=$2::uuid AND deleted_at IS NULL",
		"id=$3::uuid OR upload_group_id=", "ORDER BY id FOR UPDATE NOWAIT")
}

func exclusionTxCollectionLock() collectionSQLStep {
	return captureTxQuery(1, [][]driver.Value{{nil}}, []driver.Value{captureTxTenant, captureTxExam},
		"SELECT completed_at FROM capture_collection", "FOR UPDATE NOWAIT")
}

func exclusionTxOwnershipLocks() []collectionSQLStep {
	return []collectionSQLStep{
		collectionExamLockQuery(true), exclusionTxCollectionLock(),
		captureTxQuery(4, [][]driver.Value{{excludeTxPage, int64(0), false, true}},
			[]driver.Value{captureTxTenant, captureTxExam, []string{excludeTxFile, excludeTxOtherFile}},
			"FROM submission_page sp", "AND NOT (p.capture_file_id=ANY($3::uuid[]))", "AND b.status<>'cancelled'", "FOR UPDATE OF sp NOWAIT"),
		captureTxQuery(1, nil, exclusionTxGroupArgs(), "SELECT id FROM capture_page", "ORDER BY id FOR UPDATE NOWAIT"),
		captureTxQuery(1, nil, exclusionTxPageArgs(), "SELECT s.id FROM submission s", "FOR UPDATE OF s NOWAIT"),
	}
}

func exclusionTxSegmentLock() collectionSQLStep {
	return captureTxQuery(1, [][]driver.Value{{"answer-segment"}}, exclusionTxSegmentArgs(),
		"a.tenant_id=$1 AND (a.submission_page_id=ANY($3::uuid[])", "a.registration_run_id IN",
		"p.tenant_id=$1 AND p.capture_file_id=ANY($2::uuid[])", "ORDER BY a.id FOR UPDATE OF a NOWAIT")
}

func exclusionTxGrades(graded bool) collectionSQLStep {
	return captureTxQuery(1, [][]driver.Value{{graded}}, exclusionTxSegmentArgs(),
		"p.tenant_id=$1 AND p.capture_file_id=ANY($2::uuid[])", "FROM ai_grade", "FROM human_grade",
		"FROM question_grade", "FROM final_grade", "FROM subjective_grading_run", "FROM scoring_run_item")
}

func exclusionTxGroupArgs() []driver.Value {
	return []driver.Value{captureTxTenant, []string{excludeTxFile, excludeTxOtherFile}}
}

func exclusionTxPageArgs() []driver.Value {
	return []driver.Value{captureTxTenant, []string{excludeTxPage}}
}

func exclusionTxSegmentArgs() []driver.Value {
	return append(exclusionTxGroupArgs(), []string{excludeTxPage})
}

func exclusionTxRetireGroup() []collectionSQLStep {
	return []collectionSQLStep{
		captureTxExec(exclusionTxSegmentArgs(), "UPDATE agent_worker_task t SET status='cancelled',lease_token=NULL,lease_expires_at=NULL",
			"status IN ('queued','leased','running')", "source_type='capture_file' AND source_id=ANY($2::uuid[])",
			"source_type='page_registration_run'", "source_type='page_template_match_run'", "source_type='page_registration_correction'",
			"source_type='image_quality_run'", "submission_page_id=ANY($3::uuid[])", "ORDER BY id FOR UPDATE NOWAIT",
			"UPDATE agent_worker_task_attempt SET status='cancelled',completed_at=now()"),
		captureTxExec(exclusionTxSegmentArgs(), "UPDATE answer_segment a SET processing_status='invalidated',deleted_at=now()", "capture_file_id=ANY($2::uuid[])"),
		captureTxExec(exclusionTxPageArgs(), "UPDATE submission_page SET deleted_at=now()", "id=ANY($2::uuid[])"),
		captureTxExec(exclusionTxGroupArgs(), "UPDATE capture_page SET status='deleted',revision=revision+1", "capture_file_id=ANY($2::uuid[])", "status<>'deleted'"),
		captureTxExec(append(exclusionTxGroupArgs(), excludeTxReason, captureTxActor, excludeTxReplacement),
			"UPDATE capture_file SET exclusion_reason=$3,excluded_by=$4::uuid,replaced_by_file_id=", "WHERE tenant_id=$1 AND id=ANY($2::uuid[])"),
	}
}

func TestPostgresFileExclusionReplacesWholeGroupAndRollsBackWithoutAudit(t *testing.T) {
	auditErr := errors.New("audit insert failed")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "both files retired and replacement released"},
		{name: "audit error rolls back both files and replacement", err: auditErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []collectionSQLStep{
				{kind: "begin"}, exclusionTxLookup(nil, "", "", ""), captureTxWritable("needs_review"),
				exclusionTxLookup(nil, "", "", ""), exclusionTxReplacement(true), exclusionTxGroupLock(),
			}
			steps = append(steps, exclusionTxOwnershipLocks()...)
			steps = append(steps, exclusionTxSegmentLock(), exclusionTxGrades(false))
			steps = append(steps, exclusionTxRetireGroup()...)
			// 同组旧文件退出后才释放替代文件的重复标记。审计失败时，这些写入必须一起回滚。
			audit := captureTxExec([]driver.Value{captureTxTenant, captureTxBatch, excludeTxFile, captureTxActor, excludeTxReason, excludeTxReplacement, excludeTxGroup},
				"INSERT INTO capture_operation", "'delete','capture_file'", "'replacement_file_id',$6::text,'upload_group_id',$7::text")
			audit.queryErr = tc.err
			steps = append(steps,
				captureTxExec(exclusionTxPageArgs(), "UPDATE submission s SET actual_page_count=r.pages",
					"deleted_at=CASE WHEN r.pages=0 THEN now() END", "WHERE tenant_id=$1 AND id=ANY($2::uuid[])"),
				captureTxExec([]driver.Value{captureTxTenant, excludeTxReplacement, excludeTxFile, excludeTxGroup},
					"UPDATE capture_file target SET status='uploaded',error_code=NULL", "target.status='duplicate'",
					"target.sha256 IN", "AND NOT EXISTS", "other.deleted_at IS NULL", "other.sha256=target.sha256"),
				captureTxAggregate(), audit,
			)
			if tc.err != nil {
				steps = append(steps, collectionSQLStep{kind: "rollback"})
			} else {
				steps = append(steps, captureTxQuery(19, [][]driver.Value{captureTxBatchRow("processing", 12, 1, 0)},
					[]driver.Value{captureTxTenant, captureTxBatch}, "FROM capture_batch WHERE tenant_id=$1 AND id=$2::uuid"),
					collectionSQLStep{kind: "commit"})
			}
			store, _ := collectionProbeStore(t, steps)
			batch, err := store.ExcludeFile(t.Context(), captureTxTenant, excludeTxFile, captureTxActor,
				ExcludeFileInput{Reason: " " + excludeTxReason + " ", ReplacementFileID: excludeTxReplacement})
			if tc.err != nil {
				if !errors.Is(err, tc.err) || batch.ID != "" {
					t.Fatalf("audit failure returned batch=%+v, error=%v", batch, err)
				}
				return
			}
			if err != nil || batch.ID != captureTxBatch || batch.TenantID != captureTxTenant || batch.Revision != 12 ||
				batch.FileCount != 1 || batch.PageCount != 0 || batch.Status != "processing" {
				t.Fatalf("replacement returned batch=%+v, error=%v", batch, err)
			}
		})
	}
}

func TestPostgresFileExclusionStopsBeforeWritingOnScopeOrLockedAnswer(t *testing.T) {
	lockFailure := &pgconn.PgError{Code: "55P03", Message: "segment is already locked for grading"}
	lockedSegment := exclusionTxSegmentLock()
	lockedSegment.readErr = lockFailure
	unreadableGroup := exclusionTxGroupLock()
	readFailure := errors.New("upload group row stream interrupted")
	unreadableGroup.readErr = readFailure
	ownership := append([]collectionSQLStep{exclusionTxReplacement(true), exclusionTxGroupLock()}, exclusionTxOwnershipLocks()...)
	for _, tc := range []struct {
		name  string
		steps []collectionSQLStep
		want  error
	}{
		{name: "replacement outside exam or inside old group", steps: []collectionSQLStep{exclusionTxReplacement(false)}, want: ErrInvalidInput},
		{name: "file group cannot be fully read", steps: []collectionSQLStep{exclusionTxReplacement(true), unreadableGroup}, want: readFailure},
		{name: "segment lock conflicts with grading", steps: append(append([]collectionSQLStep{}, ownership...), lockedSegment), want: ErrConflict},
		{name: "segment already graded", steps: append(append([]collectionSQLStep{}, ownership...),
			exclusionTxSegmentLock(), exclusionTxGrades(true)), want: ErrFileHasGrades},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []collectionSQLStep{{kind: "begin"}, exclusionTxLookup(nil, "", "", ""), captureTxWritable("needs_review"),
				exclusionTxLookup(nil, "", "", "")}
			steps = append(steps, tc.steps...)
			steps = append(steps, collectionSQLStep{kind: "rollback"})
			store, _ := collectionProbeStore(t, steps)
			batch, err := store.ExcludeFile(t.Context(), captureTxTenant, excludeTxFile, captureTxActor,
				ExcludeFileInput{Reason: excludeTxReason, ReplacementFileID: excludeTxReplacement})
			if !errors.Is(err, tc.want) || batch.ID != "" {
				t.Fatalf("unsafe exclusion returned batch=%+v, error=%v, want %v", batch, err, tc.want)
			}
		})
	}
}

func TestPostgresFileExclusionReplayRequiresSameActorReasonAndReplacement(t *testing.T) {
	excludedAt := time.Date(2026, 11, 17, 1, 5, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, actor, reason, replacement string
		conflict                         bool
	}{
		{name: "same command reads already completed batch", actor: captureTxActor, reason: " " + excludeTxReason + " ", replacement: excludeTxReplacement},
		{name: "different actor", actor: "other-actor", reason: excludeTxReason, replacement: excludeTxReplacement, conflict: true},
		{name: "different reason", actor: captureTxActor, reason: "其他原因", replacement: excludeTxReplacement, conflict: true},
		{name: "different replacement", actor: captureTxActor, reason: excludeTxReason, replacement: excludeTxOtherFile, conflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []collectionSQLStep{{kind: "begin"}, exclusionTxLookup(excludedAt, excludeTxReason, captureTxActor, excludeTxReplacement)}
			if !tc.conflict {
				steps = append(steps, captureTxQuery(19, [][]driver.Value{captureTxBatchRow("completed", 14, 1, 2)},
					[]driver.Value{captureTxTenant, captureTxBatch}, "FROM capture_batch WHERE tenant_id=$1 AND id=$2::uuid AND deleted_at IS NULL"))
			}
			steps = append(steps, collectionSQLStep{kind: "rollback"})
			store, _ := collectionProbeStore(t, steps)
			batch, err := store.ExcludeFile(t.Context(), captureTxTenant, excludeTxFile, tc.actor,
				ExcludeFileInput{Reason: tc.reason, ReplacementFileID: tc.replacement})
			if tc.conflict {
				if !errors.Is(err, ErrConflict) || batch.ID != "" {
					t.Fatalf("changed replay returned batch=%+v, error=%v", batch, err)
				}
				return
			}
			if err != nil || batch.ID != captureTxBatch || batch.Status != "completed" || batch.Revision != 14 {
				t.Fatalf("exact replay returned batch=%+v, error=%v", batch, err)
			}
		})
	}
}

func TestPostgresFileExclusionRejectsInvalidInputBeforeTransaction(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input ExcludeFileInput
	}{
		{name: "blank reason", input: ExcludeFileInput{Reason: "  "}},
		{name: "overlong reason", input: ExcludeFileInput{Reason: strings.Repeat("x", 501)}},
		{name: "invalid replacement", input: ExcludeFileInput{Reason: excludeTxReason, ReplacementFileID: "not-an-id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := collectionProbeStore(t, nil)
			batch, err := store.ExcludeFile(t.Context(), captureTxTenant, excludeTxFile, captureTxActor, tc.input)
			if !errors.Is(err, ErrInvalidInput) || batch.ID != "" {
				t.Fatalf("invalid exclusion returned batch=%+v, error=%v", batch, err)
			}
		})
	}
}
