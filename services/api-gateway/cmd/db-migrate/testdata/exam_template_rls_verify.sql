SET LOCAL search_path = public, pg_temp;

DO $$
DECLARE
  relation text;
BEGIN
  FOREACH relation IN ARRAY ARRAY['exam_template','exam_template_subject','exam_template_section'] LOOP
    IF NOT EXISTS (
      SELECT 1 FROM pg_class table_info
      JOIN pg_policy tenant_policy ON tenant_policy.polrelid=table_info.oid
      JOIN pg_policy shared_policy ON shared_policy.polrelid=table_info.oid
      WHERE table_info.oid=to_regclass('public.' || relation)
        AND table_info.relrowsecurity AND table_info.relforcerowsecurity
        AND tenant_policy.polname='edugrade_tenant_isolation' AND tenant_policy.polcmd='*'
        AND shared_policy.polname='edugrade_platform_template_read' AND shared_policy.polcmd='r'
    ) THEN RAISE EXCEPTION 'Expected forced tenant and read-only sharing policies on %', relation; END IF;
  END LOOP;
  IF (SELECT count(*) FROM pg_temp.exam_template_history_rows) <> 24 THEN
    RAISE EXCEPTION 'Expected three historical rows for each template case';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.exam_template_tenants, pg_temp.exam_template_history, pg_temp.exam_template_history_rows TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  tenant_a uuid;
  tenant_b uuid;
  platform CONSTANT uuid := '00000000-0000-0000-0000-000000000001';
  history record;
  scope text;
  actual jsonb;
  affected int;
  own record;
  foreign_template uuid;
  foreign_subject uuid;
  target_tenant uuid;
  statement text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT id INTO STRICT tenant_a FROM pg_temp.exam_template_tenants WHERE n=1;
  SELECT id INTO STRICT tenant_b FROM pg_temp.exam_template_tenants WHERE n=2;
  SELECT * INTO STRICT own FROM pg_temp.exam_template_history WHERE kind='tenant-a';

  -- 先读完整旧记录，再验证共享可读对写入无效。切回无作用域也不能保留共享读权限。
  FOREACH scope IN ARRAY ARRAY['unscoped',tenant_a::text,tenant_b::text,platform::text,'maintenance',tenant_a::text,'invalid-tenant',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.exam_template_history_rows LOOP
      EXECUTE format('SELECT to_jsonb(template_row) FROM public.%I AS template_row WHERE id=$1',history.relation)
        INTO actual USING history.id;
      IF scope='maintenance' OR scope=history.tenant_id::text OR
        (scope IN (tenant_a::text,tenant_b::text) AND history.shared_read) THEN
        IF actual IS DISTINCT FROM history.payload THEN
          RAISE EXCEPTION 'Historical row %.% was changed or hidden from %',history.relation,history.kind,scope;
        END IF;
      ELSIF actual IS NOT NULL THEN
        RAISE EXCEPTION 'Historical row %.% was visible to %',history.relation,history.kind,scope;
      END IF;
      IF scope<>'maintenance' AND scope<>history.tenant_id::text THEN
        EXECUTE format('UPDATE public.%I SET updated_at=now() WHERE id=$1',history.relation) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected %.% update',history.relation,history.kind; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.relation) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected %.% delete',history.relation,history.kind; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',tenant_a::text,true);
  FOREACH target_tenant IN ARRAY ARRAY[tenant_b,platform] LOOP
    SELECT template_id,subject_id INTO STRICT foreign_template,foreign_subject
    FROM pg_temp.exam_template_history WHERE tenant_id=target_tenant AND kind IN ('tenant-b','shared');
    FOREACH statement IN ARRAY ARRAY[
      'INSERT INTO public.exam_template(tenant_id,code,name,education_stage) VALUES($1,gen_random_uuid()::text,''Forbidden'',''junior'')',
      'INSERT INTO public.exam_template_subject(tenant_id,exam_template_id,subject_code,total_score,duration_minutes,sort_order) VALUES($1,$2,''physics'',100,90,2)',
      'INSERT INTO public.exam_template_section(tenant_id,exam_template_subject_id,title,question_type,question_count,score_per_question,sort_order) VALUES($1,$3,''Forbidden'',''short_answer'',5,10,2)'
    ] LOOP
      BEGIN
        EXECUTE statement USING target_tenant,foreign_template,foreign_subject;
        RAISE EXCEPTION 'Unexpected foreign or platform template insert';
      EXCEPTION WHEN insufficient_privilege THEN
        IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
      END;
    END LOOP;
  END LOOP;

  UPDATE public.exam_template SET name='Own template update' WHERE id=own.template_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected own template update'; END IF;
  UPDATE public.exam_template_subject SET total_score=95 WHERE id=own.subject_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected own subject update'; END IF;
  UPDATE public.exam_template_section SET title='Own section update' WHERE id=own.section_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected own section update'; END IF;

  PERFORM set_config('edugrade.tenant_id','maintenance',true);
  UPDATE public.exam_template SET name='Maintenance update' WHERE id=foreign_template;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected maintenance template update'; END IF;
  UPDATE public.exam_template_subject SET total_score=90 WHERE id=foreign_subject;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected maintenance subject update'; END IF;
  UPDATE public.exam_template_section SET title='Maintenance update' WHERE exam_template_subject_id=foreign_subject;
  IF NOT FOUND THEN RAISE EXCEPTION 'Expected maintenance section update'; END IF;
END $$;
