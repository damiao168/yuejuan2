-- 阅卷草稿含未提交评分和教师私注。租户隔离覆盖存量和新草稿，任务分派与版本校验仍由应用负责。
-- 评分回调读取任务租户内的草稿以保护教师工作；评分协调器沿用进程级维护上下文。
ALTER TABLE review_draft ENABLE ROW LEVEL SECURITY;
ALTER TABLE review_draft FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS edugrade_tenant_isolation ON review_draft;
CREATE POLICY edugrade_tenant_isolation ON review_draft FOR ALL
USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));
