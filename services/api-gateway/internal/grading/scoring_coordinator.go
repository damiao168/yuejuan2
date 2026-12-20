package grading

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"edugrade-enterprise/services/api-gateway/internal/db"
	"edugrade-enterprise/services/api-gateway/internal/safego"
	"edugrade-enterprise/services/api-gateway/internal/workerruntime"
	"github.com/google/uuid"
)

const scoringEnqueueTimeout = 15 * time.Second

// ScoringCoordinator 消费持久观察任务，并扫描已满足依赖的条目。浏览器退出不影响接续。
// 租约保护来源提交；供应商若没有幂等回执，网络断开仍可能产生未知外部调用，不能承诺恰好调用一次。
type ScoringCoordinator struct {
	store       *PostgresStore
	runtime     workerruntime.Store
	images      ScoringImageExecutor
	instanceID  string
	timeout     time.Duration
	reportPanic safego.Reporter
}

// NewScoringCoordinator 仅组装执行器；Run 需由维护上下文调用，单题来源操作仍限定任务租户。
func NewScoringCoordinator(store *PostgresStore, runtime workerruntime.Store, images ScoringImageExecutor, timeout time.Duration) *ScoringCoordinator {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	return &ScoringCoordinator{store: store, runtime: runtime, images: images, instanceID: uuid.NewString(), timeout: timeout}
}

func (c *ScoringCoordinator) WithPanicReporter(report safego.Reporter) *ScoringCoordinator {
	c.reportPanic = report
	return c
}

// Run 在进程生命周期内恢复队列和依赖，观察任务中等待模型时也能接续取消。
func (c *ScoringCoordinator) Run(ctx context.Context, onError func(error)) {
	// 模型调用可能持续数分钟。取消轮询独立于调用，才能及时撤销持久租约。
	ctx, stop := context.WithCancel(ctx)
	cancellationsDone := safego.Go(ctx, c.reportPanic, "scoring_coordinator", func(ctx context.Context) error {
		// 取消轮询若意外退出，评分轮询也必须停下，由外层工作进程恢复两个循环。
		defer stop()
		var after pendingScoringCancellation
		c.pollScoring(ctx, func(ctx context.Context) error {
			next, err := c.resumeScoringCancellations(ctx, after)
			after = next
			return err
		}, onError)
		return nil
	})
	defer func() {
		stop()
		<-cancellationsDone
	}()
	c.pollScoring(ctx, c.runScoringOnce, onError)
}

