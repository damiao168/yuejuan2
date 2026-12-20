SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE ocr_fixture AS
SELECT n,tenant_id,actor_id,submission_id,page_id,asset_id,gen_random_uuid() AS done_id,gen_random_uuid() AS active_id
FROM pg_temp.processing_fixture;
INSERT INTO public.ocr_task(id,tenant_id,submission_id,status,engine,engine_version,min_confidence,requested_by,
  idempotency_key,worker_id,attempt_count,result_count,started_at,completed_at,completion_payload_hash)
SELECT id,tenant_id,submission_id,state,'synthetic','v1',0.8,actor_id,'ocr-history-'||state,'shared-worker',
  CASE WHEN state='completed' THEN 2 ELSE 0 END,
  CASE WHEN state='completed' THEN 1 ELSE 0 END,now()-interval '1 minute',
  CASE WHEN state='completed' THEN now() END,
  CASE WHEN state='completed' THEN repeat(n::text,64) END
FROM pg_temp.ocr_fixture f CROSS JOIN LATERAL
  (VALUES(f.done_id,'completed'),(f.active_id,'processing')) AS t(id,state);
INSERT INTO public.ocr_result(tenant_id,ocr_task_id,submission_id,submission_page_id,text,bbox,confidence,
  ocr_engine,ocr_version,source_image_file_id)
SELECT tenant_id,done_id,submission_id,page_id,'synthetic-'||n,'[0.1,0.2,0.3,0.4]',0.9,'synthetic','v1',asset_id
FROM pg_temp.ocr_fixture;
INSERT INTO public.agent_worker_heartbeat(tenant_id,worker_service,worker_instance_id,queue_name,last_seen_at,metadata)
SELECT tenant_id,'ocr-worker','shared-worker','ocr',now()-n*interval '1 second',
  jsonb_build_object('state','running','progress',n) FROM pg_temp.ocr_fixture;

CREATE TEMP TABLE ocr_history AS
SELECT f.tenant_id,to_jsonb(d) AS done,to_jsonb(a) AS active,to_jsonb(r) AS result,to_jsonb(h) AS heartbeat
FROM pg_temp.ocr_fixture f
JOIN public.ocr_task d ON d.id=f.done_id
JOIN public.ocr_task a ON a.id=f.active_id
JOIN public.ocr_result r ON r.ocr_task_id=d.id
JOIN public.agent_worker_heartbeat h ON h.tenant_id=f.tenant_id AND h.worker_instance_id='shared-worker';

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.ocr_task'::regclass,'public.agent_worker_heartbeat'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>2
    OR (SELECT count(*) FROM pg_temp.ocr_history)<>2
    OR (SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN (
        'fk_ocr_task_submission_tenant','fk_ocr_task_requested_by_tenant','fk_ocr_result_ocr_task_tenant'))<>3 THEN
    RAISE EXCEPTION 'Expected forced OCR and heartbeat policies, both histories and three validated tenant keys';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.ocr_fixture,pg_temp.ocr_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.ocr_fixture%ROWTYPE;
DECLARE other pg_temp.ocr_fixture%ROWTYPE;
DECLARE history record;
DECLARE scope text;
DECLARE visible boolean;
DECLARE changed bigint;
DECLARE bad_fk text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Probe must use the non-bypass runtime role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.ocr_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.ocr_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['unscoped',own.tenant_id::text,other.tenant_id::text,
      'maintenance','00000000-0000-0000-0000-000000000001',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.ocr_history JOIN pg_temp.ocr_fixture USING (tenant_id) LOOP
      visible:=scope IN (history.tenant_id::text,'maintenance');
      IF (SELECT to_jsonb(d) FROM public.ocr_task d WHERE d.id=history.done_id)
          IS DISTINCT FROM (CASE WHEN visible THEN history.done END)
        OR (SELECT to_jsonb(a) FROM public.ocr_task a WHERE a.id=history.active_id)
          IS DISTINCT FROM (CASE WHEN visible THEN history.active END)
        OR (SELECT to_jsonb(r) FROM public.ocr_result r WHERE r.ocr_task_id=history.done_id)
          IS DISTINCT FROM (CASE WHEN visible THEN history.result END)
        OR (SELECT to_jsonb(h) FROM public.agent_worker_heartbeat h
            WHERE h.tenant_id=history.tenant_id AND h.worker_instance_id='shared-worker')
          IS DISTINCT FROM (CASE WHEN visible THEN history.heartbeat END) THEN
        RAISE EXCEPTION 'Incorrect visibility or modified OCR history and heartbeat';
      END IF;
    END LOOP;
  END LOOP;

  UPDATE public.ocr_task SET status='failed' WHERE id=other.active_id;
  GET DIAGNOSTICS changed=ROW_COUNT;
  IF changed<>0 THEN RAISE EXCEPTION 'Unexpected foreign OCR update'; END IF;
  DELETE FROM public.agent_worker_heartbeat WHERE tenant_id=other.tenant_id;
  GET DIAGNOSTICS changed=ROW_COUNT;
  IF changed<>0 THEN RAISE EXCEPTION 'Unexpected foreign heartbeat deletion'; END IF;
  BEGIN
    INSERT INTO public.ocr_task(tenant_id,submission_id,status,engine,engine_version,min_confidence,requested_by)
    VALUES(other.tenant_id,other.submission_id,'queued','synthetic','v1',0.8,other.actor_id);
    RAISE EXCEPTION 'Unexpected foreign OCR insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.agent_worker_heartbeat(tenant_id,worker_service,worker_instance_id,queue_name,last_seen_at)
    VALUES(other.tenant_id,'ocr-worker','shared-worker','ocr',now())
    ON CONFLICT (tenant_id,worker_service,worker_instance_id,queue_name) DO UPDATE SET last_seen_at=EXCLUDED.last_seen_at;
    RAISE EXCEPTION 'Unexpected foreign heartbeat upsert';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    UPDATE public.ocr_task SET submission_id=other.submission_id WHERE id=own.active_id;
    RAISE EXCEPTION 'OCR task accepted another tenant submission';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS bad_fk=CONSTRAINT_NAME;
    IF bad_fk<>'fk_ocr_task_submission_tenant' THEN RAISE; END IF;
  END;
END $$;
