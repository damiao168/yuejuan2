// Package exportjob 保存私有导出的命令与产物元数据，执行状态和租约沿用 Worker Runtime。
package exportjob

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const (
	KindAudit               = "audit"
	KindExamReport          = "exam_report"
	KindFormalScoreWorkbook = "formal_score_workbook"
	KindPrintPackage        = "print_package"

	queueName      = "private-exports"
	printQueueName = "print-package"
	sourceType     = "export_job"
	workerService  = "gateway-private-export"
	objectPrefix   = "exports/"
	retention      = 24 * time.Hour
)

var (
	ErrNotFound     = errors.New("export job not found")
	ErrInvalidInput = errors.New("invalid export job input")
	ErrConflict     = errors.New("export job already binds a different request or artifact")
)

// Owner 必须由服务端的当前授权生成。授权变化后，旧任务的状态与文件不再对该请求可见。
type Owner struct {
	TenantID          string
	ActorID           string
	AuthorizationHash string
}

type EnqueueInput struct {
	Owner
	Kind           string
	ExamID         string
	IdempotencyKey string
	Parameters     json.RawMessage
}

// Artifact 只记录已上传的对象。FileID 由每次尝试生成，接管后不会覆盖先前尝试的对象。
// RowCount 存 CSV、XLSX 数据行数或 PDF 页数，由作业类型决定对外字段。
type Artifact struct {
	FileID        string
	StorageBucket string
	SHA256        string
	SizeBytes     int64
	RowCount      int64
}

type Job struct {
	ID         string          `json:"-"`
	Owner      Owner           `json:"-"`
	Kind       string          `json:"-"`
	ExamID     string          `json:"-"`
	Parameters json.RawMessage `json:"-"`
	SnapshotAt time.Time       `json:"-"`
	Status     string          `json:"-"`
	Artifact   *Artifact       `json:"-"`
	ExpiresAt  time.Time       `json:"-"`
}

func queueForKind(kind string) string {
	if kind == KindPrintPackage {
		return printQueueName
	}
	return queueName
}

func (j Job) artifactFormat() (extension, contentType string) {
	switch j.Kind {
	case KindAudit, KindExamReport:
		return ".csv", "text/csv; charset=utf-8"
	case KindFormalScoreWorkbook:
		return ".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case KindPrintPackage:
		return ".pdf", "application/pdf"
	default:
		return "", ""
	}
}

// ArtifactObjectKey 复用同一作业的固定格式，保留已有 CSV 对象的原始键。
func (j Job) ArtifactObjectKey(fileID string) string {
	extension, _ := j.artifactFormat()
	return objectPrefix + j.Owner.TenantID + "/" + j.ID + "/" + fileID + extension
}

// ArtifactContentType 由作业类型决定，不依赖对象存储返回的元数据。
func (j Job) ArtifactContentType() string {
	_, contentType := j.artifactFormat()
	return contentType
}

