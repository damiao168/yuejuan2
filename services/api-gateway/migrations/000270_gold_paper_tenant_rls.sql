-- 管理、阅卷校准、盲投领取和答案分组沿用已认证的租户。存量金卷及版本继续保留原审批和冻结裁图。
-- 文件保留检查可在显式维护作用域读取版本引用，金卷退役仍按原触发器撤销本租户的资格。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY['grading_gold_paper', 'grading_gold_paper_version'] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', protected_table);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', protected_table);
    EXECUTE format(
      'CREATE POLICY edugrade_tenant_isolation ON public.%I FOR ALL
        USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id))',
      protected_table
    );
  END LOOP;
END $$;
