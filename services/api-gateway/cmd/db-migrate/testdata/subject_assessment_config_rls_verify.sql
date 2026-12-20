SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF (SELECT count(*) FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid IN ('public.subject_profile'::regclass,'public.question_assessment_config'::regclass)
        AND c.relrowsecurity AND c.relforcerowsecurity AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')<>2
    OR (SELECT count(*) FROM pg_temp.subject_assessment_history)<>4 THEN
    RAISE EXCEPTION 'Expected two forced policies and four historical assessment rows';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.subject_assessment_fixture,pg_temp.subject_assessment_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE probe record;
DECLARE own pg_temp.subject_assessment_fixture%ROWTYPE;
DECLARE other pg_temp.subject_assessment_fixture%ROWTYPE;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE affected bigint;
DECLARE profile_after uuid:=gen_random_uuid();
DECLARE tenant_after uuid:=gen_random_uuid();
DECLARE rejected_config text;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.subject_assessment_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.subject_assessment_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR probe IN SELECT * FROM pg_temp.subject_assessment_history LOOP
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1',probe.table_name) INTO actual USING probe.id;
      IF scope IN (probe.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM probe.payload THEN RAISE EXCEPTION 'Historical % changed',probe.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visible % row',probe.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET updated_at=updated_at WHERE id=$1',probe.table_name) USING probe.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected % update',probe.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',probe.table_name) USING probe.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected % delete',probe.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 试题配置触发器先检查活跃模板。外租户模板不可见时，触发器在 WITH CHECK 前拒绝该配置。
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    BEGIN
      INSERT INTO public.subject_profile(tenant_id,code,education_stage,subject_code,version)
      VALUES(other.tenant_id,'synthetic.cross-tenant','junior','mathematics',1);
      RAISE EXCEPTION 'Unexpected subject profile insertion';
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
    BEGIN
      INSERT INTO public.question_assessment_config(tenant_id,exam_id,question_id,subject_profile_id,
        archetype_code,allowed_evidence_types,risk_tier,scoring_policy_json)
      VALUES(other.tenant_id,other.exam_id,other.another_question,other.profile_id,
        'short_constructed','["text_span"]','R2','{"mode":"HUMAN_PRIMARY"}');
      RAISE EXCEPTION 'Unexpected question configuration insertion';
    EXCEPTION WHEN check_violation THEN
      GET STACKED DIAGNOSTICS rejected_config=MESSAGE_TEXT;
      IF rejected_config<>'assessment profile or archetype is not active' THEN RAISE; END IF;
    END;
  END LOOP;

  INSERT INTO public.subject_profile(id,tenant_id,code,education_stage,subject_code,version,evidence_policy_json)
  VALUES(profile_after,own.tenant_id,'synthetic.own-profile','junior','mathematics',1,'{"allowed_types":["text_span"]}');
  UPDATE public.question_assessment_config
    SET subject_profile_id=profile_after,risk_tier='R3',revision=revision+1
    WHERE id=own.config_id;
  IF NOT EXISTS (
    SELECT FROM public.assessment_effective_question_config(own.tenant_id,own.exam_id,own.question_id)
    WHERE subject_profile_id=profile_after AND source='saved' AND risk_tier='R3'
      AND scoring_policy_json->>'mode'='HUMAN_PRIMARY' AND blocking_reason=''
  ) THEN
    RAISE EXCEPTION 'Scoped assessment lookup lost its configured policy';
  END IF;

  -- 模拟低权平台开户先绑定新租户，然后验证默认学段和学科触发器完整提交。
  PERFORM set_config('edugrade.tenant_id',tenant_after::text,true);
  INSERT INTO public.tenant(id,tenant_id,code,name,status)
  VALUES(tenant_after,tenant_after,tenant_after::text,'Synthetic assessment new tenant','active');
  IF (SELECT count(*) FROM public.subject_profile WHERE tenant_id=tenant_after)<>18 THEN
    RAISE EXCEPTION 'Tenant insertion did not seed its complete profile catalog';
  END IF;

  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  IF EXISTS (SELECT FROM public.subject_profile WHERE tenant_id=tenant_after) THEN
    RAISE EXCEPTION 'Seeded profiles escaped their tenant';
  END IF;
  FOR probe IN SELECT * FROM pg_temp.subject_assessment_history WHERE n=2 LOOP
    EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE id=$1',probe.table_name) INTO actual USING probe.id;
    IF actual IS DISTINCT FROM probe.payload THEN RAISE EXCEPTION 'Own changes mutated another tenant %',probe.table_name; END IF;
  END LOOP;
END $$;
