-- 审计和考试报表共用任务元数据。旧 CSV 路由及历史收据仍按原格式读取。
-- Worker Runtime 持有租约，来源表与任务同事务提交。各次上传使用独立对象键，过期租约无法发布产物。
CREATE TABLE export_job (
  id UUID PRIMARY KEY,
  tenant_id UUID NOT NULL REFERENCES tenant(id),
  actor_id UUID NOT NULL,
  kind TEXT NOT NULL,
  exam_id UUID,
  idempotency_key TEXT NOT NULL,
  authorization_hash TEXT NOT NULL,
  parameters JSONB NOT NULL,
  task_id UUID NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
  file_id UUID,
  storage_bucket TEXT,
  sha256 TEXT,
  size_bytes BIGINT,
  row_count BIGINT,
  expires_at TIMESTAMPTZ,
  UNIQUE (tenant_id, actor_id, kind, idempotency_key),
  UNIQUE (tenant_id, task_id),
  FOREIGN KEY (tenant_id, actor_id) REFERENCES app_user(tenant_id, id),
  FOREIGN KEY (tenant_id, exam_id) REFERENCES exam(tenant_id, id),
  FOREIGN KEY (tenant_id, task_id) REFERENCES agent_worker_task(tenant_id, id),
  CHECK ((kind='audit' AND exam_id IS NULL) OR (kind='exam_report' AND exam_id IS NOT NULL)),
  CHECK (length(idempotency_key) BETWEEN 1 AND 128 AND authorization_hash ~ '^[0-9a-f]{64}$'),
  CHECK (jsonb_typeof(parameters)='object' AND octet_length(parameters::text) <= 16384),
  CHECK (num_nonnulls(file_id, storage_bucket, sha256, size_bytes, row_count, expires_at) IN (0, 6)),
  CHECK (length(storage_bucket) BETWEEN 1 AND 63 AND sha256 ~ '^[0-9a-f]{64}$'
    AND size_bytes > 0 AND row_count >= 0 AND expires_at > created_at)
);

ALTER TABLE export_job ENABLE ROW LEVEL SECURITY;
ALTER TABLE export_job FORCE ROW LEVEL SECURITY;
CREATE POLICY export_job_tenant ON export_job
  FOR ALL USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));
GRANT SELECT, INSERT, UPDATE ON export_job TO edugrade_tenant_runtime;
