-- 待上传对象先登记在意图表，显式提交后才进入普通文件生命周期。
-- 记录同一租户下的任务、运行和页；即使对象回收，也保留授权及提交回执。
CREATE TABLE public.worker_file_upload_intent (
  id UUID PRIMARY KEY,
  tenant_id UUID NOT NULL REFERENCES public.tenant(id),
  run_id UUID NOT NULL,
  task_id UUID NOT NULL,
  attempt_no INTEGER NOT NULL CHECK (attempt_no > 0),
  worker_instance_id TEXT NOT NULL CHECK (worker_instance_id <> ''),
  lease_sha256 TEXT NOT NULL CHECK (lease_sha256 ~ '^[0-9a-f]{64}$'),
  school_id UUID,
  exam_id UUID NOT NULL,
  submission_id UUID NOT NULL,
  submission_page_id UUID NOT NULL,
  uploaded_by UUID NOT NULL,
  storage_bucket TEXT NOT NULL CHECK (storage_bucket <> ''),
  storage_key TEXT NOT NULL,
  content_type TEXT NOT NULL CHECK (content_type = 'image/png'),
  size_bytes BIGINT NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 5368709120),
  sha256 TEXT NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','committed','expired')),
  file_asset_id UUID,
  created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  expires_at TIMESTAMPTZ NOT NULL,
  committed_at TIMESTAMPTZ,
  cleanup_retry_after TIMESTAMPTZ,
  cleaned_at TIMESTAMPTZ,
  UNIQUE (storage_bucket,storage_key),
  FOREIGN KEY (tenant_id,submission_id,submission_page_id,run_id)
    REFERENCES public.submission_page_quality_run(tenant_id,submission_id,submission_page_id,id),
  FOREIGN KEY (tenant_id,task_id) REFERENCES public.agent_worker_task(tenant_id,id),
  FOREIGN KEY (tenant_id,exam_id) REFERENCES public.exam(tenant_id,id),
  FOREIGN KEY (tenant_id,uploaded_by) REFERENCES public.app_user(tenant_id,id),
  FOREIGN KEY (tenant_id,submission_id,file_asset_id) REFERENCES public.file_asset(tenant_id,submission_id,id),
  CHECK (storage_key = 'tenant/' || tenant_id::text || '/worker-upload/' || id::text || '.png'),
  CHECK ((status='committed') = (file_asset_id IS NOT NULL AND committed_at IS NOT NULL)),
  CHECK ((file_asset_id IS NULL) = (committed_at IS NULL)),
  CHECK ((cleaned_at IS NULL AND cleanup_retry_after IS NULL) OR status='expired' OR (status='committed' AND file_asset_id<>id))
);

-- 同一尝试只保留一个有效对象键或提交回执。失效或并行去重的对象在截止后另行回收。
CREATE UNIQUE INDEX idx_worker_file_upload_live_attempt
  ON public.worker_file_upload_intent (tenant_id,task_id,attempt_no) WHERE status<>'expired';
CREATE INDEX idx_worker_file_upload_cleanup
  ON public.worker_file_upload_intent (storage_bucket,expires_at,id)
  WHERE cleaned_at IS NULL AND (status<>'committed' OR file_asset_id<>id);

ALTER TABLE public.worker_file_upload_intent ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.worker_file_upload_intent FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.worker_file_upload_intent FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
GRANT SELECT, INSERT, UPDATE ON public.worker_file_upload_intent TO edugrade_tenant_runtime;

