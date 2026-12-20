-- 页状态和异常由同一次投影事务生成，历史异常仍保留在原考试下。
-- 请求按认证租户访问，后台投影按显式维护作用域领取和应用；存量行无需重算。
ALTER TABLE public.submission_page_processing_state ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.submission_page_processing_state FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.submission_page_processing_state FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.operational_exception ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.operational_exception FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.operational_exception FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
