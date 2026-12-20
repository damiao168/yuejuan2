SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE orchestration_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,actor_id,exam_id,gen_random_uuid() AS run_id,gen_random_uuid() AS task_id,gen_random_uuid() AS job_id
FROM pg_temp.question_material_fixture;

INSERT INTO public.orchestration_run(id,tenant_id,workflow_type,target_type,target_id,status,created_by)
SELECT run_id,tenant_id,'review_pipeline','exam',exam_id,'running',actor_id FROM pg_temp.orchestration_fixture;
INSERT INTO public.agent_task(id,tenant_id,orchestration_run_id,agent_type,status,input_ref,created_by)
SELECT task_id,tenant_id,run_id,'evidence_check_agent','queued',jsonb_build_object('source',n),actor_id
FROM pg_temp.orchestration_fixture;
INSERT INTO public.agent_job(id,tenant_id,job_type,target_type,target_id,status,result,created_by)
SELECT job_id,tenant_id,'evidence_check','ai_grade',gen_random_uuid(),'passed',jsonb_build_object('evidence',n),actor_id
FROM pg_temp.orchestration_fixture;

CREATE TEMP TABLE orchestration_history ON COMMIT PRESERVE ROWS AS
SELECT 'orchestration_run'::text AS table_name,r.id,r.tenant_id,to_jsonb(r) AS payload
FROM public.orchestration_run r JOIN pg_temp.orchestration_fixture f ON f.run_id=r.id
UNION ALL SELECT 'agent_task',t.id,t.tenant_id,to_jsonb(t)
FROM public.agent_task t JOIN pg_temp.orchestration_fixture f ON f.task_id=t.id
UNION ALL SELECT 'agent_job',j.id,j.tenant_id,to_jsonb(j)
FROM public.agent_job j JOIN pg_temp.orchestration_fixture f ON f.job_id=j.id;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.orchestration_run'::regclass,'public.agent_task'::regclass,'public.agent_job'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>3
    OR (SELECT count(*) FROM pg_temp.orchestration_history)<>6
    OR NOT EXISTS (SELECT FROM pg_constraint WHERE conname='agent_task_tenant_orchestration_run_fkey' AND convalidated)
  THEN
    RAISE EXCEPTION 'Expected three forced policies, six historical rows and a validated parent relationship';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.orchestration_fixture,pg_temp.orchestration_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.orchestration_fixture%ROWTYPE;
DECLARE other pg_temp.orchestration_fixture%ROWTYPE;
DECLARE history_row record;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE rows_updated bigint;
DECLARE failed_parent text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture did not use the non-bypass application role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.orchestration_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.orchestration_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.orchestration_history LOOP
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1',history_row.table_name) INTO actual USING history_row.id;
      IF scope IN (history_row.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history_row.payload THEN RAISE EXCEPTION 'Historical % field changed',history_row.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected % visibility',history_row.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET updated_at=updated_at WHERE id=$1',history_row.table_name) USING history_row.id;
        GET DIAGNOSTICS rows_updated=ROW_COUNT;
        IF rows_updated<>0 THEN RAISE EXCEPTION 'Unexpected % write',history_row.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history_row.table_name) USING history_row.id;
        GET DIAGNOSTICS rows_updated=ROW_COUNT;
        IF rows_updated<>0 THEN RAISE EXCEPTION 'Unexpected % delete',history_row.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    BEGIN
      INSERT INTO public.orchestration_run(tenant_id,workflow_type,target_type,target_id,status,created_by)
      VALUES(other.tenant_id,'review_pipeline','exam',other.exam_id,'created',other.actor_id);
      RAISE EXCEPTION 'Unexpected foreign orchestration insertion';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    BEGIN
      INSERT INTO public.agent_task(tenant_id,orchestration_run_id,agent_type,status,created_by)
      VALUES(other.tenant_id,other.run_id,'evidence_check_agent','queued',other.actor_id);
      RAISE EXCEPTION 'Unexpected foreign task insertion';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    BEGIN
      INSERT INTO public.agent_job(tenant_id,job_type,target_type,target_id,status,created_by)
      VALUES(other.tenant_id,'evidence_check','ai_grade',gen_random_uuid(),'passed',other.actor_id);
      RAISE EXCEPTION 'Unexpected foreign evidence job insertion';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
  END LOOP;

  -- 子行使用已授权租户时，RLS 本身无法检查父行，所以须单独核对组合外键。
  BEGIN
    INSERT INTO public.agent_task(tenant_id,orchestration_run_id,agent_type,status,created_by)
    VALUES(own.tenant_id,other.run_id,'evidence_check_agent','queued',own.actor_id);
    RAISE EXCEPTION 'Task linked to a different tenant run';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS failed_parent=CONSTRAINT_NAME;
    IF failed_parent<>'agent_task_tenant_orchestration_run_fkey' THEN RAISE; END IF;
  END;
  UPDATE public.orchestration_run SET status='completed' WHERE id=own.run_id;
  UPDATE public.agent_task SET status='succeeded' WHERE id=own.task_id;
  UPDATE public.agent_job SET status='warning' WHERE id=own.job_id;
  IF NOT EXISTS (
    SELECT FROM public.orchestration_run r JOIN public.agent_task t ON t.tenant_id=r.tenant_id AND t.orchestration_run_id=r.id
    JOIN public.agent_job j ON j.tenant_id=r.tenant_id
    WHERE r.id=own.run_id AND t.id=own.task_id AND j.id=own.job_id
      AND r.status='completed' AND t.status='succeeded' AND j.status='warning'
  ) THEN
    RAISE EXCEPTION 'Same tenant writes or run relationship were lost';
  END IF;
END $$;
