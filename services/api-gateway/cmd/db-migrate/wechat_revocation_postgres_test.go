package main

import "testing"

func TestMigratePostgresWechatAuthorizationRevocation(t *testing.T) {
	// 分开验证历史二维码与历史绑定。旧授权不能补签，新扫码仍应能使用未经修改的原有绑定。
	const seed = `
CREATE TEMP TABLE wx_seed ON COMMIT PRESERVE ROWS AS
SELECT gen_random_uuid() AS tenant, gen_random_uuid() AS account, gen_random_uuid() AS binding,
       gen_random_uuid() AS pending, gen_random_uuid() AS authorized;
INSERT INTO public.tenant(id,tenant_id,code,name,status) SELECT tenant,tenant,'wx-upgrade','Synthetic','active' FROM pg_temp.wx_seed;
INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status)
SELECT account,tenant,'wx','Synthetic','unused','active' FROM pg_temp.wx_seed;
INSERT INTO public.wechat_identity(id,tenant_id,user_id,app_id,open_id)
SELECT binding,tenant,account,'wx-app','wx-open' FROM pg_temp.wx_seed;
INSERT INTO public.auth_wechat_login_challenge(id,state_hash,poll_token_hash,tenant_code,status,tenant_id,user_id,authorized_at,expires_at)
SELECT authorized,repeat('a',64),repeat('b',64),'wx-upgrade','authorized',tenant,account,now(),now()+interval '1 hour' FROM pg_temp.wx_seed;
INSERT INTO public.auth_wechat_login_challenge(id,state_hash,poll_token_hash,tenant_code,status,expires_at)
SELECT pending,repeat('c',64),repeat('d',64),'wx-upgrade','pending',now()+interval '1 hour' FROM pg_temp.wx_seed;`
	const verify = `
-- 在同一事务内逐次检查作用域，避免事务提交自动还原掩盖函数遗漏。
DO $$
DECLARE
  f pg_temp.wx_seed%ROWTYPE;
  local_id uuid := gen_random_uuid();
  claimed record;
BEGIN
  SELECT * INTO STRICT f FROM pg_temp.wx_seed;
  PERFORM set_config('edugrade.tenant_id','',true);
  IF NOT public.auth_wechat_create(local_id,repeat('e',64),repeat('f',64),'wx-upgrade',false,false,now()+interval '1 hour') THEN
    RAISE EXCEPTION 'local owner could not create a fresh challenge';
  END IF;
  IF NOT public.auth_wechat_authorize(local_id,repeat('e',64),f.tenant,f.account,'wx-app','','wx-open',now()) THEN
    RAISE EXCEPTION 'local owner could not confirm the historical binding';
  END IF;
  IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM '' THEN
    RAISE EXCEPTION 'authorization kept a tenant for the rest of the transaction';
  END IF;
  SELECT * INTO STRICT claimed FROM public.auth_wechat_consume(local_id,repeat('f',64),f.tenant,now());
  IF claimed.authorized_binding IS DISTINCT FROM f.binding OR current_setting('edugrade.tenant_id',true) IS DISTINCT FROM '' THEN
    RAISE EXCEPTION 'consumption lost the binding or kept its tenant in the transaction';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.wx_seed TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  f pg_temp.wx_seed%ROWTYPE;
  claimed record;
BEGIN
  SELECT * INTO STRICT f FROM pg_temp.wx_seed;
  PERFORM set_config('edugrade.tenant_id', f.tenant::text, true);
  SELECT * INTO STRICT claimed FROM public.auth_wechat_consume(f.authorized,repeat('b',64),f.tenant,now());
  IF claimed.authorized_epoch IS NOT NULL OR claimed.authorized_binding IS NOT NULL THEN
    RAISE EXCEPTION 'old challenge acquired a new authorization';
  END IF;
  IF NOT public.auth_wechat_authorize(f.pending,repeat('c',64),f.tenant,f.account,'wx-app','','wx-open',now()) THEN
    RAISE EXCEPTION 'historical identity cannot be authorized again';
  END IF;
  SELECT * INTO STRICT claimed FROM public.auth_wechat_consume(f.pending,repeat('d',64),f.tenant,now());
  IF claimed.authorized_epoch IS DISTINCT FROM 1 OR claimed.authorized_binding IS DISTINCT FROM f.binding THEN
    RAISE EXCEPTION 'fresh challenge lacks the original binding or epoch';
  END IF;
  UPDATE public.wechat_identity SET deleted_at=now() WHERE id=f.binding;
  UPDATE public.wechat_identity SET deleted_at=NULL WHERE id=f.binding;
  IF NOT EXISTS (SELECT FROM public.wechat_identity WHERE id=f.binding AND binding_revision<>f.binding) THEN
    RAISE EXCEPTION 'reactivation did not invalidate the prior authorization';
  END IF;
END $$;`
	testPostgresTenantRLSUpgrade(t, "000313_wechat_challenge_tenant_rls.sql", "000314_wechat_authorization_revocation.sql", seed, verify)
}
