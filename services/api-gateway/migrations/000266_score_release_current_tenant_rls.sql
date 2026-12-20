-- 发布事务按请求租户锁定并切换当前指针，原有版本关系和历史成绩无需回填。
ALTER TABLE public.score_release_current ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.score_release_current FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.score_release_current FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- 发现列表以调用角色读取发布源表，避免视图所有者权限绕过租户策略。学生身份仍由网关单独校验。
ALTER VIEW public.student_published_exam SET (security_invoker = true);
