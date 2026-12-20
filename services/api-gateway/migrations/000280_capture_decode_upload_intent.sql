-- PDF 解码时尚无答卷或答卷页。每条意图只登记一个待上传的源文件页，owner 取 capture_file_id。
-- 旧代理上传和图像质检意图继续读取原表。此迁移不依据存量任务补建意图。
CREATE TABLE public.capture_decode_upload_intent (
  id UUID PRIMARY KEY,
  tenant_id UUID NOT NULL REFERENCES public.tenant(id),
  capture_file_id UUID NOT NULL,
  task_id UUID NOT NULL,
  attempt_no INTEGER NOT NULL CHECK (attempt_no > 0),
  page_no INTEGER NOT NULL CHECK (page_no BETWEEN 1 AND 500),
  generation INTEGER NOT NULL CHECK (generation > 0),
  worker_instance_id TEXT NOT NULL CHECK (btrim(worker_instance_id) <> ''),
  lease_sha256 TEXT NOT NULL CHECK (lease_sha256 ~ '^[0-9a-f]{64}$'),
  school_id UUID NOT NULL,
  exam_id UUID NOT NULL,
  uploaded_by UUID NOT NULL,
  storage_bucket TEXT NOT NULL CHECK (length(btrim(storage_bucket)) BETWEEN 1 AND 63),
  storage_key TEXT NOT NULL,
  content_type TEXT NOT NULL DEFAULT 'image/png' CHECK (content_type = 'image/png'),
  size_bytes BIGINT NOT NULL CHECK (size_bytes BETWEEN 1 AND 5368709120),
  sha256 TEXT NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  width INTEGER NOT NULL CHECK (width > 0),
  height INTEGER NOT NULL CHECK (height > 0),
  status TEXT NOT NULL DEFAULT 'pending',
  file_asset_id UUID,
  created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  expires_at TIMESTAMPTZ NOT NULL,
  verified_at TIMESTAMPTZ,
  committed_at TIMESTAMPTZ,
  expired_at TIMESTAMPTZ,
  cleanup_retry_after TIMESTAMPTZ,
  cleaned_at TIMESTAMPTZ,
  CONSTRAINT uq_capture_decode_upload_slot_generation UNIQUE (tenant_id,task_id,attempt_no,page_no,generation),
  CONSTRAINT uq_capture_decode_upload_object UNIQUE (storage_bucket,storage_key),
  CONSTRAINT fk_capture_decode_upload_source FOREIGN KEY (tenant_id,capture_file_id) REFERENCES public.capture_file(tenant_id,id),
  -- 使用持久任务作为外键。维护任务可以先清理旧尝试行，意图仍须保留对象键、尝试号及租约摘要。
  -- 文件类型、冻结页数上限、任务来源及活动租约由签发、确认和结果事务持锁核对。
  CONSTRAINT fk_capture_decode_upload_task FOREIGN KEY (tenant_id,task_id) REFERENCES public.agent_worker_task(tenant_id,id),
  CONSTRAINT fk_capture_decode_upload_school FOREIGN KEY (tenant_id,school_id) REFERENCES public.school(tenant_id,id),
  CONSTRAINT fk_capture_decode_upload_exam FOREIGN KEY (tenant_id,exam_id) REFERENCES public.exam(tenant_id,id),
  CONSTRAINT fk_capture_decode_upload_actor FOREIGN KEY (tenant_id,uploaded_by) REFERENCES public.app_user(tenant_id,id),
  CONSTRAINT fk_capture_decode_upload_asset FOREIGN KEY (tenant_id,file_asset_id) REFERENCES public.file_asset(tenant_id,id),
  CONSTRAINT chk_capture_decode_upload_key CHECK (storage_key = 'tenant/' || tenant_id::text || '/capture-worker-upload/' || id::text || '.png'),
  CONSTRAINT chk_capture_decode_upload_times CHECK (
    expires_at > created_at
    AND (verified_at IS NULL OR verified_at >= created_at)
    AND (committed_at IS NULL OR committed_at >= verified_at)
    AND (expired_at IS NULL OR expired_at >= COALESCE(verified_at,created_at))
    AND (cleaned_at IS NULL OR cleaned_at >= expires_at)
  ),
  -- 对象通过校验后仍不产生普通资产。结果事务提交时一起登记已激活或复用的资产。
  CONSTRAINT chk_capture_decode_upload_status CHECK (
    (status = 'pending' AND verified_at IS NULL AND committed_at IS NULL AND expired_at IS NULL AND file_asset_id IS NULL)
    OR (status = 'verified' AND verified_at IS NOT NULL AND committed_at IS NULL AND expired_at IS NULL AND file_asset_id IS NULL)
    OR (status = 'committed' AND verified_at IS NOT NULL AND committed_at IS NOT NULL AND expired_at IS NULL AND file_asset_id IS NOT NULL)
    OR (status = 'expired' AND expired_at IS NOT NULL AND committed_at IS NULL AND file_asset_id IS NULL)
  ),
  -- 同一文件的不同页可以复用同一资产。只有失效对象或去重后未被采用的本键可登记回收。
  CONSTRAINT chk_capture_decode_upload_cleanup CHECK (
    (cleaned_at IS NULL AND cleanup_retry_after IS NULL) OR status = 'expired' OR (status = 'committed' AND file_asset_id <> id)
  )
);

-- 过期代保留键的历史。仍有效的 pending、verified 或 committed 同一尝试只占一个页号。
CREATE UNIQUE INDEX idx_capture_decode_upload_live_slot
  ON public.capture_decode_upload_intent (tenant_id,task_id,attempt_no,page_no) WHERE status <> 'expired';
CREATE INDEX idx_capture_decode_upload_cleanup
  ON public.capture_decode_upload_intent (storage_bucket,expires_at,id)
  WHERE cleaned_at IS NULL AND (status <> 'committed' OR file_asset_id <> id);
CREATE INDEX idx_capture_decode_upload_source ON public.capture_decode_upload_intent (tenant_id,capture_file_id);
CREATE INDEX idx_capture_decode_upload_school ON public.capture_decode_upload_intent (tenant_id,school_id);
CREATE INDEX idx_capture_decode_upload_exam ON public.capture_decode_upload_intent (tenant_id,exam_id);
CREATE INDEX idx_capture_decode_upload_actor ON public.capture_decode_upload_intent (tenant_id,uploaded_by);
CREATE INDEX idx_capture_decode_upload_asset ON public.capture_decode_upload_intent (tenant_id,file_asset_id);

ALTER TABLE public.capture_decode_upload_intent ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.capture_decode_upload_intent FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.capture_decode_upload_intent FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 运行角色只能创建待上传代并写状态，重签不得覆盖早前的签名截止、对象键或来源凭据。
REVOKE INSERT, UPDATE, DELETE ON public.capture_decode_upload_intent FROM edugrade_tenant_runtime;
GRANT SELECT ON public.capture_decode_upload_intent TO edugrade_tenant_runtime;
GRANT INSERT (id,tenant_id,capture_file_id,task_id,attempt_no,page_no,generation,worker_instance_id,lease_sha256,
  school_id,exam_id,uploaded_by,storage_bucket,storage_key,content_type,size_bytes,sha256,width,height,expires_at)
  ON public.capture_decode_upload_intent TO edugrade_tenant_runtime;
GRANT UPDATE (status,file_asset_id,verified_at,committed_at,expired_at,cleanup_retry_after,cleaned_at)
  ON public.capture_decode_upload_intent TO edugrade_tenant_runtime;
