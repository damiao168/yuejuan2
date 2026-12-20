-- 批注的租户由阅卷任务关联和认证身份限定；同租户内的分派和学生发布可见性继续由应用检查。
-- 审计投影触发器沿用审计事件的租户上下文。策略适用于存量与新批注，无需回填或重写已有数据。
ALTER TABLE review_annotation ENABLE ROW LEVEL SECURITY;
ALTER TABLE review_annotation FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS edugrade_tenant_isolation ON review_annotation;
CREATE POLICY edugrade_tenant_isolation ON review_annotation FOR ALL
USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));
