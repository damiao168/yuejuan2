-- 先停止旧网关和 Worker。旧实例仍会直接领取业务表中的任务，不能与新队列同时运行。
-- 存量等待任务保留执行时间和已用尝试次数。处理中断时无法确认模型是否已计费，不能自动重放。
SET LOCAL edugrade.tenant_id = 'maintenance';

ALTER TABLE agent_worker_task
  DROP CONSTRAINT chk_agent_worker_task_type,
  ADD CONSTRAINT chk_agent_worker_task_type CHECK (task_type IN (
    'ocr', 'layout', 'preprocess', 'image_quality', 'ai_grade', 'evidence_verify',
    'report_generate', 'export', 'desktop_sync', 'capture_file_decode',
    'page_registration', 'answer_segment_crop', 'page_registration_correction_preview',
    'omr_extract', 'paper_parse', 'paper_formula', 'page_template_match', 'rubric_draft'
  ));

-- 行锁协调各副本的占位。运行或取消中的任务独占一个槽，本地模型只能使用槽 1。
-- 槽表没有租户数据，只有维护上下文能取锁；业务事务在结算时清除任务占位。
CREATE TABLE rubric_draft_execution_slot (
  slot SMALLINT PRIMARY KEY CHECK (slot BETWEEN 1 AND 5)
);

INSERT INTO rubric_draft_execution_slot(slot) VALUES (1), (2), (3), (4), (5);

ALTER TABLE rubric_draft_execution_slot ENABLE ROW LEVEL SECURITY;
ALTER TABLE rubric_draft_execution_slot FORCE ROW LEVEL SECURITY;
CREATE POLICY rubric_draft_execution_slot_maintenance ON rubric_draft_execution_slot
  USING (current_setting('edugrade.tenant_id', true) = 'maintenance')
  WITH CHECK (current_setting('edugrade.tenant_id', true) = 'maintenance');

REVOKE INSERT, UPDATE, DELETE ON rubric_draft_execution_slot FROM edugrade_tenant_runtime;
GRANT SELECT, UPDATE (slot) ON rubric_draft_execution_slot TO edugrade_tenant_runtime;

ALTER TABLE question_rubric_draft_job
  ADD COLUMN execution_slot SMALLINT UNIQUE,
  ADD CONSTRAINT question_rubric_draft_job_execution_slot_check CHECK (
    execution_slot IS NULL OR (
      status IN ('running', 'cancelling')
      AND execution_slot BETWEEN 1 AND 5
      AND (NOT local_model OR execution_slot = 1)
    )
  );

-- 保留学科和父场次归档的只读边界。已结束的历史任务继续由原记录提供查询和回执。
UPDATE question_rubric_draft_job AS job
SET status = CASE WHEN job.status = 'cancelling' THEN 'cancelled' ELSE 'failed' END,
    payload = jsonb_set(
      jsonb_set(job.payload - ARRAY['LeaseToken','LeaseUntil'], '{Job,result}', 'null'::jsonb),
      '{Job,error}',
      to_jsonb('升级中断了执行，上次调用可能已计费，请核对后手动重试'::text)
    ),
    lease_token = '',
    lease_until = NULL,
    updated_at = now()
FROM exam AS e
LEFT JOIN exam_session AS parent ON parent.tenant_id = e.tenant_id AND parent.id = e.exam_session_id
WHERE e.tenant_id = job.tenant_id AND e.id = job.exam_id
  AND job.status IN ('running', 'cancelling')
  AND e.archived_at IS NULL AND e.status <> 'archived'
  AND COALESCE(parent.archived_at IS NULL AND parent.status <> 'archived', true);

-- 统一队列只存放归档检查所需的考试 ID，题目内容和建议继续放在原租户表内。
INSERT INTO agent_worker_task (
  tenant_id, task_type, queue_name, source_type, source_id, payload, payload_schema_version,
  idempotency_key, max_attempts, attempt_count, retry_backoff_seconds, not_before,
  created_by, created_at, updated_at
)
SELECT job.tenant_id, 'rubric_draft', 'rubric-draft', 'question_rubric_draft_job', job.id,
  jsonb_build_object('exam_id', job.exam_id), 'rubric-draft.v1',
  'rubric-draft:' || job.id::text, 3, COALESCE((job.payload #>> '{Job,attempt}')::int, 0), 5,
  job.available_at, creator.id, job.created_at, job.updated_at
FROM question_rubric_draft_job AS job
JOIN exam AS e ON e.tenant_id = job.tenant_id AND e.id = job.exam_id
LEFT JOIN exam_session AS parent ON parent.tenant_id = e.tenant_id AND parent.id = e.exam_session_id
LEFT JOIN app_user AS creator ON creator.tenant_id = job.tenant_id AND creator.id = job.actor_id
WHERE job.status = 'queued' AND e.deleted_at IS NULL
  AND e.archived_at IS NULL AND e.status <> 'archived'
  AND COALESCE(parent.archived_at IS NULL AND parent.status <> 'archived', true);
