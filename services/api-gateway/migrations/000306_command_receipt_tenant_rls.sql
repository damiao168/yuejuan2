-- 业务回执随领域事务提交，传输回执按登录租户保存。两张表仍由调用方核对操作者和当前权限。
-- 全局清理沿用 Worker 的显式维护作用域，只清过期且已完成的传输回执，不改历史请求或结果。
ALTER TABLE public.business_command_receipt ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.business_command_receipt FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.business_command_receipt FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.idempotency_record ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.idempotency_record FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.idempotency_record FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
