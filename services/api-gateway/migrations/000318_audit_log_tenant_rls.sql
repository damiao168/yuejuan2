-- 保留历史记录、同步封链顺序和只追加触发器。调用方在写业务事实前绑定其所属租户。
-- 学校活动投影在受控触发器内按原审计的租户回读，平台身份不自动获得其他租户的记录。
ALTER TABLE public.audit_log ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.audit_log FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.audit_log FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
