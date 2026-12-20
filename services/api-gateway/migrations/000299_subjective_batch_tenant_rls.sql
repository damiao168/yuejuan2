-- 排队计划随评分批次归同一租户。后台只用维护范围扫描耗尽任务，结算要重绑任务租户。
-- 旧关系可只验证 ID；先核对历史归属，再切换到组合外键。批次可以没有关联评分运行。
ALTER TABLE public.subjective_grading_batch
  ADD CONSTRAINT subjective_batch_tenant_creator_fkey
    FOREIGN KEY (tenant_id,created_by) REFERENCES public.app_user(tenant_id,id) NOT VALID,
  ADD CONSTRAINT subjective_batch_tenant_scoring_run_fkey
    FOREIGN KEY (tenant_id,scoring_run_id) REFERENCES public.scoring_run(tenant_id,id) NOT VALID;
ALTER TABLE public.subjective_batch_enqueue_plan
  ADD CONSTRAINT subjective_enqueue_plan_tenant_actor_fkey
    FOREIGN KEY (tenant_id,actor_id) REFERENCES public.app_user(tenant_id,id) NOT VALID;
ALTER TABLE public.subjective_grading_run
  ADD CONSTRAINT subjective_run_tenant_batch_fkey
    FOREIGN KEY (tenant_id,batch_id) REFERENCES public.subjective_grading_batch(tenant_id,id) NOT VALID;

ALTER TABLE public.subjective_grading_batch VALIDATE CONSTRAINT subjective_batch_tenant_creator_fkey;
ALTER TABLE public.subjective_grading_batch VALIDATE CONSTRAINT subjective_batch_tenant_scoring_run_fkey;
ALTER TABLE public.subjective_batch_enqueue_plan VALIDATE CONSTRAINT subjective_enqueue_plan_tenant_actor_fkey;
ALTER TABLE public.subjective_grading_run VALIDATE CONSTRAINT subjective_run_tenant_batch_fkey;

ALTER TABLE public.subjective_grading_batch
  DROP CONSTRAINT subjective_grading_batch_created_by_fkey,
  DROP CONSTRAINT subjective_grading_batch_scoring_run_id_fkey;
ALTER TABLE public.subjective_grading_run DROP CONSTRAINT subjective_grading_run_batch_id_fkey;

CREATE INDEX idx_subjective_batch_tenant_creator ON public.subjective_grading_batch (tenant_id,created_by);
CREATE INDEX idx_subjective_batch_tenant_scoring_run ON public.subjective_grading_batch (tenant_id,scoring_run_id)
  WHERE scoring_run_id IS NOT NULL;

DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY['subjective_grading_batch','subjective_batch_enqueue_plan'] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', protected_table);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', protected_table);
    EXECUTE format(
      'CREATE POLICY edugrade_tenant_isolation ON public.%I FOR ALL
       USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id))',
      protected_table
    );
  END LOOP;
END $$;
