-- 解析输入包含文档与原图引用，公式输入还包含识别结果。存量行沿用原租户和代次，无需重写。
-- 网关回调沿用已校验的租约租户；后台处理在领取提交后绑定任务或作业租户。
-- 保留显式维护上下文，供过期清理等后台流程使用。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY[
    'paper_import_parse_input', 'paper_import_formula_input'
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
