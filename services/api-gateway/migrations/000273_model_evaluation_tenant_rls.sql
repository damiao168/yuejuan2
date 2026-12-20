-- 离线模型评估和候选共享租户作用域；平台代管由接口授权后绑定目标租户。
-- 保留存量评估和候选，审批创建及作废触发器沿用写入评估时的租户作用域。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY['model_evaluation_run', 'model_evaluation_candidate'] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', protected_table);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', protected_table);
    EXECUTE format(
      'CREATE POLICY edugrade_tenant_isolation ON public.%I FOR ALL
        USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id))',
      protected_table
    );
  END LOOP;
END $$;
