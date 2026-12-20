SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.capture_decode_upload_intent'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) OR EXISTS (SELECT FROM public.capture_decode_upload_intent) THEN
    RAISE EXCEPTION 'Expected a new empty table with forced tenant policies';
  END IF;
  IF (SELECT count(*) FROM pg_temp.capture_decode_intent_history)<>2 OR EXISTS (
    SELECT FROM pg_temp.capture_decode_intent_fixture f
    JOIN pg_temp.capture_decode_intent_history h ON h.n=f.n
    LEFT JOIN public.agent_worker_task t ON t.id=f.task_id
    LEFT JOIN public.capture_file c ON c.id=f.file_id
    LEFT JOIN public.agent_worker_task_attempt a ON a.tenant_id=f.tenant_id AND a.task_id=f.task_id AND a.attempt_no=1
    WHERE (to_jsonb(t),to_jsonb(c),to_jsonb(a)) IS DISTINCT FROM (h.task_payload,h.file_payload,h.attempt_payload)
  ) THEN
    RAISE EXCEPTION 'Decode migration rewrote existing files, tasks, or attempts';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.capture_decode_intent_fixture TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

-- SQL 函数只用于让测试变换输入字段，仍以受限调用方身份执行插入。
CREATE FUNCTION pg_temp.insert_capture_decode_intent(input jsonb) RETURNS uuid
LANGUAGE sql
AS $$
INSERT INTO public.capture_decode_upload_intent(id,tenant_id,capture_file_id,task_id,attempt_no,page_no,generation,
  worker_instance_id,lease_sha256,school_id,exam_id,uploaded_by,storage_bucket,storage_key,content_type,size_bytes,sha256,width,height,expires_at)
SELECT id,tenant_id,capture_file_id,task_id,attempt_no,page_no,generation,worker_instance_id,lease_sha256,school_id,exam_id,uploaded_by,
  storage_bucket,COALESCE(storage_key,'tenant/'||tenant_id::text||'/capture-worker-upload/'||id::text||'.png'),
  content_type,size_bytes,sha256,width,height,expires_at
FROM jsonb_populate_record(NULL::public.capture_decode_upload_intent,input)
RETURNING id
$$;