type Receipt struct {
	ExportID    string `json:"export_id"`
	Status      string `json:"status"`
	FileID      string `json:"file_id,omitempty"`
	DownloadURL string `json:"download_url,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	RowCount    *int64 `json:"row_count,omitempty"`
	PageCount   *int64 `json:"page_count,omitempty"`
}

// Receipt 只在文件有效时带上产物字段。下载地址由已接入授权的路由提供。
func (j Job) Receipt(downloadURL string) Receipt {
	receipt := Receipt{ExportID: j.ID, Status: j.Status}
	if j.Status == workerruntime.StatusSucceeded && j.Artifact != nil {
		receipt.FileID, receipt.DownloadURL = j.Artifact.FileID, downloadURL
		receipt.SHA256 = j.Artifact.SHA256
		if j.Kind == KindPrintPackage {
			receipt.PageCount = &j.Artifact.RowCount
		} else {
			receipt.RowCount = &j.Artifact.RowCount
		}
	}
	return receipt
}

type Lease struct {
	Job    Job `json:"-"`
	taskID string
	token  string
	worker string
}

type PostgresStore struct {
	database *sql.DB
	runtime  *workerruntime.PostgresStore
	queue    string
}

func NewPostgresStore(database *sql.DB) *PostgresStore {
	return &PostgresStore{database: database, runtime: workerruntime.NewPostgresStore(database), queue: queueName}
}

// NewPrintPackageStore 仅领取打印任务。大批次 PDF 生成不会占用历史 CSV 队列的执行器。
func NewPrintPackageStore(database *sql.DB) *PostgresStore {
	store := NewPostgresStore(database)
	store.queue = printQueueName
	return store
}

// Enqueue 锁住同一租户、操作者和类型的命令键。写入来源和指向它的任务后一起提交。
func (s *PostgresStore) Enqueue(ctx context.Context, input EnqueueInput) (Job, error) {
	if input.Kind == KindPrintPackage || input.Kind == KindFormalScoreWorkbook {
		return Job{}, ErrInvalidInput
	}
	return s.enqueue(ctx, input, nil)
}

// EnqueuePrintPackage 按操作者和台账摘要复用打印作业。过期或终止后可生成新产物，旧回执仍可查询。
func (s *PostgresStore) EnqueuePrintPackage(ctx context.Context, owner Owner, examID, ledgerSHA256 string, parameters json.RawMessage) (Job, error) {
	if !validSHA256(ledgerSHA256) {
		return Job{}, ErrInvalidInput
	}
	return s.enqueue(ctx, EnqueueInput{Owner: owner, Kind: KindPrintPackage, ExamID: examID,
		IdempotencyKey: "print-" + ledgerSHA256, Parameters: parameters}, nil)
}

// EnqueueExamReport 固定首个同键任务的发布版本。报表请求只包含考试 ID，
// 重放时不调用 pin，以免发布版本前移后改变已存在的作业。
func (s *PostgresStore) EnqueueExamReport(ctx context.Context, owner Owner, examID, key string, pin func(context.Context, *sql.Tx) (json.RawMessage, error)) (Job, error) {
	if pin == nil {
		return Job{}, ErrInvalidInput
	}
	return s.enqueue(ctx, EnqueueInput{Owner: owner, Kind: KindExamReport, ExamID: examID,
		IdempotencyKey: key, Parameters: json.RawMessage("{}")}, pin)
}

// EnqueueFormalScoreWorkbook 只在首次提交时采集已发布版本，同键重放保留原快照。
func (s *PostgresStore) EnqueueFormalScoreWorkbook(ctx context.Context, owner Owner, examID, key string, pin func(context.Context, *sql.Tx) (json.RawMessage, error)) (Job, error) {
	if pin == nil {
		return Job{}, ErrInvalidInput
	}
	return s.enqueue(ctx, EnqueueInput{Owner: owner, Kind: KindFormalScoreWorkbook, ExamID: examID,
		IdempotencyKey: key, Parameters: json.RawMessage("{}")}, pin)
}

func (s *PostgresStore) enqueue(ctx context.Context, input EnqueueInput, pin func(context.Context, *sql.Tx) (json.RawMessage, error)) (Job, error) {
	if !validEnqueueInput(input) {
		return Job{}, ErrInvalidInput
	}
	ctx = db.WithTenant(ctx, input.TenantID)
	tx, err := s.database.BeginTx(ctx, nil)
	if err != nil {
		return Job{}, err
	}
	defer tx.Rollback()
	lockKey := "export-job:" + input.TenantID + ":" + input.ActorID + ":" + input.Kind + ":" + input.IdempotencyKey
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return Job{}, err
	}
	var id string
	var sameRequest bool
	err = tx.QueryRowContext(ctx, `SELECT id::text, exam_id IS NOT DISTINCT FROM NULLIF($5, '')::uuid
  AND authorization_hash=$6 AND ($8::boolean OR parameters=$7::jsonb)
FROM export_job WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND kind=$3
  AND (idempotency_key=$4 OR ($3='print_package' AND idempotency_key LIKE $4 || ':%'))
ORDER BY created_at DESC, id DESC LIMIT 1`,
		input.TenantID, input.ActorID, input.Kind, input.IdempotencyKey, input.ExamID, input.AuthorizationHash, []byte(input.Parameters), pin != nil).Scan(&id, &sameRequest)
	if err == nil && sameRequest && input.Kind == KindPrintPackage {
		old, lookupErr := getOwnedJob(ctx, tx, input.Owner, id)
		if lookupErr != nil {
			return Job{}, lookupErr
		}
		if old.Status != "expired" && old.Status != workerruntime.StatusFailed {
			return old, tx.Commit()
		}
		// 首次入队和后续接管都持原摘要的事务锁。新键保留旧终态回执，重放仍能定位最新作业。
		input.IdempotencyKey += ":" + uuid.NewString()
		err = sql.ErrNoRows
	}
	if errors.Is(err, sql.ErrNoRows) {
		if pin != nil {
			var pinErr error
			input.Parameters, pinErr = pin(ctx, tx)
			if pinErr != nil {
				return Job{}, pinErr
			}
			if !validEnqueueInput(input) {
				return Job{}, ErrInvalidInput
			}
		}
		id = uuid.NewString()
		task, err := workerruntime.CreateTaskInTx(ctx, tx, input.TenantID, input.ActorID, workerruntime.CreateTaskInput{
			TaskType: "export", QueueName: queueForKind(input.Kind), SourceType: sourceType, SourceID: id,
			Payload: map[string]any{"export_id": id}, PayloadSchemaVersion: "private-export-v1", IdempotencyKey: "export-job:" + id,
		})
		if err != nil {
			return Job{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO export_job
  (id, tenant_id, actor_id, kind, exam_id, idempotency_key, authorization_hash, parameters, task_id)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4, NULLIF($5, '')::uuid, $6, $7, $8::jsonb, $9::uuid)`,
			id, input.TenantID, input.ActorID, input.Kind, input.ExamID, input.IdempotencyKey, input.AuthorizationHash, []byte(input.Parameters), task.ID); err != nil {
			return Job{}, err
		}
	} else if err != nil {
		return Job{}, err
	} else if !sameRequest {
		return Job{}, ErrConflict
	}
	job, err := getOwnedJob(ctx, tx, input.Owner, id)
	if err != nil {
		return Job{}, err
	}
	return job, tx.Commit()
}

