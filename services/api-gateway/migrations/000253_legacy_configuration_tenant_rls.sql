-- 旧评语模板和扫描仪配置仍保留租户数据。启用隔离时沿用现有归属，无需回填或改写存量。
-- 迁移器在同一事务安装两表策略。运行时只读写当前租户，跨租户运维沿用显式维护上下文。
ALTER TABLE review_comment_template ENABLE ROW LEVEL SECURITY;
ALTER TABLE review_comment_template FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON review_comment_template FOR ALL
USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));

ALTER TABLE scanner_profile ENABLE ROW LEVEL SECURITY;
ALTER TABLE scanner_profile FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON scanner_profile FOR ALL
USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));
