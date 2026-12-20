-- 三类页处理运行沿用答卷页的租户。平台 Worker 领取任务后，回调按通过租约校验的来源租户读写。
-- 文件巡检使用显式维护作用域，可从仍活跃的配准运行识别待提交的原件与裁图。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY[
    'submission_page_quality_run', 'page_template_match_run', 'page_registration_run'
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
