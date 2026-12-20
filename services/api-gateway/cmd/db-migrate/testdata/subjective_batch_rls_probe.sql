SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE subjective_batch_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,actor_id,exam_id,segment_id,question_id,gen_random_uuid() AS batch_id,
  gen_random_uuid() AS scoring_run_id,gen_random_uuid() AS subjective_run_id
FROM pg_temp.grading_answer_rule_fixture;

INSERT INTO public.scoring_run(id,tenant_id,exam_id,idempotency_key,status,started_by)
SELECT scoring_run_id,tenant_id,exam_id,'synthetic-history','processing',actor_id FROM pg_temp.subjective_batch_fixture;
INSERT INTO public.subjective_grading_batch(id,tenant_id,scoring_run_id,idempotency_key,status,segment_ids,total_count,created_by,command_request_hash)
SELECT batch_id,tenant_id,CASE WHEN n=1 THEN scoring_run_id END,'synthetic-batch','processing',jsonb_build_array(segment_id),1,actor_id,repeat(n::text,64)
FROM pg_temp.subjective_batch_fixture;
INSERT INTO public.subjective_grading_run(id,tenant_id,batch_id,answer_segment_id,answer_version,question_id,rubric_version,model_version,prompt_version,request_id,status)
SELECT subjective_run_id,tenant_id,batch_id,segment_id,'v1',question_id,'r1','v1','p1','synthetic-job','queued'
FROM pg_temp.subjective_batch_fixture;
INSERT INTO public.subjective_batch_enqueue_plan(tenant_id,batch_id,actor_id,command_id,request_hash,runs,completed_at)
SELECT tenant_id,batch_id,actor_id,'synthetic-plan',repeat(n::text,64),
  jsonb_build_array(jsonb_build_object('batch_id',batch_id,'answer_segment_id',segment_id,'request_id','synthetic-job')),
  CASE WHEN n=2 THEN now() END
FROM pg_temp.subjective_batch_fixture;

CREATE TEMP TABLE subjective_batch_history ON COMMIT PRESERVE ROWS AS
SELECT 'subjective_grading_batch'::text AS table_name,b.id AS batch_id,b.tenant_id,to_jsonb(b) AS payload
FROM pg_temp.subjective_batch_fixture f JOIN public.subjective_grading_batch b ON b.id=f.batch_id
UNION ALL SELECT 'subjective_batch_enqueue_plan',p.batch_id,p.tenant_id,to_jsonb(p)
FROM pg_temp.subjective_batch_fixture f JOIN public.subjective_batch_enqueue_plan p ON p.tenant_id=f.tenant_id AND p.batch_id=f.batch_id;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.subjective_grading_batch'::regclass,'public.subjective_batch_enqueue_plan'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>2
    OR (SELECT count(*) FROM pg_temp.subjective_batch_history)<>4
    OR (SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN ('subjective_batch_tenant_creator_fkey',
      'subjective_batch_tenant_scoring_run_fkey','subjective_enqueue_plan_tenant_actor_fkey','subjective_run_tenant_batch_fkey'))<>4 THEN
    RAISE EXCEPTION 'Expected two forced policies, four historical rows and four validated foreign keys';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.subjective_batch_fixture,pg_temp.subjective_batch_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.subjective_batch_fixture%ROWTYPE;
DECLARE other pg_temp.subjective_batch_fixture%ROWTYPE;
DECLARE history_row record;
DECLARE scope text;
DECLARE row_key text;
DECLARE actual jsonb;
DECLARE clone jsonb;
DECLARE rows_affected bigint;
DECLARE bad_fk text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture did not use the non-bypass application role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.subjective_batch_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.subjective_batch_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.subjective_batch_history LOOP
      row_key:=CASE WHEN history_row.table_name='subjective_grading_batch' THEN 'id' ELSE 'batch_id' END;
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE %I=$1',history_row.table_name,row_key) INTO actual USING history_row.batch_id;
      IF scope IN (history_row.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history_row.payload THEN RAISE EXCEPTION 'Historical % field changed',history_row.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected % visibility',history_row.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE %I=$1',history_row.table_name,row_key) USING history_row.batch_id;
        GET DIAGNOSTICS rows_affected=ROW_COUNT;
        IF rows_affected<>0 THEN RAISE EXCEPTION 'Unexpected % update',history_row.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE %I=$1',history_row.table_name,row_key) USING history_row.batch_id;
        GET DIAGNOSTICS rows_affected=ROW_COUNT;
        IF rows_affected<>0 THEN RAISE EXCEPTION 'Unexpected % delete',history_row.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  SELECT payload || jsonb_build_object('id',gen_random_uuid(),'idempotency_key','foreign-batch')
    INTO STRICT clone FROM pg_temp.subjective_batch_history WHERE batch_id=other.batch_id AND table_name='subjective_grading_batch';
  BEGIN
    INSERT INTO public.subjective_grading_batch SELECT (jsonb_populate_record(NULL::public.subjective_grading_batch,clone)).*;
    RAISE EXCEPTION 'Unexpected foreign batch insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.subjective_batch_enqueue_plan (tenant_id,batch_id,actor_id,command_id,request_hash,runs)
    VALUES(other.tenant_id,other.batch_id,other.actor_id,'foreign-insert',repeat('a',64),'[]');
    RAISE EXCEPTION 'Unexpected foreign plan insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;

  BEGIN
    UPDATE public.subjective_grading_batch SET created_by=other.actor_id WHERE id=own.batch_id;
    RAISE EXCEPTION 'Batch accepted another tenant creator';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS bad_fk=CONSTRAINT_NAME;
    IF bad_fk<>'subjective_batch_tenant_creator_fkey' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.subjective_batch_enqueue_plan SET actor_id=other.actor_id WHERE batch_id=own.batch_id;
    RAISE EXCEPTION 'Enqueue plan accepted another tenant actor';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS bad_fk=CONSTRAINT_NAME;
    IF bad_fk<>'subjective_enqueue_plan_tenant_actor_fkey' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.subjective_grading_run SET batch_id=other.batch_id WHERE id=own.subjective_run_id;
    RAISE EXCEPTION 'Grading run accepted another tenant batch';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS bad_fk=CONSTRAINT_NAME;
    IF bad_fk<>'subjective_run_tenant_batch_fkey' THEN RAISE; END IF;
  END;

  UPDATE public.subjective_batch_enqueue_plan SET completed_at=now() WHERE batch_id=own.batch_id;
  IF NOT FOUND OR NOT EXISTS (SELECT FROM public.subjective_batch_enqueue_plan WHERE batch_id=own.batch_id AND completed_at IS NOT NULL) THEN
    RAISE EXCEPTION 'Owned enqueue plan could not finish';
  END IF;
END $$;
