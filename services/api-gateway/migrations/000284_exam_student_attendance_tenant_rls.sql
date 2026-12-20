-- 永久删除学生前仍须检查原租户的历史出勤，包括已软删除的引用。
-- 保留历史数据、外键和导入修订触发器，仅把读写限制到当前租户或显式维护作用域。
ALTER TABLE public.exam_student_attendance ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.exam_student_attendance FORCE ROW LEVEL SECURITY;

CREATE POLICY edugrade_tenant_isolation ON public.exam_student_attendance FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
