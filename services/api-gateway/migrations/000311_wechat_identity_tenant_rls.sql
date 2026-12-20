-- 保留现有绑定和软删除历史。配套网关先按挑战中的组织代码定位唯一租户，再查该租户的微信绑定。
-- 授权前的挑战尚无租户，本次只隔离已确定所属租户的身份表。
ALTER TABLE public.wechat_identity ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.wechat_identity FORCE ROW LEVEL SECURITY;
CREATE POLICY edugrade_tenant_isolation ON public.wechat_identity FOR ALL
  USING (public.edugrade_tenant_matches(tenant_id)) WITH CHECK (public.edugrade_tenant_matches(tenant_id));
