SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['capture_upload_session','capture_upload_chunk'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=to_regclass('public.'||target) AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) THEN RAISE EXCEPTION 'Missing forced tenant policy on %',target; END IF;
  END LOOP;
  IF (SELECT count(*) FROM pg_temp.capture_upload_rls_history)<>2 THEN
    RAISE EXCEPTION 'Expected both historical uploads and their chunks';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.capture_upload_rls_fixture,pg_temp.capture_upload_rls_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.capture_upload_rls_fixture%ROWTYPE;
  other pg_temp.capture_upload_rls_fixture%ROWTYPE;
  history pg_temp.capture_upload_rls_history%ROWTYPE;
  scope text;
  saved_session jsonb;
  saved_chunk jsonb;
  affected int;
  fresh uuid := gen_random_uuid();
  tail bytea := decode('7a','hex');
  statement text;
BEGIN
  IF session_user<>'phase022_release_rls_probe' OR current_user<>'edugrade_tenant_runtime'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (session_user,current_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use a restricted runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.capture_upload_rls_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.capture_upload_rls_fixture WHERE n=2;

  -- 逐租户比较旧会话和分块正文。维护能读取两者，无作用域、平台或其他租户均无法读写。
  FOREACH scope IN ARRAY ARRAY[own.tenant_id::text,other.tenant_id::text,'unscoped',
    '00000000-0000-0000-0000-000000000001','maintenance',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.capture_upload_rls_history LOOP
      SELECT to_jsonb(s) INTO saved_session FROM public.capture_upload_session s WHERE id=history.upload_id;
      SELECT to_jsonb(p) INTO saved_chunk FROM public.capture_upload_chunk p WHERE capture_upload_session_id=history.upload_id;
      IF scope='maintenance' OR scope=history.tenant_id::text THEN
        IF saved_session IS DISTINCT FROM history.session_payload OR saved_chunk IS DISTINCT FROM history.chunk_payload THEN
          RAISE EXCEPTION 'Upload checkpoint changed or was hidden in scope %',scope;
        END IF;
      ELSE
        IF saved_session IS NOT NULL OR saved_chunk IS NOT NULL THEN RAISE EXCEPTION 'Foreign upload visible in scope %',scope; END IF;
        UPDATE public.capture_upload_session SET updated_at=now() WHERE id=history.upload_id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign upload updated'; END IF;
        DELETE FROM public.capture_upload_chunk WHERE capture_upload_session_id=history.upload_id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign chunk deleted'; END IF;
        DELETE FROM public.capture_upload_session WHERE id=history.upload_id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Foreign upload deleted'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 使用新会话和真实父批次，切换到目标租户后须能写入同一组事实。
  FOREACH statement IN ARRAY ARRAY[
    'INSERT INTO public.capture_upload_session(id,tenant_id,exam_id,capture_batch_id,idempotency_key,original_name,content_type,expected_sha256,total_size,chunk_size)
     VALUES($1,$2,$3,$4,''new-checkpoint'',''source.pdf'',''application/pdf'',encode(sha256($5),''hex''),1,1)',
    'INSERT INTO public.capture_upload_chunk(tenant_id,capture_upload_session_id,offset_bytes,size_bytes,chunk_sha256,payload)
     VALUES($2,$1,0,1,encode(sha256($5),''hex''),$5)'
  ] LOOP
    PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
    BEGIN
      EXECUTE statement USING fresh,other.tenant_id,other.exam_id,other.batch_id,tail;
      RAISE EXCEPTION 'Foreign upload insert unexpectedly succeeded';
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
    PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
    EXECUTE statement USING fresh,other.tenant_id,other.exam_id,other.batch_id,tail;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected<>1 THEN RAISE EXCEPTION 'Expected tenant upload write'; END IF;
  END LOOP;
END $$;
