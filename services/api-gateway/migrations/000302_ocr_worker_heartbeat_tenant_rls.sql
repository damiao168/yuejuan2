-- 先切换到使用独立维护池读取共享心跳的网关。平台轮询与学校任务续租各自保留原租户和进度。
-- OCR 任务已有同租户答卷、申请人和识别结果外键。只收紧读写范围，不重排任务或改写历史完成回执。
ALTER TABLE public.agent_worker_heartbeat ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.agent_worker_heartbeat FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.agent_worker_heartbeat FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.ocr_task ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.ocr_task FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.ocr_task FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
