-- 批次、原件、页面和操作记录继续使用原有租户及父子引用。正常采集事务在请求租户下读写。
-- 平台 Worker 回执按租约确定租户；后台扫描通过维护作用域找出待恢复的任务，再按任务租户结算。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY[
    'capture_batch', 'capture_file', 'capture_page', 'capture_operation'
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
