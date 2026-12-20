SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.registration_upload_intent'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR EXISTS (SELECT FROM public.registration_upload_intent) THEN
    RAISE EXCEPTION 'Expected an empty registration intent table with forced RLS';
  END IF;
  IF (SELECT count(*) FROM pg_temp.registration_upload_intent_history)<>2 OR EXISTS (
    SELECT FROM pg_temp.registration_upload_intent_fixture f
    JOIN pg_temp.registration_upload_intent_history h ON h.n=f.n
    LEFT JOIN public.page_registration_run r ON r.id=f.run_id
    LEFT JOIN public.agent_worker_task t ON t.id=f.task_id
    LEFT JOIN public.file_asset a ON a.id=f.legacy_asset_id
    WHERE (to_jsonb(r),to_jsonb(t),to_jsonb(a)) IS DISTINCT FROM (h.run_payload,h.task_payload,h.asset_payload)
  ) THEN
    RAISE EXCEPTION 'Registration migration changed existing runs, tasks, or proxy assets';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.registration_upload_intent_fixture TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

-- 探针按实际写入列插入，权限和策略由当前身份校验。
CREATE FUNCTION pg_temp.insert_registration_upload_intent(input jsonb) RETURNS uuid
LANGUAGE sql AS $$
INSERT INTO public.registration_upload_intent(id,tenant_id,registration_run_id,task_id,attempt_no,slot_kind,slot_key,
  generation,worker_instance_id,lease_sha256,school_id,exam_id,submission_id,uploaded_by,storage_bucket,storage_key,
  size_bytes,sha256,expires_at)
SELECT id,tenant_id,registration_run_id,task_id,attempt_no,slot_kind,slot_key,generation,worker_instance_id,lease_sha256,
  school_id,exam_id,submission_id,uploaded_by,storage_bucket,
  COALESCE(storage_key,'tenant/'||tenant_id::text||'/registration-worker-upload/'||id::text||'.png'),size_bytes,sha256,expires_at
FROM jsonb_populate_record(NULL::public.registration_upload_intent,input)
RETURNING id
$$;

