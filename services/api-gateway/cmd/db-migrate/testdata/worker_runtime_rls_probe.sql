SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE worker_fixture AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS queued_id,
  gen_random_uuid() AS running_id,gen_random_uuid() AS done_id
FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic worker tenant','active' FROM pg_temp.worker_fixture;

-- 两所学校使用相同的幂等键。成功任务已经清理早期失败尝试，只保留第三次尝试及其成功回执。
INSERT INTO public.agent_worker_task(id,tenant_id,task_type,queue_name,source_type,source_id,status,
  payload_schema_version,idempotency_key,attempt_count,lease_token,lease_expires_at,worker_service,worker_instance_id,
  result,result_schema_version,result_payload_hash,completed_at)
SELECT id,tenant_id,'layout','page-processing','synthetic',gen_random_uuid(),state,
  'synthetic-v1',state,attempts,
  CASE WHEN attempts>0 THEN 'lease-'||n||'-'||state END,
  CASE WHEN state='running' THEN now()+interval '30 minutes' END,
  CASE WHEN attempts>0 THEN 'page-processing' END,
  CASE WHEN attempts>0 THEN 'worker-'||n END,
  CASE WHEN state='succeeded' THEN jsonb_build_object('source',n) ELSE '{}'::jsonb END,
  CASE WHEN state='succeeded' THEN 'synthetic-result-v1' END,
  CASE WHEN state='succeeded' THEN repeat(n::text,64) END,
  CASE WHEN state='succeeded' THEN now() END
FROM pg_temp.worker_fixture f CROSS JOIN LATERAL
  (VALUES(f.queued_id,'queued',0),(f.running_id,'running',1),(f.done_id,'succeeded',3)) AS t(id,state,attempts);
INSERT INTO public.agent_worker_task_attempt(tenant_id,task_id,attempt_no,worker_service,worker_instance_id,lease_token,status,completed_at)
SELECT t.tenant_id,t.id,t.attempt_count,t.worker_service,t.worker_instance_id,t.lease_token,t.status,t.completed_at
FROM pg_temp.worker_fixture f JOIN public.agent_worker_task t ON t.id IN (f.running_id,f.done_id);

CREATE TEMP TABLE worker_history AS
SELECT 'agent_worker_task'::text AS table_name,t.id,t.tenant_id,to_jsonb(t) AS payload
FROM pg_temp.worker_fixture f JOIN public.agent_worker_task t ON t.id IN (f.queued_id,f.running_id,f.done_id)
UNION ALL SELECT 'agent_worker_task_attempt',a.id,a.tenant_id,to_jsonb(a)
FROM pg_temp.worker_fixture f JOIN public.agent_worker_task_attempt a ON a.task_id IN (f.running_id,f.done_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid IN ('public.agent_worker_task'::regclass,'public.agent_worker_task_attempt'::regclass)
      AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>2
    OR (SELECT count(*) FROM pg_temp.worker_history)<>10 THEN
    RAISE EXCEPTION 'Expected two forced policies, six tasks and four attempts';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.worker_fixture,pg_temp.worker_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.worker_fixture%ROWTYPE;
DECLARE other pg_temp.worker_fixture%ROWTYPE;
DECLARE scope text;
DECLARE item record;
DECLARE actual jsonb;
DECLARE changed bigint;
DECLARE bad_fk text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Probe must use the non-bypass runtime role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.worker_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.worker_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY[own.tenant_id::text,'00000000-0000-0000-0000-000000000001',
      'unscoped',other.tenant_id::text,'maintenance',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR item IN SELECT * FROM pg_temp.worker_history LOOP
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1',item.table_name) INTO actual USING item.id;
      IF scope IN (item.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM item.payload THEN RAISE EXCEPTION 'Historical % row changed',item.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected % visibility',item.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE id=$1',item.table_name) USING item.id;
        GET DIAGNOSTICS changed=ROW_COUNT;
        IF changed<>0 THEN RAISE EXCEPTION 'Unexpected % update',item.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',item.table_name) USING item.id;
        GET DIAGNOSTICS changed=ROW_COUNT;
        IF changed<>0 THEN RAISE EXCEPTION 'Unexpected % delete',item.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  BEGIN
    INSERT INTO public.agent_worker_task(tenant_id,task_type,queue_name,source_type,source_id,payload_schema_version,idempotency_key)
    VALUES(other.tenant_id,'layout','page-processing','synthetic',gen_random_uuid(),'synthetic-v1','foreign-task');
    RAISE EXCEPTION 'Unexpected foreign task insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.agent_worker_task_attempt(tenant_id,task_id,attempt_no,worker_service,worker_instance_id,lease_token,status)
    VALUES(other.tenant_id,other.running_id,2,'page-processing','worker','fixture','leased');
    RAISE EXCEPTION 'Unexpected foreign attempt insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.agent_worker_task_attempt(tenant_id,task_id,attempt_no,worker_service,worker_instance_id,lease_token,status)
    VALUES(own.tenant_id,other.running_id,2,'page-processing','worker','fixture','leased');
    RAISE EXCEPTION 'Attempt accepted another tenant as parent';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS bad_fk=CONSTRAINT_NAME;
    IF bad_fk<>'fk_agent_worker_attempt_task' THEN RAISE; END IF;
  END;
END $$;
