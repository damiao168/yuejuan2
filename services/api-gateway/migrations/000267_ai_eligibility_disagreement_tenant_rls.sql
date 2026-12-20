-- 正式治理请求和评分任务在进入准入存储前已绑定租户。排队任务从已领取的租约取得租户。
-- 人工复核提交后的分歧采集沿用同一请求租户，审计归属投影按新审计记录的租户解析来源。
-- 沿用存量行的租户，保留策略版本、不可变的决策以及分歧来源和修订状态。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY[
    'ai_eligibility_policy', 'ai_eligibility_decision', 'ai_human_disagreement'
  ] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', protected_table);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', protected_table);
    EXECUTE format(
      'CREATE POLICY edugrade_tenant_isolation ON public.%I FOR ALL
       USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id))',
      protected_table
    );
  END LOOP;
END $$;
