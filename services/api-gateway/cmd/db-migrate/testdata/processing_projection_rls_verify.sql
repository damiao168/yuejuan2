SET LOCAL search_path = public, pg_temp;

DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.processing_history) <> 2 OR (
    SELECT count(DISTINCT c.oid) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid IN ('public.submission_page_processing_state'::regclass, 'public.operational_exception'::regclass)
      AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) <> 2 THEN
    RAISE EXCEPTION 'Expected two forced processing policies and two historical tenant pairs';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.processing_fixture, pg_temp.processing_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.processing_fixture%ROWTYPE;
  other pg_temp.processing_fixture%ROWTYPE;
  historical record;
  scope text;
  page_fact jsonb;
  exception_fact jsonb;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.processing_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.processing_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['unscoped', own.tenant_id::text, other.tenant_id::text, 'maintenance', 'unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR historical IN SELECT * FROM pg_temp.processing_history LOOP
      SELECT to_jsonb(ps) INTO page_fact FROM public.submission_page_processing_state ps WHERE ps.page_id=historical.page_id;
      SELECT to_jsonb(e) INTO exception_fact FROM public.operational_exception e WHERE e.id=historical.exception_id;
      IF scope IN (historical.tenant_id::text, 'maintenance') THEN
        IF page_fact IS DISTINCT FROM historical.page_fact OR exception_fact IS DISTINCT FROM historical.exception_fact THEN
          RAISE EXCEPTION 'Visible processing history changed';
        END IF;
      ELSE
        IF page_fact IS NOT NULL OR exception_fact IS NOT NULL THEN
          RAISE EXCEPTION 'Unexpected processing history visible to scope %', scope;
        END IF;
        UPDATE public.submission_page_processing_state SET current_stage='READY' WHERE page_id=historical.page_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden processing state update'; END IF;
        DELETE FROM public.submission_page_processing_state WHERE page_id=historical.page_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden processing state deletion'; END IF;
        UPDATE public.operational_exception SET severity='P3' WHERE id=historical.exception_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden exception update'; END IF;
        DELETE FROM public.operational_exception WHERE id=historical.exception_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected hidden exception deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 他租户的第二页有真实来源且尚未投影，行策略应先于其他约束拒绝插入。
  FOREACH scope IN ARRAY ARRAY['unscoped', own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    BEGIN
      INSERT INTO public.submission_page_processing_state(tenant_id, page_id, submission_id, exam_id, current_stage)
      VALUES(other.tenant_id, other.spare_page_id, other.submission_id, other.exam_id, 'RECEIVED');
      RAISE EXCEPTION 'Unexpected processing state insert for scope %', scope;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "submission_page_processing_state"%' THEN RAISE; END IF;
    END;
    BEGIN
      INSERT INTO public.operational_exception(tenant_id, exam_id, source_type, source_id, page_id, code, severity)
      VALUES(other.tenant_id, other.exam_id, 'submission_page', other.spare_page_id, other.spare_page_id, 'BLOCKED_MISSING_PAGE', 'P0');
      RAISE EXCEPTION 'Unexpected exception insert for scope %', scope;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "operational_exception"%' THEN RAISE; END IF;
    END;
  END LOOP;

  BEGIN
    UPDATE public.submission_page_processing_state
    SET tenant_id=other.tenant_id, page_id=other.spare_page_id, submission_id=other.submission_id, exam_id=other.exam_id
    WHERE tenant_id=own.tenant_id AND page_id=own.page_id;
    RAISE EXCEPTION 'Unexpected processing state transfer across tenants';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "submission_page_processing_state"%' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.operational_exception
    SET tenant_id=other.tenant_id, exam_id=other.exam_id, page_id=other.spare_page_id, source_id=other.spare_page_id
    WHERE tenant_id=own.tenant_id AND id=own.exception_id;
    RAISE EXCEPTION 'Unexpected exception transfer across tenants';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "operational_exception"%' THEN RAISE; END IF;
  END;
END $$;
