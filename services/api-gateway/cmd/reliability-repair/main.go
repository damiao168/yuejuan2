package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/auth"
	"edugrade-enterprise/services/api-gateway/internal/config"
	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/exam"
	"edugrade-enterprise/services/api-gateway/internal/paper"
	"github.com/google/uuid"
)

type finding struct {
	TenantID             string `json:"tenant_id"`
	ImportID             string `json:"import_id"`
	Generation           int64  `json:"generation"`
	JobStatus            string `json:"job_status"`
	RunStatus            string `json:"run_status"`
	DispatchStatus       string `json:"dispatch_status"`
	SourceCount          int    `json:"source_count"`
	RecoverableTaskCount int    `json:"recoverable_task_count"`
	TerminalTaskCount    int    `json:"terminal_task_count"`
	Action               string `json:"action"`
}

type commandFinding struct {
	TenantID          string `json:"tenant_id"`
	ActorID           string `json:"actor_id"`
	CommandID         string `json:"command_id"`
	RequestHash       string `json:"command_request_hash"`
	SessionID         string `json:"exam_session_id"`
	CommandStatus     string `json:"command_status"`
	ReplayState       string `json:"replay_state"`
	RecoveryPath      string `json:"recovery_path"`
	Action            string `json:"action"`
	Reason            string `json:"reason,omitempty"`
	receiptID         string
	receiptHash       string
	receiptBodyDigest []byte
}