// Get 供状态和下载入口在核验业务权限后读取资料。不同操作者与不同授权看不到此任务。
func (s *PostgresStore) Get(ctx context.Context, owner Owner, id string) (Job, error) {
	if !validOwner(owner) || !validUUID(id) {
		return Job{}, ErrInvalidInput
	}
	return getOwnedJob(db.WithTenant(ctx, owner.TenantID), s.database, owner, id)
}

// Claim 只供进程内执行器使用。领取可跨租户，读取任务输入后切回任务所属租户。
func (s *PostgresStore) Claim(ctx context.Context, workerID string, leaseSeconds int) (*Lease, error) {
	if strings.TrimSpace(workerID) == "" {
		return nil, ErrInvalidInput
	}
	tasks, err := s.runtime.ClaimAcrossTenants(db.WithTenantMaintenance(ctx), "", workerruntime.ClaimInput{
		QueueName: s.queue, WorkerService: workerService, WorkerInstanceID: workerID, Limit: 1, LeaseSeconds: leaseSeconds,
	})
	if err != nil || len(tasks) == 0 {
		return nil, err
	}
	task := tasks[0]
	if task.TaskType != "export" || task.SourceType != sourceType {
		return nil, ErrConflict
	}
	job, err := scanJob(s.database.QueryRowContext(db.WithTenant(ctx, task.TenantID), jobQuery+`
WHERE j.tenant_id=$1::uuid AND j.id=$2::uuid AND j.task_id=$3::uuid`, task.TenantID, task.SourceID, task.ID))
	if err != nil {
		return nil, err
	}
	return &Lease{Job: job, taskID: task.ID, token: task.LeaseToken, worker: task.WorkerInstanceID}, nil
}

// Renew 延续本次尝试的租约。交接后旧 Worker 无法续租或发布产物。
func (s *PostgresStore) Renew(ctx context.Context, lease Lease, seconds int) error {
	if lease.token == "" || lease.worker == "" {
		return ErrInvalidInput
	}
	tenant := lease.Job.Owner.TenantID
	_, err := s.runtime.Heartbeat(db.WithTenant(ctx, tenant), tenant, lease.taskID, workerruntime.HeartbeatInput{
		LeaseToken: lease.token, WorkerService: workerService, WorkerInstanceID: lease.worker, LeaseSeconds: seconds,
	})
	return err
}

