-- 人工录入和规则发布沿用请求租户，OMR 完成沿用任务租户；维护池只在显式维护作用域下跨租户。
-- 存量答案和规则版本原样保留。只启用行策略，答案的片段锁及规则发布顺序保持原有约束。
ALTER TABLE public.answer_segment_answer ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.answer_segment_answer FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.answer_segment_answer FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.scoring_rule ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.scoring_rule FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.scoring_rule FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
