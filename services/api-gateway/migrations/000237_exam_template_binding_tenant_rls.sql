-- 绑定行与独立修订游标属于同一考试租户；手动请求和工作器回调都须先绑定已验证的目标租户。
-- 只补齐隔离策略，不重写现存绑定或游标；进程级维护继续沿用显式 maintenance 上下文。
ALTER TABLE exam_answer_sheet_template_binding ENABLE ROW LEVEL SECURITY;
ALTER TABLE exam_answer_sheet_template_binding FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS edugrade_tenant_isolation ON exam_answer_sheet_template_binding;
CREATE POLICY edugrade_tenant_isolation ON exam_answer_sheet_template_binding FOR ALL
USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));

ALTER TABLE exam_answer_sheet_template_binding_revision ENABLE ROW LEVEL SECURITY;
ALTER TABLE exam_answer_sheet_template_binding_revision FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS edugrade_tenant_isolation ON exam_answer_sheet_template_binding_revision;
CREATE POLICY edugrade_tenant_isolation ON exam_answer_sheet_template_binding_revision FOR ALL
USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));