// Complete 校验当前租约并原子发布已上传的对象。只有同一租约、同一产物可重试提交。
func (s *PostgresStore) Complete(ctx context.Context, lease Lease, artifact Artifact) error {
	if lease.token == "" || !validArtifact(artifact) || lease.Job.Kind == KindPrintPackage && artifact.RowCount == 0 {
		return ErrInvalidInput
	}
	ctx = db.WithTenant(ctx, lease.Job.Owner.TenantID)
	tx, err := s.database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	task, err := workerruntime.LockTaskForCompletionInTx(ctx, tx, lease.Job.Owner.TenantID, lease.taskID, lease.token)
	if err != nil {
		return err
	}
	if task.TaskType != "export" || task.QueueName != queueForKind(lease.Job.Kind) || task.SourceType != sourceType || task.SourceID != lease.Job.ID {
		return ErrConflict
	}
	if task.Status == workerruntime.StatusSucceeded {
		job, err := getOwnedJob(ctx, tx, lease.Job.Owner, lease.Job.ID)
		if err != nil {
			return err
		}
		if job.Artifact == nil || *job.Artifact != artifact {
			return ErrConflict
		}
		return tx.Commit()
	}
	if _, err = workerruntime.CompleteTaskInTx(ctx, tx, task.TenantID, task.ID, workerruntime.CompleteInput{
		LeaseToken: lease.token, ResultSchemaVersion: "private-export-v1", Result: map[string]any{"file_id": artifact.FileID},
	}); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE export_job SET file_id=$4::uuid, storage_bucket=$5, sha256=$6,
  size_bytes=$7, row_count=$8, expires_at=statement_timestamp()+($9::bigint * INTERVAL '1 second')
WHERE tenant_id=$1::uuid AND id=$2::uuid AND task_id=$3::uuid AND file_id IS NULL`,
		task.TenantID, task.SourceID, task.ID, artifact.FileID, artifact.StorageBucket, artifact.SHA256, artifact.SizeBytes, artifact.RowCount, int64(retention/time.Second))
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil {
		return err
	} else if changed != 1 {
		return ErrConflict
	}
	return tx.Commit()
}

// Fail 只写受控的错误码，导出内容和提供商原始错误不进入任务表。
func (s *PostgresStore) Fail(ctx context.Context, lease Lease, retryable bool) error {
	if lease.token == "" {
		return ErrInvalidInput
	}
	_, err := s.runtime.Fail(db.WithTenant(ctx, lease.Job.Owner.TenantID), lease.Job.Owner.TenantID, lease.taskID, workerruntime.FailInput{
		LeaseToken: lease.token, Retryable: retryable, ErrorCode: "export_failed",
	})
	return err
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const jobTaskQueueSQL = `CASE WHEN j.kind='` + KindPrintPackage + `' THEN '` + printQueueName + `' ELSE '` + queueName + `' END`

const jobQuery = `SELECT j.id::text, j.tenant_id::text, j.actor_id::text, j.authorization_hash, j.kind,
  COALESCE(j.exam_id::text, ''), j.parameters, j.created_at, t.status, j.file_id::text,
  j.storage_bucket, j.sha256, j.size_bytes, j.row_count, j.expires_at,
  COALESCE(j.expires_at<=statement_timestamp(), false)
FROM export_job j JOIN agent_worker_task t ON t.tenant_id=j.tenant_id AND t.id=j.task_id
  AND t.source_type='export_job' AND t.source_id=j.id AND t.queue_name=` + jobTaskQueueSQL

func getOwnedJob(ctx context.Context, queryer rowQuerier, owner Owner, id string) (Job, error) {
	return scanJob(queryer.QueryRowContext(ctx, jobQuery+`
WHERE j.tenant_id=$1::uuid AND j.actor_id=$2::uuid AND j.id=$3::uuid AND j.authorization_hash=$4`,
		owner.TenantID, owner.ActorID, id, owner.AuthorizationHash))
}

func scanJob(row *sql.Row) (Job, error) {
	var job Job
	var fileID, bucket, checksum sql.NullString
	var size, count sql.NullInt64
	var expiry sql.NullTime
	var expired bool
	err := row.Scan(&job.ID, &job.Owner.TenantID, &job.Owner.ActorID, &job.Owner.AuthorizationHash, &job.Kind, &job.ExamID,
		&job.Parameters, &job.SnapshotAt, &job.Status, &fileID, &bucket, &checksum, &size, &count, &expiry, &expired)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	if fileID.Valid {
		job.Artifact = &Artifact{FileID: fileID.String, StorageBucket: bucket.String, SHA256: checksum.String, SizeBytes: size.Int64, RowCount: count.Int64}
		job.ExpiresAt = expiry.Time
	}
	switch job.Status {
	case workerruntime.StatusLeased:
		job.Status = workerruntime.StatusRunning
	case workerruntime.StatusSucceeded:
		if job.Artifact == nil {
			return Job{}, ErrConflict
		}
		if expired {
			job.Status = "expired"
		}
	case workerruntime.StatusDeadLetter, workerruntime.StatusCancelled:
		job.Status = workerruntime.StatusFailed
	}
	return job, nil
}

func validOwner(owner Owner) bool {
	return validUUID(owner.TenantID) && validUUID(owner.ActorID) && validSHA256(owner.AuthorizationHash)
}

func validEnqueueInput(input EnqueueInput) bool {
	params := bytes.TrimSpace(input.Parameters)
	validKind := input.Kind == KindAudit && input.ExamID == "" ||
		(input.Kind == KindExamReport || input.Kind == KindFormalScoreWorkbook || input.Kind == KindPrintPackage) && validUUID(input.ExamID)
	return validOwner(input.Owner) && validKind && len(input.IdempotencyKey) <= 128 && strings.TrimSpace(input.IdempotencyKey) != "" &&
		len(params) > 1 && len(params) <= 8192 && params[0] == '{' && json.Valid(params)
}

func validArtifact(artifact Artifact) bool {
	return validUUID(artifact.FileID) && strings.TrimSpace(artifact.StorageBucket) != "" && len(artifact.StorageBucket) <= 63 &&
		artifact.SizeBytes > 0 && artifact.RowCount >= 0 && validSHA256(artifact.SHA256)
}

func validUUID(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed != uuid.Nil && parsed.String() == value
}

func validSHA256(value string) bool {
	_, err := hex.DecodeString(value)
	return len(value) == 64 && err == nil && strings.ToLower(value) == value
}
