-- 来源触发器在写入事务中推进所属考试的游标。后台 Worker 使用显式维护作用域领取待投影版本。
-- 存量版本、投影时间和租约随游标保留，避免升级后丢失待处理的来源变更。
ALTER TABLE public.processing_projection_cursor ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.processing_projection_cursor FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.processing_projection_cursor FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
