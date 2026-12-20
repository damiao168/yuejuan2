SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE challenge_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS account, gen_random_uuid() AS id,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS state_hash,
       encode(sha256(gen_random_uuid()::text::bytea),'hex') AS poll_hash,
       (ARRAY['pending','authorized','failed','consumed'])[n] AS status
FROM generate_series(1,4) AS n;

INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic challenge tenant','active' FROM pg_temp.challenge_fixture;
INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status)
SELECT account,tenant_id,'wx','Synthetic user','unused','active' FROM pg_temp.challenge_fixture;

-- 升级前覆盖两种未绑定状态和两种已绑定状态，存量授权应能继续轮询一次。
INSERT INTO public.auth_wechat_login_challenge(id,state_hash,poll_token_hash,tenant_code,status,
  tenant_id,user_id,authorized_at,consumed_at,error_code,remember_device,expires_at)
SELECT id,state_hash,poll_hash,tenant_id::text,status,
  CASE WHEN n IN (2,4) THEN tenant_id END, CASE WHEN n IN (2,4) THEN account END,
  CASE WHEN n IN (2,4) THEN now() END, CASE WHEN n=4 THEN now() END,
  CASE WHEN n=3 THEN 'wechat_account_unbound' END,true,now()+interval '5 minutes'
