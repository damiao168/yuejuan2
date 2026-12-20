-- 两租户使用相同的命令键，完整行快照包含已过期响应、处理中保留的原始字节和独立业务结果。
CREATE TEMP TABLE receipt_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS school_id,gen_random_uuid() AS actor_id
FROM generate_series(1,2) n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic command tenant','active' FROM pg_temp.receipt_fixture;
INSERT INTO public.school(id,tenant_id,code,name,status)
SELECT school_id,tenant_id,school_id::text,'Synthetic command school','active' FROM pg_temp.receipt_fixture;
INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
SELECT actor_id,tenant_id,school_id,'synthetic_operator','Synthetic operator','unused','active' FROM pg_temp.receipt_fixture;
INSERT INTO public.business_command_receipt(tenant_id,actor_id,command_id,operation,target_id,request_hash,result)
SELECT tenant_id,actor_id,'release-completed','report.export',school_id::text,repeat('a',64),jsonb_build_object('n',n)
FROM pg_temp.receipt_fixture;
INSERT INTO public.idempotency_record(tenant_id,actor_id,method,route,idempotency_key,request_hash,request_body,
                                    state,response_status,response_headers,response_body,expires_at)
SELECT tenant_id,actor_id,'POST','POST /api/v1/exams/{examId}/reports/export','release-'||s,repeat('b',64),
       convert_to(json_build_object('n',n)::text,'UTF8'),s,
       CASE WHEN s='completed' THEN 200 END,'{"Content-Type":"application/json"}'::jsonb,
       CASE WHEN s='completed' THEN convert_to('{"ok":true}','UTF8') END,now()-interval '1 hour'
FROM pg_temp.receipt_fixture CROSS JOIN (VALUES ('processing'),('completed')) states(s);
CREATE TEMP TABLE receipt_history ON COMMIT PRESERVE ROWS AS
SELECT 'business_command_receipt'::text AS relation,r.tenant_id,to_jsonb(r) AS payload
FROM public.business_command_receipt r JOIN pg_temp.receipt_fixture f USING (tenant_id)
UNION ALL
SELECT 'idempotency_record',r.tenant_id,to_jsonb(r)
FROM public.idempotency_record r JOIN pg_temp.receipt_fixture f USING (tenant_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
DECLARE target text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.receipt_history WHERE relation='business_command_receipt')<>2
      OR (SELECT count(*) FROM pg_temp.receipt_history WHERE relation='idempotency_record')<>4 THEN
    RAISE EXCEPTION 'Incomplete historical command fixtures';
  END IF;
  FOREACH target IN ARRAY ARRAY['business_command_receipt','idempotency_record'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=('public.'||target)::regclass AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) THEN RAISE EXCEPTION 'Missing forced policy for %',target; END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.receipt_fixture,pg_temp.receipt_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  scope text;
  own pg_temp.receipt_fixture%ROWTYPE;
  other pg_temp.receipt_fixture%ROWTYPE;
  target text;
  actual jsonb;
  expected jsonb;
  affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
     OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls))
     OR NOT row_security_active('public.business_command_receipt'::regclass)
     OR NOT row_security_active('public.idempotency_record'::regclass) THEN
    RAISE EXCEPTION 'Command receipt probes require two low-privilege identities';
  END IF;

  -- 平台不能通过租户策略读取校方回执。维护值在此只核对 SQL 行为，连接池边界另由网关夹具验证。
  FOREACH scope IN ARRAY ARRAY['unscoped',(SELECT tenant_id::text FROM pg_temp.receipt_fixture WHERE n=1),
      (SELECT tenant_id::text FROM pg_temp.receipt_fixture WHERE n=2),
      '00000000-0000-0000-0000-000000000001','maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOREACH target IN ARRAY ARRAY['business_command_receipt','idempotency_record'] LOOP
      SELECT jsonb_agg(payload ORDER BY payload) INTO expected FROM pg_temp.receipt_history h
        WHERE h.relation=target AND (scope='maintenance' OR h.tenant_id::text=scope);
      EXECUTE format('SELECT jsonb_agg(to_jsonb(r) ORDER BY to_jsonb(r)) FROM public.%I r
                      WHERE actor_id IN (SELECT actor_id FROM pg_temp.receipt_fixture)',target) INTO actual;
      IF actual IS DISTINCT FROM expected THEN
        RAISE EXCEPTION 'Unexpected historical % visibility or changed payload',target;
      END IF;
    END LOOP;
  END LOOP;

  FOR own IN SELECT * FROM pg_temp.receipt_fixture LOOP
    SELECT * INTO STRICT other FROM pg_temp.receipt_fixture WHERE n<>own.n;
    PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
    FOREACH target IN ARRAY ARRAY['business_command_receipt','idempotency_record'] LOOP
      EXECUTE format('UPDATE public.%I SET request_hash=repeat(''c'',64) WHERE actor_id=$1',target) USING other.actor_id;
      GET DIAGNOSTICS affected=ROW_COUNT;
      IF affected<>0 THEN RAISE EXCEPTION 'Foreign % updated',target; END IF;
      EXECUTE format('DELETE FROM public.%I WHERE actor_id=$1',target) USING other.actor_id;
      GET DIAGNOSTICS affected=ROW_COUNT;
      IF affected<>0 THEN RAISE EXCEPTION 'Foreign % deleted',target; END IF;
      BEGIN
        EXECUTE format('UPDATE public.%I SET tenant_id=$1 WHERE actor_id=$2',target) USING other.tenant_id,own.actor_id;
        RAISE EXCEPTION 'Unexpected tenant reassignment of %',target;
      EXCEPTION WHEN insufficient_privilege THEN
        IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "'||target||'"%' THEN RAISE; END IF;
      END;
      -- 父键都存在，使用新命令键，避免把外键或唯一约束误认成策略拒绝。
      BEGIN
        IF target='business_command_receipt' THEN
          INSERT INTO public.business_command_receipt(tenant_id,actor_id,command_id,operation,target_id,request_hash,result)
          VALUES(other.tenant_id,other.actor_id,'denied-command','report.export','synthetic',repeat('d',64),'{}');
        ELSE
          INSERT INTO public.idempotency_record(tenant_id,actor_id,method,route,idempotency_key,request_hash,expires_at)
          VALUES(other.tenant_id,other.actor_id,'POST','/synthetic','denied-command',repeat('d',64),now());
        END IF;
        RAISE EXCEPTION 'Unexpected foreign insert into %',target;
      EXCEPTION WHEN insufficient_privilege THEN
        IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "'||target||'"%' THEN RAISE; END IF;
      END;
    END LOOP;
  END LOOP;
END $$;
