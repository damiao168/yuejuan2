-- 升级前两校各自已有审计链。保留整行快照，以免仅比较条数时漏掉历史摘要变化。
SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE audit_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS actor,gen_random_uuid() AS mark
FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic audit school','active' FROM pg_temp.audit_fixture;
INSERT INTO public.app_user(id,tenant_id,username,display_name,password_hash,status)
SELECT actor,tenant_id,'auditor','Synthetic actor','unused','active' FROM pg_temp.audit_fixture;
INSERT INTO public.audit_log(id,tenant_id,actor_id,action,target_type,target_id)
SELECT mark,tenant_id,actor,'test.prior','user',actor FROM pg_temp.audit_fixture;
CREATE TEMP TABLE audit_history ON COMMIT PRESERVE ROWS AS
SELECT a.id,a.tenant_id,a.record_hash,to_jsonb(a) AS payload
FROM public.audit_log a JOIN pg_temp.audit_fixture f USING(tenant_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_class WHERE oid='public.audit_log'::regclass
                 AND relrowsecurity AND relforcerowsecurity)
     OR (SELECT count(*) FROM pg_temp.audit_history WHERE id IN (SELECT mark FROM pg_temp.audit_fixture)
         AND record_hash IS NOT NULL) <> 2
     OR EXISTS (SELECT FROM pg_temp.audit_history h LEFT JOIN public.audit_log a ON a.id=h.id
                WHERE h.payload IS DISTINCT FROM to_jsonb(a)) THEN
    RAISE EXCEPTION 'History or forced audit policy changed unexpectedly';
  END IF;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.audit_fixture,pg_temp.audit_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE
  own pg_temp.audit_fixture%ROWTYPE;
  other pg_temp.audit_fixture%ROWTYPE;
  scope text;
  prior text;
  first_hash text;
  last_hash text;
  tag uuid := gen_random_uuid();
