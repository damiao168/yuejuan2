-- 行策略限制直接读写，外键还须校验引用双方的租户。手工题允许没有导入任务。
-- 先校验含软删除记录的历史引用，再移除旧单列约束；冲突时退出整份迁移，不能猜测应改哪条答卷。
ALTER TABLE public.question
  ADD CONSTRAINT question_tenant_import_fkey
    FOREIGN KEY (tenant_id, paper_import_id) REFERENCES public.paper_import_job(tenant_id, id) NOT VALID;
ALTER TABLE public.question VALIDATE CONSTRAINT question_tenant_import_fkey;
ALTER TABLE public.question DROP CONSTRAINT question_paper_import_id_fkey;

ALTER TABLE public.subjective_grading_run
  ADD CONSTRAINT subjective_grading_run_tenant_question_fkey
    FOREIGN KEY (tenant_id, question_id) REFERENCES public.question(tenant_id, id) NOT VALID;
ALTER TABLE public.subjective_grading_run VALIDATE CONSTRAINT subjective_grading_run_tenant_question_fkey;
ALTER TABLE public.subjective_grading_run DROP CONSTRAINT subjective_grading_run_question_id_fkey;

ALTER TABLE public.backmark_batch
  ADD CONSTRAINT backmark_batch_tenant_question_fkey
    FOREIGN KEY (tenant_id, question_id) REFERENCES public.question(tenant_id, id) NOT VALID;
ALTER TABLE public.backmark_batch VALIDATE CONSTRAINT backmark_batch_tenant_question_fkey;
ALTER TABLE public.backmark_batch DROP CONSTRAINT backmark_batch_question_id_fkey;

ALTER TABLE public.question_solution
  ADD CONSTRAINT question_solution_tenant_question_fkey
    FOREIGN KEY (tenant_id, question_id) REFERENCES public.question(tenant_id, id) NOT VALID;
ALTER TABLE public.question_solution VALIDATE CONSTRAINT question_solution_tenant_question_fkey;
ALTER TABLE public.question_solution DROP CONSTRAINT question_solution_question_id_fkey;

ALTER TABLE public.question_rubric_draft_job
  ADD CONSTRAINT question_rubric_draft_job_tenant_question_fkey
    FOREIGN KEY (tenant_id, question_id) REFERENCES public.question(tenant_id, id) NOT VALID;
ALTER TABLE public.question_rubric_draft_job VALIDATE CONSTRAINT question_rubric_draft_job_tenant_question_fkey;
ALTER TABLE public.question_rubric_draft_job DROP CONSTRAINT question_rubric_draft_job_question_id_fkey;

ALTER TABLE public.scoring_ai_trial
  ADD CONSTRAINT scoring_ai_trial_tenant_question_fkey
    FOREIGN KEY (tenant_id, question_id) REFERENCES public.question(tenant_id, id) NOT VALID;
ALTER TABLE public.scoring_ai_trial VALIDATE CONSTRAINT scoring_ai_trial_tenant_question_fkey;
ALTER TABLE public.scoring_ai_trial DROP CONSTRAINT scoring_ai_trial_question_id_fkey;
