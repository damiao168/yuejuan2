-- 考试归属由租户和考试编号共同确定。处理状态、异常、模板与试改记录不能引用其他租户的考试。
-- 归档和软删除记录也必须通过校验。若有历史冲突，保留原始引用并回滚，待核对归属后再升级。
ALTER TABLE public.exam_student_attendance
  ADD CONSTRAINT exam_student_attendance_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.exam_student_attendance VALIDATE CONSTRAINT exam_student_attendance_tenant_exam_fkey;
ALTER TABLE public.exam_student_attendance DROP CONSTRAINT exam_student_attendance_exam_id_fkey;

ALTER TABLE public.backmark_batch
  ADD CONSTRAINT backmark_batch_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.backmark_batch VALIDATE CONSTRAINT backmark_batch_tenant_exam_fkey;
ALTER TABLE public.backmark_batch DROP CONSTRAINT backmark_batch_exam_id_fkey;

ALTER TABLE public.submission_page_processing_state
  ADD CONSTRAINT submission_page_processing_state_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.submission_page_processing_state VALIDATE CONSTRAINT submission_page_processing_state_tenant_exam_fkey;
ALTER TABLE public.submission_page_processing_state DROP CONSTRAINT submission_page_processing_state_exam_id_fkey;

ALTER TABLE public.operational_exception
  ADD CONSTRAINT operational_exception_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.operational_exception VALIDATE CONSTRAINT operational_exception_tenant_exam_fkey;
ALTER TABLE public.operational_exception DROP CONSTRAINT operational_exception_exam_id_fkey;

ALTER TABLE public.paper_import_job
  ADD CONSTRAINT paper_import_job_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.paper_import_job VALIDATE CONSTRAINT paper_import_job_tenant_exam_fkey;
ALTER TABLE public.paper_import_job DROP CONSTRAINT paper_import_job_exam_id_fkey;

ALTER TABLE public.question_rubric_draft_job
  ADD CONSTRAINT question_rubric_draft_job_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.question_rubric_draft_job VALIDATE CONSTRAINT question_rubric_draft_job_tenant_exam_fkey;
ALTER TABLE public.question_rubric_draft_job DROP CONSTRAINT question_rubric_draft_job_exam_id_fkey;

ALTER TABLE public.answer_sheet_template_library_instance
  ADD CONSTRAINT answer_sheet_template_library_instance_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.answer_sheet_template_library_instance VALIDATE CONSTRAINT answer_sheet_template_library_instance_tenant_exam_fkey;
ALTER TABLE public.answer_sheet_template_library_instance DROP CONSTRAINT answer_sheet_template_library_instance_exam_id_fkey;

ALTER TABLE public.scoring_ai_trial
  ADD CONSTRAINT scoring_ai_trial_tenant_exam_fkey
    FOREIGN KEY (tenant_id, exam_id) REFERENCES public.exam(tenant_id, id) NOT VALID;
ALTER TABLE public.scoring_ai_trial VALIDATE CONSTRAINT scoring_ai_trial_tenant_exam_fkey;
ALTER TABLE public.scoring_ai_trial DROP CONSTRAINT scoring_ai_trial_exam_id_fkey;

-- 确认考试时要冻结全部题目，修改题目时也要读取考试归档状态。
-- 两张表的行策略必须在同一事务生效，避免中途只看到一方而跳过对方的校验。
ALTER TABLE public.question ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.question FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.question FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.exam ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.exam FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.exam FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
