-- 沙箱审批和托管配置删除前的引用检查使用同一目标租户。
-- 保留旧版部署及托管模型的审批记录，平台代管仍由接口授予目标学校访问权限。
ALTER TABLE public.model_sandbox_approval ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.model_sandbox_approval FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.model_sandbox_approval FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
