-- 抽样策略、游标、盲测任务和观察已有非空租户及组合外键，沿用存量归属。
-- 领取在同一租户内锁定策略和游标，提交将任务与只追加观察一起写入。
-- 漂移刷新、书签和发布质量门沿用请求租户；校级与任务分派边界仍由调用方核对。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY[
    'seed_sampling_policy', 'seed_sampling_cursor', 'seed_task', 'seed_observation'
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