BEGIN
  SELECT * INTO STRICT own FROM pg_temp.audit_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.audit_fixture WHERE n=2;
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
     OR NOT row_security_active('public.audit_log') OR pg_has_role(current_user,'pg_database_owner','MEMBER')
     OR NOT has_sequence_privilege(current_user,'public.audit_log_append_sequence_seq','USAGE') THEN
    RAISE EXCEPTION 'Audit probe must use restricted runtime role';
  END IF;
  FOREACH scope IN ARRAY ARRAY['unscoped','',own.tenant_id::text,other.tenant_id::text,
                               '00000000-0000-0000-0000-000000000001','maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    IF EXISTS (
      SELECT 1 FROM pg_temp.audit_history h LEFT JOIN public.audit_log a ON a.id=h.id
      WHERE to_jsonb(a) IS DISTINCT FROM CASE WHEN scope IN ('maintenance',h.tenant_id::text) THEN h.payload END
    ) THEN
      RAISE EXCEPTION 'Unexpected historical visibility in %',scope;
    END IF;
    IF scope NOT IN ('maintenance',own.tenant_id::text) THEN
      BEGIN
        INSERT INTO public.audit_log(tenant_id,action,target_type) VALUES(own.tenant_id,'test.denied','user');
        RAISE EXCEPTION 'Cross-tenant insert accepted in %',scope;
      EXCEPTION WHEN insufficient_privilege THEN NULL;
      END;
      UPDATE public.audit_log SET reason='wrong' WHERE id=own.mark;
      IF FOUND THEN RAISE EXCEPTION 'Updated a hidden audit'; END IF;
      DELETE FROM public.audit_log WHERE id=own.mark;
      IF FOUND THEN RAISE EXCEPTION 'Deleted a hidden audit'; END IF;
    END IF;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    INSERT INTO public.audit_log(tenant_id,actor_id,action,target_type)
      VALUES(own.tenant_id,other.actor,'test.cross_actor','user');
    RAISE EXCEPTION 'Foreign actor recorded on local chain';
  EXCEPTION WHEN foreign_key_violation THEN NULL;
  END;
  BEGIN
    UPDATE public.audit_log SET reason='wrong' WHERE id=own.mark;
    RAISE EXCEPTION 'Local history updated';
  EXCEPTION WHEN raise_exception THEN
    IF SQLERRM <> 'audit_log is append-only' THEN RAISE; END IF;
  END;
  BEGIN
    DELETE FROM public.audit_log WHERE id=own.mark;
    RAISE EXCEPTION 'Local history deleted';
  EXCEPTION WHEN raise_exception THEN
    IF SQLERRM <> 'audit_log is append-only' THEN RAISE; END IF;
  END;

  SELECT record_hash INTO STRICT prior FROM pg_temp.audit_history WHERE id=own.mark;
  BEGIN
    INSERT INTO public.audit_log(id,tenant_id,action,target_type)
      VALUES(tag,own.tenant_id,'test.rollback','user');
    RAISE EXCEPTION 'synthetic rollback' USING ERRCODE='P0221';
  EXCEPTION WHEN SQLSTATE 'P0221' THEN NULL;
  END;
  IF EXISTS(SELECT FROM public.audit_log WHERE id=tag) THEN RAISE EXCEPTION 'Rolled back row survived'; END IF;
  INSERT INTO public.audit_log(tenant_id,actor_id,action,target_type)
    VALUES(own.tenant_id,own.actor,'test.first','user'),(own.tenant_id,own.actor,'test.second','user');
  SELECT record_hash INTO STRICT first_hash FROM public.audit_log
    WHERE tenant_id=own.tenant_id AND action='test.first' AND previous_hash=prior;
  SELECT record_hash INTO STRICT last_hash FROM public.audit_log
    WHERE tenant_id=own.tenant_id AND action='test.second' AND previous_hash=first_hash;
  IF last_hash IS NULL OR first_hash=last_hash THEN RAISE EXCEPTION 'Missing chained appends'; END IF;

  -- 业务强审计始终跟随事务，即使发行事件的开关关闭也不能丢失。
  PERFORM set_config('edugrade.emit_mutation_outbox','off',true);
  UPDATE public.tenant SET status='disabled' WHERE id=own.tenant_id;
  IF NOT EXISTS(SELECT FROM public.audit_log WHERE action='strong.tenant.update' AND target_id=own.tenant_id
                AND previous_hash=last_hash AND after_value->>'status'='disabled')
     OR EXISTS(SELECT FROM public.event_outbox WHERE aggregate_id=own.tenant_id AND event_type='tenant.update') THEN
    RAISE EXCEPTION 'Outbox disabled lost strong audit or emitted a mutation';
  END IF;
  PERFORM set_config('edugrade.emit_mutation_outbox','on',true);
  UPDATE public.tenant SET status='active' WHERE id=own.tenant_id;
  IF (SELECT count(*) FROM public.audit_log WHERE action='strong.tenant.update' AND target_id=own.tenant_id)<>2
     OR (SELECT count(*) FROM public.event_outbox WHERE aggregate_id=own.tenant_id AND event_type='tenant.update')<>1 THEN
    RAISE EXCEPTION 'Audit or outbox restart mismatch';
  END IF;

  PERFORM set_config('edugrade.tenant_id','maintenance',true);
  INSERT INTO public.audit_log(tenant_id,action,target_type) VALUES(other.tenant_id,'test.maintenance','user');
  IF current_setting('edugrade.tenant_id') IS DISTINCT FROM 'maintenance'
     OR NOT EXISTS(SELECT FROM public.audit_log a JOIN pg_temp.audit_history h ON a.previous_hash=h.record_hash
                   WHERE a.tenant_id=other.tenant_id AND a.action='test.maintenance' AND h.id=other.mark) THEN
    RAISE EXCEPTION 'Maintenance append failed to preserve scope or other tenant tail';
  END IF;
END $$;
