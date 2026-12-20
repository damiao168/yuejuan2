-- 冻结题分与匿名页沿用已有非空租户和组合外键，保留原发布版本、证据及撤销记录。
-- 发布、申诉与学生读取使用请求租户。报表导出根据已领取作业绑定租户，文件留存巡检使用维护作用域。
ALTER TABLE public.score_release_question ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.score_release_question FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.score_release_question FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.score_release_anonymous_page ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.score_release_anonymous_page FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.score_release_anonymous_page FOR ALL
USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
