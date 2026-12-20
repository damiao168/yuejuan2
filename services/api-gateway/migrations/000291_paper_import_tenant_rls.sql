-- 导入作业、识别代次和来源沿用存量租户。网关回调先校验租约，再绑定任务租户。
-- 派发领取和失联回收使用维护作用域；处理和修复写入沿用已确定的租户。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY[
    'paper_import_job', 'paper_import_run', 'paper_import_source'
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