DO $$
DECLARE own pg_temp.capture_decode_intent_fixture%ROWTYPE;
DECLARE other pg_temp.capture_decode_intent_fixture%ROWTYPE;
DECLARE own_input jsonb;
DECLARE other_input jsonb;
DECLARE expired_id uuid;
DECLARE reused_id uuid;
DECLARE same_content_id uuid;
DECLARE own_asset_intent_id uuid;
DECLARE next_attempt_id uuid;
DECLARE other_intent_id uuid;
DECLARE rejected record;
DECLARE violated text;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Expected the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.capture_decode_intent_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.capture_decode_intent_fixture WHERE n=2;
  own_input := jsonb_build_object('tenant_id',own.tenant_id,'capture_file_id',own.file_id,'task_id',own.task_id,
    'attempt_no',1,'page_no',1,'generation',1,'worker_instance_id','fixture-instance','lease_sha256',repeat('a',64),
    'school_id',own.school_id,'exam_id',own.exam_id,'uploaded_by',own.user_id,'storage_bucket','capture-decode-fixture',
    'content_type','image/png','size_bytes',1024,'sha256',repeat('b',64),'width',1241,'height',1560,
    'expires_at',clock_timestamp()+interval '60 seconds');
  other_input := own_input || jsonb_build_object('tenant_id',other.tenant_id,'capture_file_id',other.file_id,'task_id',other.task_id,
    'school_id',other.school_id,'exam_id',other.exam_id,'uploaded_by',other.user_id,'id',gen_random_uuid());

  PERFORM set_config('edugrade.tenant_id','',true);
  BEGIN
    PERFORM pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid()));
    RAISE EXCEPTION 'Unscoped intent insert was accepted';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    PERFORM pg_temp.insert_capture_decode_intent(other_input);
    RAISE EXCEPTION 'Cross-tenant intent insert was accepted';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
  -- 每个异租户 ID 均真实存在。使用本租户作用域插入时，须由复合外键拒绝串接。
  FOR rejected IN SELECT * FROM (VALUES
    ('capture_file_id',other.file_id,'fk_capture_decode_upload_source'),
    ('task_id',other.task_id,'fk_capture_decode_upload_task'),
    ('school_id',other.school_id,'fk_capture_decode_upload_school'),
    ('exam_id',other.exam_id,'fk_capture_decode_upload_exam'),
    ('uploaded_by',other.user_id,'fk_capture_decode_upload_actor')
  ) AS foreign_field(name,value,constraint_name) LOOP
    BEGIN
      PERFORM pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid(),rejected.name,rejected.value));
      RAISE EXCEPTION 'Cross-tenant reference was accepted for %',rejected.name;
    EXCEPTION WHEN foreign_key_violation THEN
      GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
      IF violated<>rejected.constraint_name THEN RAISE; END IF;
    END;
  END LOOP;
  FOR rejected IN SELECT * FROM (VALUES
    ('{"page_no":0}'::jsonb),('{"page_no":501}'),('{"generation":0}'),('{"attempt_no":0}'),
    ('{"content_type":"image/jpeg"}'),('{"size_bytes":0}'),('{"width":0}'),('{"height":0}'),
    ('{"sha256":"unknown"}'),('{"lease_sha256":"unknown"}'),('{"storage_key":"other/path.png"}')
  ) AS invalid_value(patch) LOOP
    BEGIN
      PERFORM pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid())||rejected.patch);
      RAISE EXCEPTION 'Invalid intent input was accepted: %',rejected.patch;
    EXCEPTION WHEN check_violation THEN
      NULL;
    END;
  END LOOP;

  -- 同一次尝试的不同页可登记相同内容；同一个页号要先失效旧代才能用新键。
  expired_id := pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid(),'sha256',repeat('c',64)));
  reused_id := pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid(),'page_no',500));
  same_content_id := pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid(),'page_no',2));
  BEGIN
    PERFORM pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid(),'generation',2));
    RAISE EXCEPTION 'Two current generations were accepted for one page';
  EXCEPTION WHEN unique_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'idx_capture_decode_upload_live_slot' THEN RAISE; END IF;
  END;
  UPDATE public.capture_decode_upload_intent SET status='expired',expired_at=clock_timestamp() WHERE id=expired_id;
  BEGIN
    PERFORM pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid()));
    RAISE EXCEPTION 'Reused the generation number after expiration';
  EXCEPTION WHEN unique_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'uq_capture_decode_upload_slot_generation' THEN RAISE; END IF;
  END;
  own_asset_intent_id := pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid(),'generation',2,'sha256',repeat('c',64)));
  next_attempt_id := pg_temp.insert_capture_decode_intent(own_input||jsonb_build_object('id',gen_random_uuid(),
    'attempt_no',2,'lease_sha256',repeat('d',64)));
  IF (SELECT count(DISTINCT storage_key) FROM public.capture_decode_upload_intent)<>5 THEN
    RAISE EXCEPTION 'An upload intent generation reused a storage key';
  END IF;

  BEGIN
    UPDATE public.capture_decode_upload_intent SET status='verified' WHERE id=reused_id;
    RAISE EXCEPTION 'Verified state without verification time';
  EXCEPTION WHEN check_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'chk_capture_decode_upload_status' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.capture_decode_upload_intent SET status='uploaded' WHERE id=reused_id;
    RAISE EXCEPTION 'Unknown state was accepted';
  EXCEPTION WHEN check_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'chk_capture_decode_upload_status' THEN RAISE; END IF;
  END;
  UPDATE public.capture_decode_upload_intent SET status='verified',verified_at=clock_timestamp()
  WHERE id IN (reused_id,same_content_id,own_asset_intent_id);
  BEGIN
    UPDATE public.capture_decode_upload_intent SET status='committed',committed_at=clock_timestamp() WHERE id=reused_id;
    RAISE EXCEPTION 'Committed without asset';
  EXCEPTION WHEN check_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'chk_capture_decode_upload_status' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.capture_decode_upload_intent SET status='committed',committed_at=clock_timestamp(),file_asset_id=other.output_asset_id
    WHERE id=reused_id;
    RAISE EXCEPTION 'Committed to another tenant asset';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'fk_capture_decode_upload_asset' THEN RAISE; END IF;
  END;
  UPDATE public.capture_decode_upload_intent SET status='committed',committed_at=clock_timestamp(),file_asset_id=own.output_asset_id,
    cleanup_retry_after=clock_timestamp()+interval '15 minutes' WHERE id=reused_id;
  UPDATE public.capture_decode_upload_intent SET status='committed',committed_at=clock_timestamp(),file_asset_id=own.output_asset_id
    WHERE id=same_content_id;
  INSERT INTO public.file_asset(id,tenant_id,school_id,exam_id,owner_type,owner_id,original_name,content_type,size_bytes,
    hash_sha256,storage_bucket,storage_key,visibility,uploaded_by,lifecycle_status)
  SELECT id,tenant_id,school_id,exam_id,'capture_page_decoded',capture_file_id,'direct.png',content_type,size_bytes,sha256,
    storage_bucket,storage_key,'private',uploaded_by,'active' FROM public.capture_decode_upload_intent WHERE id=own_asset_intent_id;
  UPDATE public.capture_decode_upload_intent SET status='committed',committed_at=clock_timestamp(),file_asset_id=id WHERE id=own_asset_intent_id;
  BEGIN
    UPDATE public.capture_decode_upload_intent SET cleanup_retry_after=clock_timestamp()+interval '15 minutes' WHERE id=own_asset_intent_id;
    RAISE EXCEPTION 'Accepted cleanup for a committed intent with its own object';
  EXCEPTION WHEN check_violation THEN
    GET STACKED DIAGNOSTICS violated = CONSTRAINT_NAME;
    IF violated<>'chk_capture_decode_upload_cleanup' THEN RAISE; END IF;
  END;
  IF has_column_privilege(current_user,'public.capture_decode_upload_intent','lease_sha256','UPDATE')
    OR has_column_privilege(current_user,'public.capture_decode_upload_intent','expires_at','UPDATE')
    OR has_column_privilege(current_user,'public.capture_decode_upload_intent','status','INSERT')
    OR has_table_privilege(current_user,'public.capture_decode_upload_intent','DELETE') THEN
    RAISE EXCEPTION 'Runtime can rewrite frozen upload details or bypass initial state';
  END IF;

  -- 保留意图历史的同时，既有维护流程仍可删除已被后续尝试替代的尝试行。
  PERFORM set_config('edugrade.tenant_id','maintenance',true);
  DELETE FROM public.agent_worker_task_attempt WHERE tenant_id=own.tenant_id AND task_id=own.task_id AND attempt_no=1;
  IF NOT FOUND OR NOT EXISTS (SELECT FROM public.capture_decode_upload_intent WHERE id=expired_id AND attempt_no=1) THEN
    RAISE EXCEPTION 'Superseded attempt pruning lost the upload receipt';
  END IF;
  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  other_intent_id := pg_temp.insert_capture_decode_intent(other_input);
  UPDATE public.capture_decode_upload_intent SET status='verified',verified_at=clock_timestamp() WHERE id=next_attempt_id;
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected<>0 OR (SELECT count(*) FROM public.capture_decode_upload_intent)<>1 THEN
    RAISE EXCEPTION 'Other tenant read or modified unrelated intents';
  END IF;
  PERFORM set_config('edugrade.tenant_id','maintenance',true);
  IF (SELECT count(*) FROM public.capture_decode_upload_intent)<>6 THEN
    RAISE EXCEPTION 'Explicit maintenance could not inspect both tenants';
  END IF;
  PERFORM set_config('edugrade.tenant_id','',true);
  IF EXISTS (SELECT FROM public.capture_decode_upload_intent WHERE id IN (reused_id,other_intent_id)) THEN
    RAISE EXCEPTION 'Unscoped session retained upload visibility';
  END IF;
END $$;
