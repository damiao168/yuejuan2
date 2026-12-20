-- 试卷、答题卡和冻结快照归考试租户所有。学校模板库复用后，考试实例仍写入当前租户。
-- Worker 先从维护池领取任务，再按声明的租户处理材料；排障工具用维护池定位后也重绑租户。
DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY[
    'exam_paper','answer_sheet_template','exam_question_snapshot','exam_readiness_snapshot'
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
