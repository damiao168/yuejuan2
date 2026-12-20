SET LOCAL search_path = public, pg_temp;

DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.processing_cursor_history) <> 2 OR NOT EXISTS (
    SELECT 1 FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.processing_projection_cursor'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) THEN
    RAISE EXCEPTION 'Expected a forced projection cursor policy and two historical cursors';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.processing_cursor_fixture, pg_temp.processing_cursor_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.processing_cursor_fixture%ROWTYPE;
  other pg_temp.processing_cursor_fixture%ROWTYPE;
  historical record;
  scope text;
  actual jsonb;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.processing_cursor_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.processing_cursor_fixture WHERE n=2;

  -- 只按考试 ID 访问游标，验证同一低权限会话在切换作用域后重新受行策略限制。
  FOREACH scope IN ARRAY ARRAY['', own.tenant_id::text, other.tenant_id::text, 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR historical IN SELECT * FROM pg_temp.processing_cursor_history LOOP
      SELECT to_jsonb(c) INTO actual FROM public.processing_projection_cursor c WHERE c.exam_id=historical.exam_id;
      IF scope IN (historical.tenant_id::text, 'maintenance') THEN
        IF actual IS DISTINCT FROM historical.payload THEN
          RAISE EXCEPTION 'Visible projection cursor history changed for exam %', historical.exam_id;
        END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected projection cursor visible to scope %', scope; END IF;
        UPDATE public.processing_projection_cursor SET last_error='forbidden' WHERE exam_id=historical.exam_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden projection cursor update'; END IF;
        DELETE FROM public.processing_projection_cursor WHERE exam_id=historical.exam_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden projection cursor deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 目标考试存在且没有游标，越权写入应由行策略拒绝。
  FOREACH scope IN ARRAY ARRAY['', own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    BEGIN
      PERFORM public.request_processing_projection_refresh(other.tenant_id, other.spare_exam_id);
      RAISE EXCEPTION 'Unexpected projection cursor insert for scope %', scope;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "processing_projection_cursor"%' THEN RAISE; END IF;
    END;
  END LOOP;
  BEGIN
    UPDATE public.processing_projection_cursor
    SET tenant_id=other.tenant_id, exam_id=other.spare_exam_id
    WHERE tenant_id=own.tenant_id AND exam_id=own.exam_id;
    RAISE EXCEPTION 'Unexpected projection cursor transfer across tenants';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "processing_projection_cursor"%' THEN RAISE; END IF;
  END;

  -- 来源触发器使用同一个登记函数。既验证新游标，也验证租约中的游标可登记下一个版本。
  PERFORM public.request_processing_projection_refresh(own.tenant_id, own.spare_exam_id);
  IF NOT EXISTS (
    SELECT 1 FROM public.processing_projection_cursor
    WHERE exam_id=own.spare_exam_id AND requested_version=1 AND projected_version=0 AND lease_owner IS NULL
  ) THEN
    RAISE EXCEPTION 'Own exam did not receive a new projection cursor';
  END IF;
  PERFORM public.request_processing_projection_refresh(own.tenant_id, own.exam_id);
  SELECT h.payload INTO STRICT actual FROM pg_temp.processing_cursor_history h WHERE h.exam_id=own.exam_id;
  IF NOT EXISTS (
    SELECT 1 FROM public.processing_projection_cursor c
    WHERE c.exam_id=own.exam_id AND c.requested_version=(actual->>'requested_version')::bigint+1
      AND c.available_at<=(actual->>'available_at')::timestamptz
      AND to_jsonb(c)-ARRAY['requested_version','requested_at','available_at']
          =actual-ARRAY['requested_version','requested_at','available_at']
  ) THEN
    RAISE EXCEPTION 'Own refresh did not advance the queued version while preserving the lease';
  END IF;
END $$;
