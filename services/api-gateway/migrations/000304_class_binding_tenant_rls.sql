-- 保留有效和软删的班级关系。运行角色按当前租户读写，维护池沿用显式维护作用域。
-- 000222 后的阅卷权限仍由任务分配决定，历史任教关系不参与授权。
ALTER TABLE public.exam_class ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.exam_class FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.exam_class FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

ALTER TABLE public.teacher_class ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.teacher_class FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.teacher_class FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));

-- BEFORE 先于 WITH CHECK。越界新行直接交给策略拒绝，避免 000183、000180 先锁住并暴露外校考试状态。
-- 对绕过 RLS 的角色仍执行原检查。DELETE 没有新行，旧行已由 USING 过滤，保留原检查顺序。
CREATE OR REPLACE TRIGGER trg_exam_archive_readonly BEFORE INSERT OR UPDATE ON public.exam_class
FOR EACH ROW WHEN (NOT pg_catalog.row_security_active('public.exam_class'::regclass) OR public.edugrade_tenant_matches(NEW.tenant_id))
EXECUTE FUNCTION public.reject_archived_exam_business_mutation();
CREATE TRIGGER trg_exam_archive_readonly_delete BEFORE DELETE ON public.exam_class
FOR EACH ROW EXECUTE FUNCTION public.reject_archived_exam_business_mutation();

CREATE OR REPLACE TRIGGER trg_exam_candidate_roster_freeze BEFORE INSERT OR UPDATE ON public.exam_class
FOR EACH ROW WHEN (NOT pg_catalog.row_security_active('public.exam_class'::regclass) OR public.edugrade_tenant_matches(NEW.tenant_id))
EXECUTE FUNCTION public.reject_exam_candidate_roster_mutation();
CREATE TRIGGER trg_exam_candidate_roster_freeze_delete BEFORE DELETE ON public.exam_class
FOR EACH ROW EXECUTE FUNCTION public.reject_exam_candidate_roster_mutation();
