-- 场次归当前租户，仍可引用平台公开模板。量规工作者用维护连接扫描，但在场次归档边界内执行。
-- 报告可缺少文件或作者；已有引用须归同一租户。发现旧行归属冲突时应核对原记录再重试。
ALTER TABLE public.report
  ADD CONSTRAINT report_tenant_exam_fkey FOREIGN KEY (tenant_id,exam_id) REFERENCES public.exam(tenant_id,id) NOT VALID,
  ADD CONSTRAINT report_tenant_file_fkey FOREIGN KEY (tenant_id,file_asset_id) REFERENCES public.file_asset(tenant_id,id) NOT VALID,
  ADD CONSTRAINT report_tenant_actor_fkey FOREIGN KEY (tenant_id,generated_by) REFERENCES public.app_user(tenant_id,id) NOT VALID;
ALTER TABLE public.report VALIDATE CONSTRAINT report_tenant_exam_fkey;
ALTER TABLE public.report VALIDATE CONSTRAINT report_tenant_file_fkey;
ALTER TABLE public.report VALIDATE CONSTRAINT report_tenant_actor_fkey;
ALTER TABLE public.report DROP CONSTRAINT report_exam_id_fkey,
  DROP CONSTRAINT report_file_asset_id_fkey,
  DROP CONSTRAINT report_generated_by_fkey;
CREATE INDEX idx_report_tenant_file ON public.report (tenant_id,file_asset_id) WHERE file_asset_id IS NOT NULL;
CREATE INDEX idx_report_tenant_actor ON public.report (tenant_id,generated_by) WHERE generated_by IS NOT NULL;

DO $$
DECLARE protected_table text;
BEGIN
  FOREACH protected_table IN ARRAY ARRAY['exam_session','report'] LOOP
    EXECUTE format('ALTER TABLE public.%I ENABLE ROW LEVEL SECURITY', protected_table);
    EXECUTE format('ALTER TABLE public.%I FORCE ROW LEVEL SECURITY', protected_table);
    EXECUTE format(
      'CREATE POLICY edugrade_tenant_isolation ON public.%I FOR ALL
       USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id))',
      protected_table
    );
  END LOOP;
END $$;