FROM pg_temp.challenge_fixture;
CREATE TEMP TABLE challenge_history ON COMMIT PRESERVE ROWS AS
SELECT c.id,to_jsonb(c) AS payload FROM public.auth_wechat_login_challenge c JOIN pg_temp.challenge_fixture USING (id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_class WHERE oid='public.auth_wechat_login_challenge'::regclass
                 AND relrowsecurity AND relforcerowsecurity)
     OR (SELECT count(*) FROM pg_temp.challenge_history h JOIN public.auth_wechat_login_challenge c USING(id)
         WHERE to_jsonb(c)=h.payload) <> 4 THEN
    RAISE EXCEPTION 'History changed or RLS missing';
  END IF;
  IF (SELECT count(*) FROM pg_proc p JOIN pg_roles r ON p.proowner=r.oid
      WHERE p.pronamespace='public'::regnamespace
        AND p.proname IN ('auth_wechat_create','auth_wechat_pending','auth_wechat_authorize','auth_wechat_fail',
                          'auth_wechat_poll','auth_wechat_consume','auth_wechat_cleanup')
        AND p.prosecdef AND r.rolname='pg_database_owner' AND NOT r.rolsuper AND NOT r.rolbypassrls
        AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
        AND has_function_privilege('edugrade_tenant_runtime',p.oid,'EXECUTE')
        AND NOT EXISTS (SELECT FROM aclexplode(p.proacl) acl WHERE acl.grantee=0 AND acl.privilege_type='EXECUTE')) <> 7 THEN
    RAISE EXCEPTION 'Unsafe challenge entry points';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.challenge_fixture TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  pending pg_temp.challenge_fixture%ROWTYPE;
  authorized pg_temp.challenge_fixture%ROWTYPE;
  failed pg_temp.challenge_fixture%ROWTYPE;
  consumed pg_temp.challenge_fixture%ROWTYPE;
  scope text;
  challenge regclass := 'public.auth_wechat_login_challenge'::regclass;
  actual jsonb;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
     OR pg_has_role(session_user,'pg_database_owner','MEMBER') OR NOT row_security_active(challenge)
     OR has_any_column_privilege(challenge,'SELECT,INSERT,UPDATE')
     OR has_table_privilege(challenge,'DELETE,TRUNCATE')
     OR has_function_privilege('public.auth_wechat_in_scope(text)','EXECUTE') THEN
    RAISE EXCEPTION 'Unexpected direct challenge access';
  END IF;
  SELECT * INTO STRICT pending FROM pg_temp.challenge_fixture WHERE n=1;
  SELECT * INTO STRICT authorized FROM pg_temp.challenge_fixture WHERE n=2;
  SELECT * INTO STRICT failed FROM pg_temp.challenge_fixture WHERE n=3;
  SELECT * INTO STRICT consumed FROM pg_temp.challenge_fixture WHERE n=4;

  -- 仅匿名回调可以用 state 读取组织代码。有效轮询凭据也不能跨越已绑定的租户或扩大到维护范围。
  FOREACH scope IN ARRAY ARRAY['unscoped',pending.tenant_id::text,authorized.tenant_id::text,
        '00000000-0000-0000-0000-000000000001','maintenance','','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    IF (EXISTS (SELECT FROM public.auth_wechat_pending(pending.state_hash,now()))) <> (scope='unscoped')
       OR (EXISTS (SELECT FROM public.auth_wechat_poll(pending.id,pending.poll_hash))) <> (scope='unscoped')
       OR (EXISTS (SELECT FROM public.auth_wechat_poll(authorized.id,authorized.poll_hash)))
            <> (scope IN ('unscoped',authorized.tenant_id::text))
       OR EXISTS (SELECT FROM public.auth_wechat_pending(pending.poll_hash,now()))
       OR EXISTS (SELECT FROM public.auth_wechat_pending(authorized.state_hash,now()))
       OR EXISTS (SELECT FROM public.auth_wechat_poll(pending.id,pending.state_hash))
       OR EXISTS (SELECT FROM public.auth_wechat_poll(authorized.id,pending.poll_hash))
       OR EXISTS (SELECT FROM public.auth_wechat_poll(pending.id,NULL))
       OR current_setting('edugrade.tenant_id') IS DISTINCT FROM scope THEN
      RAISE EXCEPTION 'Scope or credential purpose crossed';
    END IF;
    IF scope<>authorized.tenant_id::text AND EXISTS (
       SELECT FROM public.auth_wechat_consume(authorized.id,authorized.poll_hash,authorized.tenant_id,now())) THEN
      RAISE EXCEPTION 'Consumed in wrong scope';
    END IF;
  END LOOP;

  SELECT to_jsonb(p) INTO STRICT actual FROM public.auth_wechat_pending(pending.state_hash,now()) p;
  IF actual <> jsonb_build_object('id',pending.id,'tenant_code',pending.tenant_id::text) THEN
    RAISE EXCEPTION 'Unexpected callback projection';
  END IF;
  SELECT to_jsonb(p) INTO STRICT actual FROM public.auth_wechat_poll(authorized.id,authorized.poll_hash) p;
  IF actual ?| ARRAY['state_hash','poll_token_hash']
     OR (actual->>'user_id')::uuid IS DISTINCT FROM authorized.account
     OR (SELECT error_code FROM public.auth_wechat_poll(failed.id,failed.poll_hash)) IS DISTINCT FROM 'wechat_account_unbound'
     OR (SELECT status FROM public.auth_wechat_poll(consumed.id,consumed.poll_hash)) IS DISTINCT FROM 'consumed' THEN
    RAISE EXCEPTION 'Unexpected historical poll projection';
  END IF;
  PERFORM set_config('edugrade.tenant_id',authorized.tenant_id::text,true);
  SELECT to_jsonb(c) INTO STRICT actual FROM public.auth_wechat_consume(authorized.id,authorized.poll_hash,authorized.tenant_id,now()) c;
  IF actual ?| ARRAY['state_hash','poll_token_hash']
     OR (actual->>'user_id')::uuid IS DISTINCT FROM authorized.account
     OR (actual->>'remember_device')::boolean IS DISTINCT FROM true THEN
    RAISE EXCEPTION 'Unexpected consumption projection';
  END IF;
  IF EXISTS (SELECT FROM public.auth_wechat_consume(authorized.id,authorized.poll_hash,authorized.tenant_id,now()))
     OR (SELECT status FROM public.auth_wechat_poll(authorized.id,authorized.poll_hash)) IS DISTINCT FROM 'consumed' THEN
    RAISE EXCEPTION 'Historical challenge replay';
  END IF;
END $$;