DO $$
DECLARE own pg_temp.registration_upload_intent_fixture%ROWTYPE;
DECLARE other pg_temp.registration_upload_intent_fixture%ROWTYPE;
DECLARE own_input jsonb;
DECLARE other_input jsonb;
DECLARE registered_id uuid;
DECLARE renewed_id uuid;
DECLARE question_id uuid;
DECLARE group_id uuid;
DECLARE other_id uuid;
DECLARE rejected record;
DECLARE violated text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Expected non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.registration_upload_intent_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.registration_upload_intent_fixture WHERE n=2;
  own_input := jsonb_build_object('tenant_id',own.tenant_id,'registration_run_id',own.run_id,'task_id',own.task_id,
    'attempt_no',1,'slot_kind','registered_page','slot_key','page','generation',1,'worker_instance_id','fixture-worker',
    'lease_sha256',repeat('a',64),'school_id',own.school_id,'exam_id',own.exam_id,'submission_id',own.submission_id,
    'uploaded_by',own.user_id,'storage_bucket','registration-fixture','size_bytes',1024,'sha256',repeat('d',64),
    'expires_at',clock_timestamp()+interval '60 seconds');
  other_input := own_input || jsonb_build_object('tenant_id',other.tenant_id,'registration_run_id',other.run_id,
    'task_id',other.task_id,'school_id',other.school_id,'exam_id',other.exam_id,'submission_id',other.submission_id,
    'uploaded_by',other.user_id,'id',gen_random_uuid());

  PERFORM set_config('edugrade.tenant_id','',true);
  BEGIN
    PERFORM pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object('id',gen_random_uuid()));
    RAISE EXCEPTION 'Unscoped registration insert was accepted';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    PERFORM pg_temp.insert_registration_upload_intent(other_input);
    RAISE EXCEPTION 'Cross-tenant registration insert was accepted';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
  FOR rejected IN SELECT * FROM (VALUES
    ('registration_run_id',other.run_id,'fk_registration_upload_source'),
    ('task_id',other.task_id,'fk_registration_upload_task'),
    ('school_id',other.school_id,'fk_registration_upload_school'),
    ('exam_id',other.exam_id,'fk_registration_upload_exam'),
    ('submission_id',other.submission_id,'fk_registration_upload_submission'),
    ('uploaded_by',other.user_id,'fk_registration_upload_actor')
  ) AS foreign_field(name,value,constraint_name) LOOP
    BEGIN
      PERFORM pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object('id',gen_random_uuid(),rejected.name,rejected.value));
      RAISE EXCEPTION 'Cross-tenant registration reference accepted for %',rejected.name;
    EXCEPTION WHEN foreign_key_violation THEN
      GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
      IF violated<>rejected.constraint_name THEN RAISE; END IF;
    END;
  END LOOP;
  FOR rejected IN SELECT * FROM (VALUES
    ('{"slot_kind":"raw_page"}'::jsonb),('{"slot_key":"second-page"}'),
    ('{"slot_kind":"question_crop","slot_key":"question-1"}'),('{"slot_kind":"grading_group_crop","slot_key":" "}'),
    (jsonb_build_object('slot_kind','grading_group_crop','slot_key',repeat('组',43)))
  ) AS invalid_slot(patch) LOOP
    BEGIN
      PERFORM pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object('id',gen_random_uuid())||rejected.patch);
      RAISE EXCEPTION 'Invalid registration slot was accepted: %',rejected.patch;
    EXCEPTION WHEN check_violation THEN
      GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
      IF violated<>'chk_registration_upload_slot' THEN RAISE; END IF;
    END;
  END LOOP;

  -- 针对同一尝试登记三个不同槽位。题与组故意使用相同文本键，数据库仍要保留两个独立引用。
  registered_id := pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object('id',gen_random_uuid()));
  question_id := pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object(
    'id',gen_random_uuid(),'slot_kind','question_crop','slot_key',own.question_id));
  group_id := pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object(
    'id',gen_random_uuid(),'slot_kind','grading_group_crop','slot_key',own.question_id));
  BEGIN
    PERFORM pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object('id',gen_random_uuid(),'generation',2));
    RAISE EXCEPTION 'Two live generations were accepted for one slot';
  EXCEPTION WHEN unique_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'idx_registration_upload_live_slot' THEN RAISE; END IF;
  END;
  UPDATE public.registration_upload_intent SET status='expired',expired_at=clock_timestamp() WHERE id=registered_id;
  BEGIN
    PERFORM pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object('id',gen_random_uuid()));
    RAISE EXCEPTION 'The retired generation number was reused';
  EXCEPTION WHEN unique_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'uq_registration_upload_slot_generation' THEN RAISE; END IF;
  END;
  renewed_id := pg_temp.insert_registration_upload_intent(own_input||jsonb_build_object('id',gen_random_uuid(),'generation',2));
  IF (SELECT count(DISTINCT storage_key) FROM public.registration_upload_intent)<>4 THEN
    RAISE EXCEPTION 'A registration slot was assigned a previously used object key';
  END IF;
  BEGIN
    UPDATE public.registration_upload_intent SET status='verified' WHERE id=renewed_id;
    RAISE EXCEPTION 'Verified without a verification time';
  EXCEPTION WHEN check_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'chk_registration_upload_status' THEN RAISE; END IF;
  END;
  UPDATE public.registration_upload_intent SET status='verified',verified_at=clock_timestamp() WHERE id IN (question_id,group_id);
  BEGIN
    UPDATE public.registration_upload_intent SET status='committed',committed_at=clock_timestamp(),file_asset_id=other.legacy_asset_id
    WHERE id=question_id;
    RAISE EXCEPTION 'Committed to a cross-tenant asset';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'fk_registration_upload_asset' THEN RAISE; END IF;
  END;
  UPDATE public.registration_upload_intent SET status='committed',committed_at=clock_timestamp(),file_asset_id=own.legacy_asset_id
  WHERE id IN (question_id,group_id);
  IF (SELECT count(*) FROM public.registration_upload_intent WHERE file_asset_id=own.legacy_asset_id AND status='committed')<>2
    OR has_column_privilege(current_user,'public.registration_upload_intent','slot_key','UPDATE')
    OR has_column_privilege(current_user,'public.registration_upload_intent','expires_at','UPDATE')
    OR has_column_privilege(current_user,'public.registration_upload_intent','status','INSERT')
    OR has_table_privilege(current_user,'public.registration_upload_intent','DELETE') THEN
    RAISE EXCEPTION 'Legacy same-run deduplication or immutable intent grants were not preserved';
  END IF;
  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  other_id := pg_temp.insert_registration_upload_intent(other_input);
  UPDATE public.registration_upload_intent SET status='verified',verified_at=clock_timestamp() WHERE id=renewed_id;
  IF FOUND OR (SELECT count(*) FROM public.registration_upload_intent)<>1 THEN
    RAISE EXCEPTION 'Contexts can modify or read another tenant intent';
  END IF;
  PERFORM set_config('edugrade.tenant_id','maintenance',true);
  IF (SELECT count(*) FROM public.registration_upload_intent)<>5 THEN
    RAISE EXCEPTION 'Explicit maintenance could not see both registration tenants';
  END IF;
  PERFORM set_config('edugrade.tenant_id','',true);
  IF EXISTS (SELECT FROM public.registration_upload_intent WHERE id IN (renewed_id,other_id)) THEN
    RAISE EXCEPTION 'Unscoped session leaked registration intent visibility';
  END IF;
END $$;
