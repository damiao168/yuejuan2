SET LOCAL search_path = public, pg_temp;

DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.blueprint_history) <> 4 OR NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.exam_blueprint_section'::regclass
      AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) THEN
    RAISE EXCEPTION 'Expected one forced blueprint policy and four historical rows';
  END IF;
END $$;

-- 升级测试助手会替换探针名称，并回滚角色及所有验证写入。
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.blueprint_fixture, pg_temp.blueprint_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.blueprint_fixture%ROWTYPE;
  other pg_temp.blueprint_fixture%ROWTYPE;
  historical record;
  scope text;
  actual jsonb;
  affected bigint;
  section_id uuid;
  failed_constraint text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.blueprint_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.blueprint_fixture WHERE n=2;

  FOREACH scope IN ARRAY ARRAY['unscoped', own.tenant_id::text, other.tenant_id::text, 'maintenance', 'unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR historical IN SELECT * FROM pg_temp.blueprint_history LOOP
      SELECT to_jsonb(section) INTO actual FROM public.exam_blueprint_section section WHERE id=historical.id;
      IF scope IN (historical.tenant_id::text, 'maintenance') THEN
        IF actual IS DISTINCT FROM historical.payload THEN
          RAISE EXCEPTION 'Visible historical blueprint changed';
        END IF;
      ELSE
        IF actual IS NOT NULL THEN
          RAISE EXCEPTION 'Unexpected historical blueprint visible to scope %', scope;
        END IF;
        UPDATE public.exam_blueprint_section SET deleted_at=now() WHERE id=historical.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected hidden blueprint update'; END IF;
        DELETE FROM public.exam_blueprint_section WHERE id=historical.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected hidden blueprint deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 外部考试确实存在，分区次序也未占用。拒绝应来自行策略。
  FOREACH scope IN ARRAY ARRAY['unscoped', own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    BEGIN
      INSERT INTO public.exam_blueprint_section(tenant_id, exam_id, title, question_type, question_count, score_per_question, sort_order)
      VALUES(other.tenant_id, other.exam_id, 'Denied insert', 'short_answer', 1, 1, 3);
      RAISE EXCEPTION 'Unexpected blueprint insert for scope %', scope;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
  END LOOP;

  INSERT INTO public.exam_blueprint_section(tenant_id, exam_id, title, question_type, question_count, score_per_question, sort_order)
  VALUES(own.tenant_id, own.exam_id, 'Allowed insert', 'short_answer', 1, 1, 3)
  RETURNING id INTO section_id;

  BEGIN
    UPDATE public.exam_blueprint_section SET tenant_id=other.tenant_id, exam_id=other.exam_id WHERE id=section_id;
    RAISE EXCEPTION 'Unexpected blueprint transfer to another tenant';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.exam_blueprint_section SET exam_id=other.exam_id WHERE id=section_id;
    RAISE EXCEPTION 'Blueprint accepted an exam in another tenant';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS failed_constraint=CONSTRAINT_NAME;
    IF failed_constraint<>'fk_exam_blueprint_section_exam_tenant' THEN RAISE; END IF;
  END;

  UPDATE public.exam_blueprint_section SET deleted_at=now() WHERE id=section_id;
  IF NOT FOUND OR NOT EXISTS (
    SELECT FROM public.exam_blueprint_section WHERE id=section_id AND deleted_at IS NOT NULL
  ) THEN
    RAISE EXCEPTION 'Current tenant could not soft-delete its blueprint section';
  END IF;
END $$;
