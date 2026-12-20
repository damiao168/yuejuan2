-- 离线评估、原始评分证据和模型调用事实均随业务租户写入。平台继续读取用量账本及汇总，不读取原始调用事实。
-- 历史评估可能没有作者；填了作者时必须属于评估租户。先核对历史引用，再去掉旧的单列外键。
ALTER TABLE public.grading_evaluation_run
  ADD CONSTRAINT grading_evaluation_run_tenant_created_by_fkey
    FOREIGN KEY (tenant_id,created_by) REFERENCES public.app_user(tenant_id,id) NOT VALID;
ALTER TABLE public.grading_evaluation_run VALIDATE CONSTRAINT grading_evaluation_run_tenant_created_by_fkey;
ALTER TABLE public.grading_evaluation_run DROP CONSTRAINT grading_evaluation_run_created_by_fkey;

DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY['grading_evaluation_run','scoring_evidence','model_call_fact'] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', protected_table);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', protected_table);
    EXECUTE format(
      'CREATE POLICY edugrade_tenant_isolation ON public.%I FOR ALL
       USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id))',
      protected_table
    );
  END LOOP;
END $$;
