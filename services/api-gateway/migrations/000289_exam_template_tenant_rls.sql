-- 考试列表和场次创建可读取平台公共模板。只有已绑定租户的请求能共享已启用、未删除且不专属某校的模板。
-- 业务入口仍校验学校范围，模板列表还筛选有效期。共享策略只允许读取，维护及写入沿用租户策略，存量模板保留。
ALTER TABLE public.exam_template ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.exam_template FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.exam_template FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
CREATE POLICY edugrade_platform_template_read ON public.exam_template FOR SELECT TO edugrade_tenant_runtime
  USING (
    tenant_id = '00000000-0000-0000-0000-000000000001'::uuid
    AND school_id IS NULL AND status = 'active' AND deleted_at IS NULL
    AND pg_catalog.pg_input_is_valid(current_setting('edugrade.tenant_id', true), 'pg_catalog.uuid')
  );

-- 科目和题型分段以组合外键追溯平台模板。祖先不可见时，不能直接读取其后代。
ALTER TABLE public.exam_template_subject ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.exam_template_subject FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.exam_template_subject FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
CREATE POLICY edugrade_platform_template_read ON public.exam_template_subject FOR SELECT TO edugrade_tenant_runtime
  USING (
    tenant_id = '00000000-0000-0000-0000-000000000001'::uuid AND deleted_at IS NULL
    AND EXISTS (
      SELECT 1 FROM public.exam_template AS template
      WHERE template.tenant_id = exam_template_subject.tenant_id
        AND template.id = exam_template_subject.exam_template_id
    )
  );

ALTER TABLE public.exam_template_section ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.exam_template_section FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.exam_template_section FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
CREATE POLICY edugrade_platform_template_read ON public.exam_template_section FOR SELECT TO edugrade_tenant_runtime
  USING (
    tenant_id = '00000000-0000-0000-0000-000000000001'::uuid AND deleted_at IS NULL
    AND EXISTS (
      SELECT 1 FROM public.exam_template_subject AS subject
      WHERE subject.tenant_id = exam_template_section.tenant_id
        AND subject.id = exam_template_section.exam_template_subject_id
    )
  );
