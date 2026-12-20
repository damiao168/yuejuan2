-- 每租户补一所学校。其历史年级和班级同属当前租户，混用父键时应由同校外键单独拒绝。
CREATE TEMP TABLE grade_class_fixture ON COMMIT PRESERVE ROWS AS
SELECT f.*,gen_random_uuid() AS old_school,gen_random_uuid() AS old_year,
       gen_random_uuid() AS old_cohort,gen_random_uuid() AS old_grade,gen_random_uuid() AS old_class
FROM pg_temp.attendance_fixture f;

INSERT INTO public.school(id,tenant_id,code,name,status)
SELECT old_school,tenant_id,old_school::text,'Synthetic second school','active' FROM pg_temp.grade_class_fixture;
INSERT INTO public.academic_year(id,tenant_id,school_id,name,start_year,end_year,starts_at,ends_at)
SELECT old_year,tenant_id,old_school,'Synthetic earlier year',2025,2026,DATE '2025-09-01',DATE '2026-08-31'
FROM pg_temp.grade_class_fixture;
INSERT INTO public.grade_cohort(id,tenant_id,school_id,education_stage,entry_year,expected_graduation_year,name)
SELECT old_cohort,tenant_id,old_school,'junior',2025,2028,'Synthetic earlier cohort' FROM pg_temp.grade_class_fixture;
INSERT INTO public.grade(id,tenant_id,school_id,name,status,academic_year_id,grade_cohort_id,deleted_at)
SELECT old_grade,tenant_id,old_school,'Synthetic earlier grade','active',old_year,old_cohort,now()
FROM pg_temp.grade_class_fixture;
INSERT INTO public.school_class(id,tenant_id,school_id,grade_id,name,code,status,academic_year_id,grade_cohort_id,deleted_at)
SELECT old_class,tenant_id,old_school,old_grade,'Synthetic earlier class','old','active',old_year,old_cohort,now()
FROM pg_temp.grade_class_fixture;

CREATE TEMP TABLE grade_class_history ON COMMIT PRESERVE ROWS AS
SELECT 'grade'::text AS relation,g.id,g.tenant_id,to_jsonb(g) AS payload
FROM public.grade g JOIN pg_temp.grade_class_fixture f USING (tenant_id)
UNION ALL
SELECT 'school_class',c.id,c.tenant_id,to_jsonb(c)
FROM public.school_class c JOIN pg_temp.grade_class_fixture f USING (tenant_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['grade','school_class'] LOOP
    IF (SELECT count(*) FROM pg_temp.grade_class_history WHERE relation=target)<>4 OR NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=('public.'||target)::regclass AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) THEN RAISE EXCEPTION 'Missing history or forced policy for %',target; END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.grade_class_fixture,pg_temp.grade_class_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  scope text;
  history pg_temp.grade_class_history%ROWTYPE;
  actual jsonb;
  affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls))
    OR NOT row_security_active('public.grade'::regclass) OR NOT row_security_active('public.school_class'::regclass) THEN
    RAISE EXCEPTION 'Fixture must enforce RLS for both tables';
  END IF;

  -- 按 ID 直接查，不附带租户条件。平台可读学校汇总，但不能直接读学校源行。
  FOREACH scope IN ARRAY ARRAY['unscoped',(SELECT tenant_id::text FROM pg_temp.grade_class_fixture WHERE n=1),
      (SELECT tenant_id::text FROM pg_temp.grade_class_fixture WHERE n=2),
      '00000000-0000-0000-0000-000000000001','maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.grade_class_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1',history.relation) INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical % changed',history.relation; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visibility of %',history.relation; END IF;
        EXECUTE format('UPDATE public.%I SET name=name WHERE id=$1',history.relation) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected update of %',history.relation; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.relation) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected deletion of %',history.relation; END IF;
      END IF;
    END LOOP;
  END LOOP;
END $$;

DO $$
DECLARE
  own pg_temp.grade_class_fixture%ROWTYPE;
  other pg_temp.grade_class_fixture%ROWTYPE;
  scope text;
  target text;
  bad_key record;
  failed_constraint text;
  new_grade uuid;
  new_class uuid;
  spare_class uuid;
  affected bigint;
