-- 任务与尝试已有同租户外键。保留存量租约、重试次数和成功回执，不重新派发任务。
-- 升级时须同步切换网关。平台 Worker 通过独立维护池领取并查证租约，结算仍绑定任务租户。
ALTER TABLE public.agent_worker_task ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.agent_worker_task FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.agent_worker_task FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.agent_worker_task_attempt ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.agent_worker_task_attempt FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.agent_worker_task_attempt FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