// 修复工具默认只输出诊断；只有显式 --apply 才会执行带版本校验的幂等修复。
func main() {
	if len(os.Args) > 1 && os.Args[1] == "rotate-model-keys" {
		if err := rotateModelKeys(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fatal(err.Error())
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "check-capture-legacy-upload-drain" {
		if err := checkCaptureLegacyUploadDrain(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fatal(err.Error())
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "report-outbox-archive-candidates" {
		if err := reportOutboxArchiveCandidates(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fatal(err.Error())
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "report-worker-attempt-retention" {
		if err := reportWorkerAttemptRetention(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fatal(err.Error())
		}
		return
	}
	if err := runRepairCommand(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fatal(err.Error())
	}
}

func runRepairCommand(args []string, output, helpOutput io.Writer) error {
	flags := flag.NewFlagSet("reliability-repair", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dsn := flags.String("database-url", "", "tenant runtime PostgreSQL DSN (defaults to EDUGRADE_DATABASE_URL)")
	tenantFlag := flags.String("tenant-id", "", "required tenant UUID")
	importFlag := flags.String("import-id", "", "optional paper import UUID")
	examFlag := flags.String("exam-id", "", "optional exam UUID; also requests a projection rebuild")
	apply := flags.Bool("apply", false, "apply the printed idempotent actions")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(helpOutput)
			flags.Usage()
			return nil
		}
		return errors.New("invalid reliability-repair flags; see --help")
	}
	// 参数解析可能回显输入。帮助生成后再读取带口令的 DSN。
	if *dsn == "" {
		*dsn = os.Getenv("EDUGRADE_DATABASE_URL")
	}
	tenantID, err := optionalRepairUUID(*tenantFlag)
	if *dsn == "" || flags.NArg() != 0 || err != nil || tenantID == "" {
		return errors.New("database-url and a valid tenant-id are required; use named flags")
	}
	importID, err := optionalRepairUUID(*importFlag)
	if err != nil {
		return errors.New("import-id must be a valid UUID")
	}
	examID, err := optionalRepairUUID(*examFlag)
	if err != nil {
		return errors.New("exam-id must be a valid UUID")
	}
	// 修复事务中会另开只读事务恢复考试命令，池至少要能同时分配两个连接。
	database, closeDatabase, err := db.OpenPostgres(config.PostgresConfig{
		DSN: *dsn, TenantRLSEnabled: true, MaxOpenConns: 2, MaxIdleConns: 2,
	})
	if err != nil {
		return errors.New("invalid tenant repair database configuration")
	}
	defer closeDatabase()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return runRepair(ctx, database, tenantID, importID, examID, *apply, output)
}

func optionalRepairUUID(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return "", errors.New("invalid UUID")
	}
	return id.String(), nil
}

func runRepair(ctx context.Context, database *sql.DB, tenantID, importID, examID string, apply bool, output io.Writer) error {
	// 同一租户贯穿干跑、独立代次恢复和最终事务，后续从池中取得的新连接也须继承该作用域。
	ctx = db.WithTenant(ctx, tenantID)
	findings, err := inspectPaperImportFindings(ctx, database, tenantID, importID, examID)
	if err != nil {
		return err
	}
	commandFindings, err := inspectExamCommandFindings(ctx, database, tenantID, importID, examID)
	if err != nil {
		return err
	}
	before, _ := json.MarshalIndent(map[string]any{"mode": map[bool]string{true: "apply", false: "dry-run"}[apply], "count": len(findings) + len(commandFindings), "paper_import_findings": findings, "exam_command_findings": commandFindings}, "", "  ")
	fmt.Fprintln(output, string(before))
	// 先输出发现项；干跑阶段不写数据库。
	if !apply {
		return nil
	}
	// 恢复 generation 由 paper store 独立提交；后续修复事务失败不能撤销这些已完成操作。
	recovered, err := createRecoveryGenerations(ctx, paper.NewPostgresStore(database), findings)
	if err != nil {
		return err
	}
	after, err := applyRepairTransaction(ctx, database, tenantID, examID, findings, commandFindings)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"applied": true, "mutations": recovered + after.mutations,
		"paper_import_after": after.imports, "exam_command_after": after.commands,
	})
}

func inspectPaperImportFindings(ctx context.Context, db *sql.DB, tenantID, importID, examID string) ([]finding, error) {
	rows, err := db.QueryContext(ctx, `SELECT job.tenant_id::text,job.id::text,job.current_generation,job.status,
COALESCE(run.status,'missing'),COALESCE(run.dispatch_status,'missing'),
(SELECT count(*) FROM paper_import_source source WHERE source.tenant_id=job.tenant_id AND source.paper_import_id=job.id AND source.deleted_at IS NULL),
(SELECT count(*) FROM agent_worker_task task WHERE task.tenant_id=job.tenant_id AND task.paper_import_run_id=run.id AND task.task_protocol_version=2 AND task.status IN ('queued','leased','running')),
(SELECT count(*) FROM agent_worker_task task WHERE task.tenant_id=job.tenant_id AND task.paper_import_run_id=run.id AND task.status IN ('succeeded','failed','dead_letter','cancelled'))
FROM paper_import_job job LEFT JOIN paper_import_run run ON run.tenant_id=job.tenant_id AND run.paper_import_id=job.id AND run.generation=job.current_generation
WHERE job.tenant_id=$1::uuid AND ($2='' OR job.id=$2::uuid) AND ($3='' OR job.exam_id=$3::uuid)
  AND (job.status='processing' OR job.source_revision='legacy-unverified') ORDER BY job.created_at,job.id`, tenantID, importID, examID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	findings := []finding{}
	for rows.Next() {
		var f finding
		if err = rows.Scan(&f.TenantID, &f.ImportID, &f.Generation, &f.JobStatus, &f.RunStatus, &f.DispatchStatus, &f.SourceCount, &f.RecoverableTaskCount, &f.TerminalTaskCount); err != nil {
			return nil, err
		}
		f.Action = paperImportRepairAction(f)
		findings = append(findings, f)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	return findings, nil
}

// 分类有优先级：先拒绝缺失输入，再考虑新 generation，不能先把终结任务重置为旧 dispatch。
func paperImportRepairAction(f finding) string {
	switch {
	case f.RunStatus == "missing":
		return "mark_failed_missing_run"
	case f.JobStatus == "processing" && f.SourceCount == 0:
		return "mark_failed_no_sources"
	case f.JobStatus == "processing" && f.RecoverableTaskCount == 0 && f.TerminalTaskCount > 0:
		return "create_recovery_generation"
	case f.DispatchStatus == "pending" || f.DispatchStatus == "failed":
		return "await_dispatch_reconciler"
	case f.JobStatus == "processing" && f.RecoverableTaskCount == 0:
		return "reset_durable_dispatch_intent"
	case f.RunStatus == "review_required" && f.DispatchStatus == "not_required":
		return "mark_candidate_provenance_needs_review"
	default:
		return "none"
	}
}

const examSessionReceiptRoutes = `('` + exam.ExamSessionCommandRoute + `','` + exam.LegacyExamSessionCommandRoute + `')`

// 同一命令身份若同时存在新旧路由，报告歧义并保留两份传输事实。
const examSessionReceiptJoin = `
LEFT JOIN LATERAL (
  SELECT CASE WHEN count(*)>1 THEN 'ambiguous' ELSE COALESCE(min(state),'missing') END AS replay_state,
    count(*) FILTER (WHERE state='processing') AS pending,
    COALESCE(min(id::text),'') AS id, COALESCE(min(request_hash),'') AS request_hash
  FROM idempotency_record
  WHERE tenant_id=session.tenant_id AND actor_id=session.created_by
    AND method='POST' AND route IN ` + examSessionReceiptRoutes + ` AND idempotency_key=session.command_id
) receipt ON true`

func inspectExamCommandFindings(ctx context.Context, db *sql.DB, tenantID, importID, examID string) ([]commandFinding, error) {
	commandRows, err := db.QueryContext(ctx, `SELECT session.tenant_id::text,session.created_by::text,session.command_id,session.command_request_hash,session.id::text,
session.command_status,receipt.replay_state,receipt.id,receipt.request_hash,request.request_body
FROM exam_session session`+examSessionReceiptJoin+`
LEFT JOIN idempotency_record request ON receipt.replay_state='processing' AND request.id=NULLIF(receipt.id,'')::uuid
  AND request.tenant_id=session.tenant_id AND request.actor_id=session.created_by
WHERE session.tenant_id=$1::uuid AND session.command_id IS NOT NULL
  AND $2='' AND ($3='' OR EXISTS(SELECT 1 FROM exam e WHERE e.tenant_id=session.tenant_id AND e.exam_session_id=session.id AND e.id=$3::uuid))
  AND (session.command_status<>'completed' OR receipt.replay_state='missing' OR receipt.pending>0)
ORDER BY session.command_completed_at,session.id`, tenantID, importID, examID)
	if err != nil {
		return nil, err
	}
	defer commandRows.Close()
	commandFindings := []commandFinding{}
	for commandRows.Next() {
		var f commandFinding
		var body []byte
		if err = commandRows.Scan(&f.TenantID, &f.ActorID, &f.CommandID, &f.RequestHash, &f.SessionID, &f.CommandStatus, &f.ReplayState, &f.receiptID, &f.receiptHash, &body); err != nil {
			return nil, err
		}
		f.RecoveryPath = "/api/v1/exam-sessions/commands/" + f.CommandID
		f.Action = "use_business_command_recovery"
		if f.CommandStatus != "completed" {
			f.Reason = "command_needs_review"
		} else if f.ReplayState == "processing" {
			// 原回执过期后，同键可能已预留给不同正文。业务指纹不同或无法核对时只使用业务恢复端点。
			f.Reason = examCommandRepairMismatch(f.CommandID, f.RequestHash, body)
			if f.Reason == "" {
				digest := sha256.Sum256(body)
				f.receiptBodyDigest = digest[:]
			}
		}
		commandFindings = append(commandFindings, f)
	}
	if err = commandRows.Close(); err != nil {
		return nil, err
	}
	if err = commandRows.Err(); err != nil {
		return nil, err
	}
	// 先释放查询连接。授权解析和场次恢复依次借用连接，诊断只保存原因，不缓存操作者权限。
	recovery := newExamCommandRecovery(db)
	for i := range commandFindings {
		f := &commandFindings[i]
		if f.receiptBodyDigest == nil {
			continue
		}
		if _, f.Reason, err = recovery.recover(ctx, *f); err != nil {
			return nil, err
		}
		if f.Reason == "" {
			f.Action = "complete_replay_from_business_fact"
		}
	}
	return commandFindings, nil
}

func examCommandRepairMismatch(commandID, requestHash string, body []byte) string {
	if len(body) == 0 {
		return "missing_request_body"
	}
	hash, err := exam.ExamSessionCommandRequestHash(commandID, body)
	if err != nil {
		return "invalid_request_body"
	}
	if hash != requestHash {
		return "request_body_mismatch"
	}
	return ""
}

type paperRecoveryStore interface {
	GetPaperImport(context.Context, string, string) (paper.PaperImportJob, error)
	ReplacePaperImportSources(context.Context, string, string, string, paper.ReplacePaperImportSourcesInput) (paper.PaperImportJob, error)
}

func createRecoveryGenerations(ctx context.Context, paperStore paperRecoveryStore, findings []finding) (int, error) {
	appliedMutations := 0
	for _, f := range findings {
		if f.Action != "create_recovery_generation" {
			continue
		}
		if err := createRecoveryGeneration(ctx, paperStore, f); err != nil {
			return appliedMutations, err
		}
		appliedMutations++
	}
	return appliedMutations, nil
}

func createRecoveryGeneration(ctx context.Context, paperStore paperRecoveryStore, f finding) error {
	job, err := paperStore.GetPaperImport(ctx, f.TenantID, f.ImportID)
	if err != nil {
		return err
	}
	if job.Generation != f.Generation {
		return errors.New("import changed after dry-run; rerun inspection")
	}
	sources := make([]paper.ReplacePaperImportSourceInput, 0, len(job.Sources))
	for _, source := range job.Sources {
		sources = append(sources, paper.ReplacePaperImportSourceInput{ID: source.ID, DocumentIndex: source.DocumentIndex, RoleHint: source.RoleHint})
	}
	recovered, err := paperStore.ReplacePaperImportSources(ctx, f.TenantID, f.ImportID, job.CreatedBy, paper.ReplacePaperImportSourcesInput{CommandID: fmt.Sprintf("repair:%s:g:%d", job.ID, job.Generation), ExpectedGeneration: job.Generation, Sources: sources})
	if err != nil {
		return err
	}
	if recovered.Generation != job.Generation+1 {
		return errors.New("repair did not establish a new run")
	}
	return nil
}

type repairAfterState struct {
	mutations         int
	imports, commands []json.RawMessage
}

func applyRepairTransaction(ctx context.Context, db *sql.DB, tenantID, examID string, findings []finding, commandFindings []commandFinding) (repairAfterState, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return repairAfterState{}, err
	}
	defer tx.Rollback()
	appliedMutations, err := applyPaperImportFindings(ctx, tx, findings)
	if err != nil {
		return repairAfterState{}, err
	}
	commandMutations, err := applyExamCommandFindings(ctx, tx, newExamCommandRecovery(db), commandFindings)
	if err != nil {
		return repairAfterState{}, err
	}
	if examID != "" {
		if _, err := tx.ExecContext(ctx, `SELECT request_processing_projection_refresh($1::uuid,$2::uuid)`, tenantID, examID); err != nil {
			return repairAfterState{}, err
		}
	}
	// 在修复事务内记录修复后的事实。采集维护证据时，操作员必须按运行手册暂停写入方。
	afterImports, err := collectPaperImportAfterState(ctx, tx, findings)
	if err != nil {
		return repairAfterState{}, err
	}
	afterCommands, err := collectExamCommandAfterState(ctx, tx, commandFindings)
	if err != nil {
		return repairAfterState{}, err
	}
	if err := tx.Commit(); err != nil {
		return repairAfterState{}, err
	}
	return repairAfterState{mutations: appliedMutations + commandMutations, imports: afterImports, commands: afterCommands}, nil
}

func applyPaperImportFindings(ctx context.Context, tx *sql.Tx, findings []finding) (int, error) {
	appliedMutations := 0
	for _, f := range findings {
		if f.Action == "create_recovery_generation" {
			continue
		}
		changed, err := applyPaperImportFinding(ctx, tx, f)
		if err != nil {
			return appliedMutations, err
		}
		appliedMutations += changed
	}
	return appliedMutations, nil
}

// 诊断和应用之间可能有并发更新；每项都先锁定 job 并核对 generation，再执行原有状态条件。
func applyPaperImportFinding(ctx context.Context, tx *sql.Tx, f finding) (int, error) {
	var generation int64
	if err := tx.QueryRowContext(ctx, `SELECT current_generation FROM paper_import_job WHERE tenant_id=$1::uuid AND id=$2::uuid FOR UPDATE`, f.TenantID, f.ImportID).Scan(&generation); err != nil {
		return 0, err
	}
	if generation != f.Generation {
		return 0, errors.New("import changed after inspection; refusing stale repair")
	}
	var update sql.Result
	var err error
	switch f.Action {
	case "mark_failed_missing_run", "mark_failed_no_sources":
		update, err = tx.ExecContext(ctx, `UPDATE paper_import_job SET status='failed',error_code='paper_import_repair_unrecoverable',issues='["历史任务缺少可恢复的版本化输入"]'::jsonb,updated_at=now() WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='processing'`, f.TenantID, f.ImportID)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE paper_import_run SET status='failed',error_code='paper_import_repair_unrecoverable',completed_at=now(),updated_at=now() WHERE tenant_id=$1::uuid AND paper_import_id=$2::uuid AND generation=$3 AND status='processing'`, f.TenantID, f.ImportID, f.Generation)
		}
	case "reset_durable_dispatch_intent":
		update, err = tx.ExecContext(ctx, `UPDATE paper_import_run SET dispatch_status='pending',dispatch_lease_owner=NULL,dispatch_lease_expires_at=NULL,dispatch_available_at=now(),error_code=NULL,updated_at=now() WHERE tenant_id=$1::uuid AND paper_import_id=$2::uuid AND generation=$3 AND status='processing' AND NOT EXISTS(SELECT 1 FROM agent_worker_task task WHERE task.tenant_id=$1::uuid AND task.paper_import_run_id=paper_import_run.id)`, f.TenantID, f.ImportID, f.Generation)
	case "mark_candidate_provenance_needs_review":
		update, err = tx.ExecContext(ctx, `UPDATE paper_import_run SET status='needs_review',error_code='legacy_result_provenance_unverified',updated_at=now() WHERE tenant_id=$1::uuid AND paper_import_id=$2::uuid AND generation=$3 AND source_revision='legacy-unverified' AND status='review_required'`, f.TenantID, f.ImportID, f.Generation)
	}
	if err != nil {
		return 0, err
	}
	if update == nil {
		return 0, nil
	}
	rows, err := update.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(rows), nil
}

type examCommandRecovery struct {
	accounts *auth.PostgresStore
	sessions exam.SessionCommandStore
}

func newExamCommandRecovery(database *sql.DB) examCommandRecovery {
	return examCommandRecovery{accounts: auth.NewPostgresStore(database), sessions: exam.NewPostgresStore(database)}
}

// 用户可能已停用、调到其他学校或失去管理权限。诊断和应用都按原操作者当前范围恢复。
// 无权恢复时只返回可公开的原因。数据库故障则终止本次操作，不把查询失败当成撤权。
func (r examCommandRecovery) recover(ctx context.Context, f commandFinding) (*exam.ExamSession, string, error) {
	if f.CommandStatus != "completed" {
		return nil, "command_needs_review", nil
	}
	actor, err := r.accounts.FindUserByID(ctx, f.TenantID, f.ActorID)
	if errors.Is(err, auth.ErrInvalidCredentials) {
		return nil, "actor_unavailable", nil
	}
	if err != nil {
		return nil, "", errors.New("cannot verify exam command actor")
	}
	if actor.MustChangePassword {
		return nil, "actor_password_change_required", nil
	}
	if !auth.HasPermission(actor.User, "exam:manage") {
		return nil, "actor_permission_denied", nil
	}
	scope, err := r.accounts.ResolveAccessScope(ctx, actor.User)
	if errors.Is(err, auth.ErrAccessScopeMissing) || errors.Is(err, auth.ErrAccessScopeInvalid) {
		return nil, "actor_scope_unavailable", nil
	}
	if err != nil {
		return nil, "", errors.New("cannot resolve exam command actor scope")
	}
	if scope.TenantID != f.TenantID || scope.ActorID != f.ActorID || !scope.HasDataAccess() {
		return nil, "actor_scope_unavailable", nil
	}
	result, err := r.sessions.RecoverExamSessionCommand(ctx, scope, f.ActorID, f.CommandID)
	if errors.Is(err, exam.ErrScopeForbidden) {
		return nil, "actor_scope_denied", nil
	}
	if err != nil {
		return nil, "", err
	}
	if result.ErrorCode == "exam_session_needs_review" {
		return nil, "command_needs_review", nil
	}
	if result.Status != "succeeded" || result.Session == nil || result.Session.ID != f.SessionID {
		return nil, "command_fact_changed", nil
	}
	return result.Session, "", nil
}

func applyExamCommandFindings(ctx context.Context, tx *sql.Tx, recovery examCommandRecovery, commandFindings []commandFinding) (int, error) {
	appliedMutations := 0
	for _, f := range commandFindings {
		if f.Action != "complete_replay_from_business_fact" {
			continue
		}
		if err := completeExamCommandReplay(ctx, tx, recovery, f); err != nil {
			return appliedMutations, err
		}
		appliedMutations++
	}
	return appliedMutations, nil
}

// 只补诊断时唯一匹配的 processing 回执。业务事实、传输指纹或正文变化后须重新诊断。
func completeExamCommandReplay(ctx context.Context, tx *sql.Tx, recovery examCommandRecovery, f commandFinding) error {
	session, reason, err := recovery.recover(ctx, f)
	if err != nil {
		return err
	}
	if reason != "" {
		return fmt.Errorf("exam command repair refused (%s), rerun inspection", reason)
	}
	body, marshalErr := json.Marshal(map[string]any{"exam_session": session})
	if marshalErr != nil {
		return marshalErr
	}
	update, updateErr := tx.ExecContext(ctx, `UPDATE idempotency_record AS receipt
SET state='completed',response_status=201,response_headers='{"Content-Type":"application/json"}'::jsonb,response_body=$6,updated_at=now()
WHERE receipt.tenant_id=$1::uuid AND receipt.actor_id=$2::uuid AND receipt.method='POST' AND receipt.route IN `+examSessionReceiptRoutes+`
  AND receipt.idempotency_key=$3 AND receipt.state='processing' AND receipt.id=$7::uuid AND receipt.request_hash=$8
  AND digest(receipt.request_body,'sha256')=$9
  AND EXISTS(SELECT 1 FROM exam_session session WHERE session.tenant_id=$1::uuid AND session.created_by=$2::uuid AND session.command_id=$3
    AND session.id=$4::uuid AND session.command_request_hash=$5 AND session.command_status='completed')
  AND NOT EXISTS(SELECT 1 FROM idempotency_record other WHERE other.tenant_id=$1::uuid AND other.actor_id=$2::uuid
    AND other.method='POST' AND other.idempotency_key=$3 AND other.route IN `+examSessionReceiptRoutes+` AND other.id<>receipt.id)`,
		f.TenantID, f.ActorID, f.CommandID, f.SessionID, f.RequestHash, body, f.receiptID, f.receiptHash, f.receiptBodyDigest)
	if updateErr != nil {
		return updateErr
	}
	if changed, _ := update.RowsAffected(); changed != 1 {
		return errors.New("exam command replay receipt changed concurrently")
	}
	return nil
}

func collectPaperImportAfterState(ctx context.Context, tx *sql.Tx, findings []finding) ([]json.RawMessage, error) {
	afterImports := []json.RawMessage{}
	for _, f := range findings {
		var state json.RawMessage
		if err := tx.QueryRowContext(ctx, `SELECT jsonb_build_object(
'tenant_id',job.tenant_id,'import_id',job.id,'generation',job.current_generation,
'job_status',job.status,'run_status',run.status,'dispatch_status',run.dispatch_status)
FROM paper_import_job job LEFT JOIN paper_import_run run
ON run.tenant_id=job.tenant_id AND run.paper_import_id=job.id AND run.generation=job.current_generation
WHERE job.tenant_id=$1::uuid AND job.id=$2::uuid`, f.TenantID, f.ImportID).Scan(&state); err != nil {
			return nil, err
		}
		afterImports = append(afterImports, state)
	}
	return afterImports, nil
}

func collectExamCommandAfterState(ctx context.Context, tx *sql.Tx, commandFindings []commandFinding) ([]json.RawMessage, error) {
	afterCommands := []json.RawMessage{}
	for _, f := range commandFindings {
		var state json.RawMessage
		if err := tx.QueryRowContext(ctx, `SELECT jsonb_build_object('command_id',session.command_id,
'exam_session_id',session.id,'command_status',session.command_status,'replay_state',receipt.replay_state)
FROM exam_session session`+examSessionReceiptJoin+`
WHERE session.tenant_id=$1::uuid AND session.id=$2::uuid`, f.TenantID, f.SessionID).Scan(&state); err != nil {
			return nil, err
		}
		afterCommands = append(afterCommands, state)
	}
	return afterCommands, nil
}

func fatal(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }
