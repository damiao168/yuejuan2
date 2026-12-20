-- 配准整页、逐题和共享评分组分别保留上传意图。正式资产的 owner 取配准运行，各槽位使用各自的对象键。
-- 旧代理产物保留原记录。此迁移不从存量运行推导直传意图。
CREATE TABLE public.registration_upload_intent (
  id UUID PRIMARY KEY,
  tenant_id UUID NOT NULL REFERENCES public.tenant(id),
  registration_run_id UUID NOT NULL,
  task_id UUID NOT NULL,
  attempt_no INTEGER NOT NULL CHECK (attempt_no > 0),
  slot_kind TEXT NOT NULL,
  slot_key TEXT NOT NULL,
  generation INTEGER NOT NULL CHECK (generation > 0),
  worker_instance_id TEXT NOT NULL CHECK (btrim(worker_instance_id) <> ''),
  lease_sha256 TEXT NOT NULL CHECK (lease_sha256 ~ '^[0-9a-f]{64}$'),
  school_id UUID NOT NULL,
  exam_id UUID NOT NULL,
  submission_id UUID NOT NULL,
  uploaded_by UUID NOT NULL,
  storage_bucket TEXT NOT NULL CHECK (length(btrim(storage_bucket)) BETWEEN 1 AND 63),
  storage_key TEXT NOT NULL,
  content_type TEXT NOT NULL DEFAULT 'image/png' CHECK (content_type = 'image/png'),
  size_bytes BIGINT NOT NULL CHECK (size_bytes BETWEEN 1 AND 5368709120),
  sha256 TEXT NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  status TEXT NOT NULL DEFAULT 'pending',
  file_asset_id UUID,
  created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  expires_at TIMESTAMPTZ NOT NULL,
  verified_at TIMESTAMPTZ,
  committed_at TIMESTAMPTZ,
  expired_at TIMESTAMPTZ,
  cleanup_retry_after TIMESTAMPTZ,
  cleaned_at TIMESTAMPTZ,
  CONSTRAINT uq_registration_upload_slot_generation UNIQUE (tenant_id,task_id,attempt_no,slot_kind,slot_key,generation),
  CONSTRAINT uq_registration_upload_object UNIQUE (storage_bucket,storage_key),
  CONSTRAINT fk_registration_upload_source FOREIGN KEY (tenant_id,registration_run_id) REFERENCES public.page_registration_run(tenant_id,id),
  -- 使用持久任务作为外键。维护任务可以先清理旧尝试行，意图仍须保留对象键、尝试号及租约摘要。
  -- 冻结模板、当前源页、任务来源及活动租约由签发、确认和结果事务持锁核对。
  CONSTRAINT fk_registration_upload_task FOREIGN KEY (tenant_id,task_id) REFERENCES public.agent_worker_task(tenant_id,id),
  CONSTRAINT fk_registration_upload_school FOREIGN KEY (tenant_id,school_id) REFERENCES public.school(tenant_id,id),
  CONSTRAINT fk_registration_upload_exam FOREIGN KEY (tenant_id,exam_id) REFERENCES public.exam(tenant_id,id),
  CONSTRAINT fk_registration_upload_submission FOREIGN KEY (tenant_id,submission_id) REFERENCES public.submission(tenant_id,id),
  CONSTRAINT fk_registration_upload_actor FOREIGN KEY (tenant_id,uploaded_by) REFERENCES public.app_user(tenant_id,id),
  -- 相同运行的旧代理资产可能没有答卷列，由结果事务核对所有者、考试和可见性后方可复用。
  CONSTRAINT fk_registration_upload_asset FOREIGN KEY (tenant_id,file_asset_id) REFERENCES public.file_asset(tenant_id,id),
  -- 槽位格式可静态约束，题和组是否属于冻结模板由事务持锁核对。
  CONSTRAINT chk_registration_upload_slot CHECK (
    (slot_kind = 'registered_page' AND slot_key = 'page')
    OR (slot_kind = 'question_crop' AND slot_key ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$')
    OR (slot_kind = 'grading_group_crop' AND octet_length(slot_key) BETWEEN 1 AND 128
        AND slot_key !~ '^[[:space:]]|[[:space:]]$')
  ),
  CONSTRAINT chk_registration_upload_key CHECK (storage_key = 'tenant/' || tenant_id::text || '/registration-worker-upload/' || id::text || '.png'),
  CONSTRAINT chk_registration_upload_times CHECK (
    expires_at > created_at
    AND (verified_at IS NULL OR verified_at >= created_at)
    AND (committed_at IS NULL OR committed_at >= verified_at)
    AND (expired_at IS NULL OR expired_at >= COALESCE(verified_at,created_at))
    AND (cleaned_at IS NULL OR cleaned_at >= expires_at)
  ),
  -- 对象通过校验后仍不产生普通资产。结果事务提交时一起登记已激活或复用的资产。
  CONSTRAINT chk_registration_upload_status CHECK (
    (status = 'pending' AND verified_at IS NULL AND committed_at IS NULL AND expired_at IS NULL AND file_asset_id IS NULL)
    OR (status = 'verified' AND verified_at IS NOT NULL AND committed_at IS NULL AND expired_at IS NULL AND file_asset_id IS NULL)
    OR (status = 'committed' AND verified_at IS NOT NULL AND committed_at IS NOT NULL AND expired_at IS NULL AND file_asset_id IS NOT NULL)
    OR (status = 'expired' AND expired_at IS NOT NULL AND committed_at IS NULL AND file_asset_id IS NULL)
  ),
  -- 同一运行内不同裁图槽位可复用同一资产。只有失效对象或去重后未被采用的本键可登记回收。
  CONSTRAINT chk_registration_upload_cleanup CHECK (
    (cleaned_at IS NULL AND cleanup_retry_after IS NULL) OR status = 'expired' OR (status = 'committed' AND file_asset_id <> id)
  )
);

-- 过期代保留对象键历史。每次尝试的同一槽位只允许一个仍有效的代。
CREATE UNIQUE INDEX idx_registration_upload_live_slot
  ON public.registration_upload_intent (tenant_id,task_id,attempt_no,slot_kind,slot_key) WHERE status <> 'expired';
CREATE INDEX idx_registration_upload_cleanup
  ON public.registration_upload_intent (storage_bucket,expires_at,id)
  WHERE cleaned_at IS NULL AND (status <> 'committed' OR file_asset_id <> id);
CREATE INDEX idx_registration_upload_source ON public.registration_upload_intent (tenant_id,registration_run_id);
CREATE INDEX idx_registration_upload_school ON public.registration_upload_intent (tenant_id,school_id);
CREATE INDEX idx_registration_upload_exam ON public.registration_upload_intent (tenant_id,exam_id);
CREATE INDEX idx_registration_upload_submission ON public.registration_upload_intent (tenant_id,submission_id);
CREATE INDEX idx_registration_upload_actor ON public.registration_upload_intent (tenant_id,uploaded_by);
CREATE INDEX idx_registration_upload_asset ON public.registration_upload_intent (tenant_id,file_asset_id);

ALTER TABLE public.registration_upload_intent ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.registration_upload_intent FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.registration_upload_intent FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 运行角色只能创建待上传代并写状态，重签不得覆盖早前的签名截止、对象键或来源凭据。
REVOKE INSERT, UPDATE, DELETE ON public.registration_upload_intent FROM edugrade_tenant_runtime;
GRANT SELECT ON public.registration_upload_intent TO edugrade_tenant_runtime;
GRANT INSERT (id,tenant_id,registration_run_id,task_id,attempt_no,slot_kind,slot_key,generation,worker_instance_id,lease_sha256,
  school_id,exam_id,submission_id,uploaded_by,storage_bucket,storage_key,content_type,size_bytes,sha256,expires_at)
  ON public.registration_upload_intent TO edugrade_tenant_runtime;
GRANT UPDATE (status,file_asset_id,verified_at,committed_at,expired_at,cleanup_retry_after,cleaned_at)
  ON public.registration_upload_intent TO edugrade_tenant_runtime;
