-- 同租户内的学校权限仍由业务入口校验。软删年级和班级保留给冻结名册及历史成绩查询。
-- 000232 的班级汇总在写入后按租户刷新，无需改写存量或放开平台对源表的访问。
ALTER TABLE public.grade ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.grade FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.grade FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.school_class ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.school_class FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.school_class FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