BEGIN
  FOR own IN SELECT * FROM pg_temp.grade_class_fixture LOOP
    SELECT * INTO STRICT other FROM pg_temp.grade_class_fixture WHERE n<>own.n;
    -- 整行使用另一租户的合法父键，避免把唯一键、外键或普通授权错误当成策略拒绝。
    FOREACH scope IN ARRAY ARRAY['unscoped','00000000-0000-0000-0000-000000000001',own.tenant_id::text] LOOP
      PERFORM set_config('edugrade.tenant_id',scope,true);
      FOREACH target IN ARRAY ARRAY['grade','school_class'] LOOP
        BEGIN
          IF target='grade' THEN
            INSERT INTO public.grade(tenant_id,school_id,name,status,academic_year_id,grade_cohort_id)
            VALUES(other.tenant_id,other.school_id,'Denied','active',other.year_id,other.cohort_id);
          ELSE
            INSERT INTO public.school_class(tenant_id,school_id,grade_id,name,code,status,academic_year_id,grade_cohort_id)
            VALUES(other.tenant_id,other.school_id,other.grade_id,'Denied','denied','active',other.year_id,other.cohort_id);
          END IF;
          RAISE EXCEPTION 'Unexpected cross-tenant insert into %',target;
        EXCEPTION WHEN insufficient_privilege THEN
          IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "'||target||'"%' THEN RAISE; END IF;
        END;
      END LOOP;
    END LOOP;

    PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
    INSERT INTO public.grade(tenant_id,school_id,name,status,academic_year_id,grade_cohort_id)
    VALUES(own.tenant_id,own.school_id,'Synthetic extra grade','active',own.year_id,own.cohort_id)
    RETURNING id INTO STRICT new_grade;
    -- 两个新增班级不引用待迁移的年级，以免子记录阻止更新。
    new_class:=gen_random_uuid();
    spare_class:=gen_random_uuid();
    INSERT INTO public.school_class(id,tenant_id,school_id,grade_id,name,code,status,academic_year_id,grade_cohort_id)
    SELECT id,own.tenant_id,own.school_id,own.grade_id,'Synthetic extra class',id::text,'active',own.year_id,own.cohort_id
    FROM (VALUES (new_class),(spare_class)) AS added(id);
    IF (SELECT class_count FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id) IS DISTINCT FROM 3
        OR current_setting('edugrade.tenant_id')<>own.tenant_id::text THEN
      RAISE EXCEPTION 'Batch class insert lost the tenant scope or count';
    END IF;

    FOREACH target IN ARRAY ARRAY['grade','school_class'] LOOP
      BEGIN
        IF target='grade' THEN
          UPDATE public.grade SET tenant_id=other.tenant_id,school_id=other.school_id,
            academic_year_id=other.year_id,grade_cohort_id=other.cohort_id WHERE id=new_grade;
        ELSE
          UPDATE public.school_class SET tenant_id=other.tenant_id,school_id=other.school_id,grade_id=other.grade_id,
            academic_year_id=other.year_id,grade_cohort_id=other.cohort_id WHERE id=new_class;
        END IF;
        RAISE EXCEPTION 'Unexpected tenant reassignment of %',target;
      EXCEPTION WHEN insufficient_privilege THEN
        IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "'||target||'"%' THEN RAISE; END IF;
      END;
    END LOOP;

    -- 同租户换错学校时可通过租户策略。每次只改一个键，核对 000231 指定的约束。
    FOR bad_key IN SELECT * FROM (VALUES
      ('grade',new_grade,'academic_year_id',own.old_year,'fk_grade_academic_year_school'),
      ('grade',new_grade,'grade_cohort_id',own.old_cohort,'fk_grade_cohort_same_school'),
      ('school_class',new_class,'grade_id',own.old_grade,'fk_school_class_grade_school'),
      ('school_class',new_class,'academic_year_id',own.old_year,'fk_school_class_academic_year_school'),
      ('school_class',new_class,'grade_cohort_id',own.old_cohort,'fk_school_class_cohort_school')
    ) AS b(relation,row_id,parent_key,parent_id,expected_fk) LOOP
      BEGIN
        EXECUTE format('UPDATE public.%I SET %I=$1 WHERE id=$2',bad_key.relation,bad_key.parent_key)
          USING bad_key.parent_id,bad_key.row_id;
        RAISE EXCEPTION 'Unexpected cross-school reference for %',bad_key.expected_fk;
      EXCEPTION WHEN foreign_key_violation THEN
        GET STACKED DIAGNOSTICS failed_constraint=CONSTRAINT_NAME;
        IF failed_constraint IS DISTINCT FROM bad_key.expected_fk THEN RAISE; END IF;
      END;
    END LOOP;

    UPDATE public.school_class SET deleted_at=now() WHERE id=new_class;
    IF (SELECT class_count FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id) IS DISTINCT FROM 2 THEN
      RAISE EXCEPTION 'Class count did not drop after soft deletion';
    END IF;
    DELETE FROM public.school_class WHERE id=new_class AND deleted_at IS NOT NULL;
    IF NOT FOUND OR (SELECT class_count FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id) IS DISTINCT FROM 2 THEN
      RAISE EXCEPTION 'Hard deletion double-counted an inactive class';
    END IF;
    DELETE FROM public.school_class WHERE id=spare_class;
    IF NOT FOUND OR (SELECT class_count FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id) IS DISTINCT FROM 1 THEN
      RAISE EXCEPTION 'Class count did not return to baseline';
    END IF;
    UPDATE public.grade SET deleted_at=now() WHERE id=new_grade;
    DELETE FROM public.grade WHERE id=new_grade AND deleted_at IS NOT NULL;
    IF NOT FOUND THEN RAISE EXCEPTION 'Grade lifecycle was not completed'; END IF;
  END LOOP;

  -- 一条维护语句给两租户各加一班。000232 应逐租户刷新并还原维护上下文。
  PERFORM set_config('edugrade.tenant_id','maintenance',true);
  INSERT INTO public.school_class(tenant_id,school_id,grade_id,name,code,status,academic_year_id,grade_cohort_id)
  SELECT tenant_id,school_id,grade_id,'Synthetic added class','maintenance','active',year_id,cohort_id
  FROM pg_temp.grade_class_fixture;
  GET DIAGNOSTICS affected=ROW_COUNT;
  IF affected<>2 OR current_setting('edugrade.tenant_id')<>'maintenance' THEN
    RAISE EXCEPTION 'Maintenance class insert did not restore the original scope';
  END IF;
  PERFORM set_config('edugrade.tenant_id','00000000-0000-0000-0000-000000000001',true);
  IF (SELECT count(*) FROM public.platform_school_metrics m JOIN pg_temp.grade_class_fixture f USING (tenant_id)
      WHERE m.class_count=2)<>2 THEN
    RAISE EXCEPTION 'Platform summaries missed a tenant after the maintenance insert';
  END IF;
END $$;