func (c *ScoringCoordinator) pollScoring(ctx context.Context, run func(context.Context) error, onError func(error)) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		err := safego.Run(ctx, c.reportPanic, "scoring_coordinator", func() error { return run(ctx) })
		if err != nil && ctx.Err() == nil && onError != nil {
			// 报错回调自身出错时只记录异常，仍保留下一轮重试机会。
			_ = safego.Run(ctx, c.reportPanic, "scoring_coordinator", func() error {
				onError(err)
				return nil
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce 接续遗留取消，并执行一轮观察与依赖恢复。测试可不启动常驻轮询。
func (c *ScoringCoordinator) RunOnce(ctx context.Context) error {
	if c == nil || c.store == nil || c.runtime == nil || c.images == nil {
		return ErrInvalidInput
	}
	_, err := c.resumeScoringCancellations(ctx, pendingScoringCancellation{})
	return errors.Join(err, c.runScoringOnce(ctx))
}

func (c *ScoringCoordinator) runScoringOnce(ctx context.Context) error {
	if c == nil || c.store == nil || c.runtime == nil || c.images == nil {
		return ErrInvalidInput
	}
	tasks, err := c.runtime.ClaimAcrossTenants(ctx, "", workerruntime.ClaimInput{QueueName: scoringCoordinatorQueue, WorkerService: "api-gateway-scoring", WorkerInstanceID: c.instanceID, Limit: 1, LeaseSeconds: int(c.timeout.Seconds()) + 60})
	if err != nil {
		return err
	}
	var first error
	for _, task := range tasks {
		if err = c.observe(ctx, task); err != nil {
			first = err
		}
	}
	if err = c.resumePending(ctx); first == nil {
		first = err
	}
	return first
}

func (c *ScoringCoordinator) observe(ctx context.Context, task workerruntime.Task) error {
	// 跨校领取后，以持久任务所属租户读取输入、续租和提交成功或失败回执。
	ctx = db.WithTenant(ctx, task.TenantID)
	input, runID, actorID, err := c.store.loadScoringObservationInput(ctx, task)
	if err != nil {
		return c.fail(ctx, task, err)
	}
	raw, err := c.observeImage(ctx, task, input)
	// 心跳已停止后再提交，避免完成后续租触发伪失败；存储仍重新检查有效租约和输入版本。
	if err == nil {
		err = c.store.completeScoringObservation(ctx, task, input, runID, actorID, raw)
	}
	if err != nil {
		return c.fail(ctx, task, err)
	}
	return nil
}

func (c *ScoringCoordinator) observeImage(ctx context.Context, task workerruntime.Task, input ScoringObservationInput) (json.RawMessage, error) {
	executionCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	heartbeatCtx, stopHeartbeat := context.WithCancel(executionCtx)
	done := safego.Go(heartbeatCtx, c.reportPanic, "scoring_coordinator", func(ctx context.Context) error {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				_, err := c.runtime.Heartbeat(ctx, task.TenantID, task.ID, workerruntime.HeartbeatInput{LeaseToken: task.LeaseToken, WorkerService: "api-gateway-scoring", WorkerInstanceID: c.instanceID, State: workerruntime.StatusRunning, LeaseSeconds: int(c.timeout.Seconds()) + 60})
				if err != nil {
					return err
				}
			}
		}
	}, func(err error) {
		if err != nil {
			cancel()
		}
	})
	stopAndWait := func() error {
		stopHeartbeat()
		return <-done
	}
	defer stopAndWait()
	var raw json.RawMessage
	err := safego.Run(executionCtx, c.reportPanic, "scoring_coordinator", func() error {
		var observeErr error
		raw, observeErr = c.images.Observe(executionCtx, task.TenantID, input)
		return observeErr
	})
	heartbeatErr := stopAndWait()
	// 等待心跳退出后才能读取原因；模型返回的取消错误不能掩盖可能已计费的 panic。
	if errors.Is(heartbeatErr, safego.ErrPanic) {
		err = errors.Join(err, heartbeatErr)
	}
	return raw, err
}

func scoringExecutionFailure(err error) (string, bool) {
	// panic 优先于供应商的可重试分类，合并错误中的取消包装也不能触发自动重放。
	if errors.Is(err, safego.ErrPanic) {
		return "observation_execution_failed", false
	}
	var classified interface{ ScoringFailure() (string, bool) }
	if errors.As(err, &classified) {
		return classified.ScoringFailure()
	}
	switch {
	case errors.Is(err, ErrInvalidInput):
		return "observation_contract_invalid", false
	case errors.Is(err, ErrRevisionConflict):
		return "input_version_changed", false
	case errors.Is(err, ErrInvalidTransition):
		return "scoring_run_inactive", false
	default:
		return "observation_temporarily_unavailable", true
	}
}

func (c *ScoringCoordinator) fail(ctx context.Context, task workerruntime.Task, cause error) error {
	code, retryable := scoringExecutionFailure(cause)
	tx, err := c.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	runID, _ := task.Payload["scoring_run_id"].(string)
	if runID != "" {
		// 失败、完成和取消均先锁父运行，再锁 runtime，避免取消与失败互相等待。
		var runStatus string
		if err = tx.QueryRowContext(ctx, `SELECT status FROM scoring_run WHERE tenant_id=$1::uuid AND id=$2::uuid FOR UPDATE`, task.TenantID, runID).Scan(&runStatus); err != nil {
			return err
		}
	}
	failed, err := workerruntime.FailTaskInTx(ctx, tx, task.TenantID, task.ID, workerruntime.FailInput{LeaseToken: task.LeaseToken, Retryable: retryable, ErrorCode: code})
	if err != nil {
		return err
	}
	status, next := "failed", "retry"
	if failed.Status == workerruntime.StatusQueued {
		status = "retry_wait"
		next = "wait"
	} else if !retryable {
		status = "blocked"
		next = "check_configuration"
	}
	if code == "input_version_changed" {
		status = "superseded"
		next = "restart_scoring"
	}
	if code == "scoring_run_inactive" {
		status = "cancelled"
		next = "none"
	}
	_, err = tx.ExecContext(ctx, `UPDATE scoring_run_item SET processing_status=$3,reason_code=$4,retryable=$5,next_action=$6,revision=revision+1,updated_at=now() WHERE tenant_id=$1::uuid AND observation_task_id=$2::uuid AND observation_json IS NULL AND processing_status NOT IN ('cancelled','superseded')`, task.TenantID, task.ID, status, code, retryable, next)
	if err != nil {
		return err
	}
	if runID != "" {
		if _, err = c.store.refreshScoringRunTx(ctx, tx, task.TenantID, runID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return fmt.Errorf("scoring observation %s: %w", task.ID, cause)
}

type pendingScoringItem struct {
	tenantID, runID, segmentID, inputID, cropHash, snapshotID, actorID, route string
	processingStatus                                                          string
	observation                                                               json.RawMessage
}

// 成功建议或已阻塞条目缺正式任务时也进入恢复扫描；阻塞条目只补人工队列，不重试模型。
func (c *ScoringCoordinator) resumePending(ctx context.Context) error {
	rows, err := c.store.db.QueryContext(ctx, `SELECT item.tenant_id::text,item.scoring_run_id::text,item.answer_segment_id::text,item.input_version_id::text,iv.crop_sha256,item.assessment_snapshot_id::text,sr.started_by::text,item.route,item.processing_status,item.observation_json FROM scoring_run_item item JOIN scoring_run sr ON sr.tenant_id=item.tenant_id AND sr.id=item.scoring_run_id JOIN answer_input_version iv ON iv.tenant_id=item.tenant_id AND iv.id=item.input_version_id WHERE sr.deleted_at IS NULL AND sr.status IN ('queued','processing','needs_review','failed','completed') AND ((item.route IN ('observe_rule','rule_input','image_ai') AND item.processing_status IN ('waiting_dependency','queued','running','retry_wait')) OR (item.route='image_ai' AND item.processing_status='succeeded' AND item.decision_status='suggestion_ready' AND sr.status<>'completed' AND NOT EXISTS(SELECT 1 FROM review_task rt WHERE rt.tenant_id=item.tenant_id AND rt.answer_segment_id=item.answer_segment_id AND rt.deleted_at IS NULL AND rt.status IN ('pending','assigned','in_progress','returned','submitted','completed'))) OR (item.route IN ('observe_rule','rule_input','image_ai') AND item.processing_status='blocked' AND sr.status<>'completed' AND NOT EXISTS(SELECT 1 FROM review_task rt WHERE rt.tenant_id=item.tenant_id AND rt.answer_segment_id=item.answer_segment_id AND rt.deleted_at IS NULL AND rt.status IN ('pending','assigned','in_progress','returned','submitted','completed'))) OR (item.decision_status<>'human_confirmed' AND EXISTS(SELECT 1 FROM question_grade g WHERE g.tenant_id=item.tenant_id AND g.answer_segment_id=item.answer_segment_id AND g.source='human' AND g.is_current AND g.deleted_at IS NULL))) ORDER BY item.updated_at LIMIT 100`)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []pendingScoringItem{}
	for rows.Next() {
		var item pendingScoringItem
		var raw []byte
		if err = rows.Scan(&item.tenantID, &item.runID, &item.segmentID, &item.inputID, &item.cropHash, &item.snapshotID, &item.actorID, &item.route, &item.processingStatus, &raw); err != nil {
			rows.Close()
			return err
		}
		item.observation = raw
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var first error
	for _, item := range items {
		// 仅候选扫描使用维护范围。本轮恢复及其入队事务不能看到其他学校的数据。
		itemCtx := db.WithTenant(ctx, item.tenantID)
		// 入队需独立读取模型配置并借用共享池。它依靠既有父运行、条目锁和任务回执去重。
		// blocked 只补人工任务，保留原失败原因，不重新调用入队器。
		if item.processingStatus != "blocked" && item.route == scoringRouteImageAI && len(item.observation) > 0 {
			err = c.scheduleAI(itemCtx, item)
			if err != nil && first == nil {
				first = err
			}
		}
		err = c.store.withScoringRecoveryLock(itemCtx, item.tenantID, item.runID, func(store *PostgresStore) error {
			var processErr error
			if item.processingStatus != "blocked" && (item.route == scoringRouteRuleInput || item.route == scoringRouteObserveRule && len(item.observation) > 0) {
				processErr = store.ProcessRuleCandidates(itemCtx, item.tenantID, item.runID, item.actorID, NewEngine())
			}
			_, refreshErr := store.RefreshScoringRun(itemCtx, item.tenantID, item.runID)
			return errors.Join(processErr, refreshErr)
		})
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (c *ScoringCoordinator) scheduleAI(ctx context.Context, item pendingScoringItem) error {
	// 下游入队事务负责串行化并关联任务，预检结束便释放连接。入队不执行模型，超时后下一轮恢复扫描会重试。
	ctx, cancel := context.WithTimeout(ctx, scoringEnqueueTimeout)
	defer cancel()
	var revision int64
	err := c.store.db.QueryRowContext(ctx, `
SELECT item.revision
FROM scoring_run_item item
JOIN scoring_run sr ON sr.tenant_id=item.tenant_id AND sr.id=item.scoring_run_id
WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND item.answer_segment_id=$3::uuid
  AND item.input_version_id=$4::uuid AND item.assessment_snapshot_id=$5::uuid AND item.observation_json=$6::jsonb
  AND sr.deleted_at IS NULL AND sr.status NOT IN ('cancelling','cancelled')
  AND item.route='image_ai' AND item.subjective_run_id IS NULL
  AND item.processing_status IN ('waiting_dependency','queued','running','retry_wait')
`, item.tenantID, item.runID, item.segmentID, item.inputID, item.snapshotID, string(item.observation)).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	runID, taskID, err := c.images.Schedule(ctx, item.tenantID, item.actorID, ScoringAIInput{ScoringRunID: item.runID, SegmentID: item.segmentID, InputVersionID: item.inputID, CropSHA256: item.cropHash, AssessmentSnapshotID: item.snapshotID, IdempotencyKey: "scoring-ai:" + item.runID + ":" + item.segmentID + ":" + item.inputID, Observation: item.observation})
	if err != nil {
		code, retryable := scoringExecutionFailure(err)
		if !retryable {
			if updateErr := c.store.blockAIEnqueue(ctx, item, revision, code); updateErr != nil {
				return updateErr
			}
		}
		return err
	}
	if runID == "" || taskID == "" {
		return ErrInvalidInput
	}
	return nil
}

func (s *PostgresStore) blockAIEnqueue(ctx context.Context, item pendingScoringItem, revision int64, code string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 和取消、入队使用同一父运行锁顺序。迟到的配置错误只能标记预检时仍有效的条目版本。
	var active bool
	err = tx.QueryRowContext(ctx, `
SELECT status NOT IN ('cancelling','cancelled') FROM scoring_run
WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE
`, item.tenantID, item.runID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || !active {
		return err
	}
	_, err = tx.ExecContext(ctx, `
UPDATE scoring_run_item item
SET processing_status='blocked',reason_code=$7,next_action='check_configuration',
    retryable=false,revision=item.revision+1,updated_at=now()
FROM answer_input_version iv, answer_segment seg
WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND item.answer_segment_id=$3::uuid
  AND item.input_version_id=$4::uuid AND item.assessment_snapshot_id=$5::uuid AND item.revision=$6
  AND item.route='image_ai' AND item.subjective_run_id IS NULL
  AND item.processing_status IN ('waiting_dependency','queued','running','retry_wait')
  AND iv.tenant_id=item.tenant_id AND iv.id=item.input_version_id
  AND seg.tenant_id=item.tenant_id AND seg.id=item.answer_segment_id AND seg.deleted_at IS NULL
  AND seg.crop_sha256=iv.crop_sha256 AND seg.crop_file_asset_id=iv.crop_file_asset_id
  AND seg.registration_run_id IS NOT DISTINCT FROM iv.registration_run_id
`, item.tenantID, item.runID, item.segmentID, item.inputID, item.snapshotID, revision, code)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ResumeScoringRun 只唤醒当前冻结计划，不把新规则混入旧运行；失败重排另由显式 retry 命令负责。
func (s *PostgresStore) ResumeScoringRun(ctx context.Context, tenantID, runID string, retryFailed bool) (ScoringRun, int, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ScoringRun{}, 0, 0, err
	}
	defer tx.Rollback()
	run, err := scanScoringRun(tx.QueryRowContext(ctx, scoringRunSelect+` WHERE tenant_id=$1::uuid AND id=$2::uuid AND deleted_at IS NULL FOR UPDATE`, tenantID, runID))
	if err != nil {
		return run, 0, 0, err
	}
	if run.Status == "cancelling" || run.Status == "cancelled" {
		return run, 0, 0, ErrInvalidTransition
	}
	requeued, skipped := 0, 0
	{
		// 显式 resume 可在配置修正后唤醒 blocked；普通失败仅由 retry-failed 重排，成功任务不重建。
		rows, queryErr := tx.QueryContext(ctx, `SELECT DISTINCT wt.id::text FROM scoring_run_item item JOIN agent_worker_task wt ON wt.tenant_id=item.tenant_id AND wt.id=item.runtime_task_id JOIN answer_input_version iv ON iv.tenant_id=item.tenant_id AND iv.id=item.input_version_id JOIN answer_segment seg ON seg.tenant_id=item.tenant_id AND seg.id=item.answer_segment_id WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND item.route IN ('observe_rule','image_ai') AND item.processing_status IN ('failed','blocked') AND ($3 OR item.processing_status='blocked') AND wt.status IN ('failed','dead_letter') AND seg.deleted_at IS NULL AND seg.crop_sha256=iv.crop_sha256 AND seg.crop_file_asset_id=iv.crop_file_asset_id AND seg.registration_run_id IS NOT DISTINCT FROM iv.registration_run_id AND NOT EXISTS(SELECT 1 FROM question_grade g WHERE g.tenant_id=item.tenant_id AND g.answer_segment_id=item.answer_segment_id AND g.source='human' AND g.is_current AND g.deleted_at IS NULL)`, tenantID, runID, retryFailed)
		if queryErr != nil {
			return run, 0, 0, queryErr
		}
		defer rows.Close()
		ids := []string{}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return run, 0, 0, err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return run, 0, 0, err
		}
		for _, id := range ids {
			if _, err = workerruntime.RequeueTaskInTx(ctx, tx, tenantID, id); err != nil {
				return run, 0, 0, err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE subjective_grading_run ai SET status='queued',error_code='',completed_at=NULL,updated_at=now() FROM scoring_run_item item WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND item.runtime_task_id=$3::uuid AND ai.tenant_id=item.tenant_id AND ai.id=item.subjective_run_id AND ai.status IN ('failed','conflict') AND NOT EXISTS(SELECT 1 FROM question_grade g WHERE g.tenant_id=item.tenant_id AND g.answer_segment_id=item.answer_segment_id AND g.source='human' AND g.is_current AND g.deleted_at IS NULL)`, tenantID, runID, id); err != nil {
				return run, 0, 0, err
			}
			requeued++
		}
	}
	// 原始 crop 不再相同时要求建立新计划，不重新观察旧输入。
	_, err = tx.ExecContext(ctx, `UPDATE scoring_run_item item SET processing_status='superseded',reason_code='input_version_changed',next_action='restart_scoring',revision=item.revision+1,updated_at=now() FROM answer_input_version iv,answer_segment seg WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND iv.tenant_id=item.tenant_id AND iv.id=item.input_version_id AND seg.tenant_id=item.tenant_id AND seg.id=item.answer_segment_id AND (seg.deleted_at IS NOT NULL OR seg.crop_sha256<>iv.crop_sha256 OR seg.crop_file_asset_id<>iv.crop_file_asset_id OR seg.registration_run_id IS DISTINCT FROM iv.registration_run_id) AND item.processing_status NOT IN ('succeeded','cancelled','superseded')`, tenantID, runID)
	if err != nil {
		return run, 0, 0, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE scoring_run_item SET processing_status='waiting_dependency',reason_code='',next_action='wait',retryable=false,revision=revision+1,updated_at=now() WHERE tenant_id=$1::uuid AND scoring_run_id=$2::uuid AND processing_status='blocked' AND observation_json IS NOT NULL AND subjective_run_id IS NULL`, tenantID, runID)
	if err != nil {
		return run, 0, 0, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE scoring_run_item item SET processing_status=CASE WHEN item.observation_json IS NOT NULL AND item.subjective_run_id IS NULL THEN 'waiting_dependency' ELSE 'queued' END,reason_code='',next_action='wait',retryable=false,revision=item.revision+1,updated_at=now() FROM agent_worker_task wt WHERE item.tenant_id=$1::uuid AND item.scoring_run_id=$2::uuid AND wt.tenant_id=item.tenant_id AND wt.id=item.runtime_task_id AND wt.status='queued' AND item.processing_status IN ('failed','blocked','retry_wait')`, tenantID, runID)
	if err != nil {
		return run, 0, 0, err
	}
	if err = tx.Commit(); err != nil {
		return run, 0, 0, err
	}
	run, err = s.RefreshScoringRun(ctx, tenantID, runID)
	return run, requeued, skipped, err
}
