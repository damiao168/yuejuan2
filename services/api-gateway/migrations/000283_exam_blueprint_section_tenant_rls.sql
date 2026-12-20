-- 考次创建以已授权的考试租户写入蓝图，导入核对和采用在该租户读取原始分区。
-- 解析任务领取后沿用任务租户核对蓝图，只加行策略，保留现有分区及复合外键。
ALTER TABLE public.exam_blueprint_section ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.exam_blueprint_section FORCE ROW LEVEL SECURITY;

CREATE POLICY edugrade_tenant_isolation ON public.exam_blueprint_section FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id))
  WITH CHECK (public.edugrade_tenant_matches(tenant_id));
