package main

import "testing"

func TestMigratePostgresStudentEnrollmentTenantRLS(t *testing.T) {
	testPostgresTenantRLSUpgrade(t, "000271_model_calibration_tenant_rls.sql", "000272_student_enrollment_tenant_rls.sql",
		studentEnrollmentRLSSeed, studentEnrollmentRLSVerify)
}

const studentEnrollmentRLSSeed = `
CREATE TEMP TABLE enrollment_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS school_id,gen_random_uuid() AS year_id,
  gen_random_uuid() AS cohort_id,gen_random_uuid() AS grade_id,gen_random_uuid() AS class_id,
  gen_random_uuid() AS student_id,gen_random_uuid() AS spare_student_id
FROM generate_series(1,2) AS n;

SET LOCAL edugrade.tenant_id='maintenance';
DO $$
DECLARE f pg_temp.enrollment_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.enrollment_fixture LOOP
    INSERT INTO public.tenant(id,tenant_id,code,name,status)
    VALUES(f.tenant_id,f.tenant_id,f.tenant_id::text,'Synthetic enrollment tenant','active');
    INSERT INTO public.school(id,tenant_id,code,name,status)
    VALUES(f.school_id,f.tenant_id,f.school_id::text,'Synthetic enrollment school','active');
    INSERT INTO public.academic_year(id,tenant_id,school_id,name,start_year,end_year,starts_at,ends_at,is_current)
    VALUES(f.year_id,f.tenant_id,f.school_id,'Configured year',2030,2031,'2030-09-01','2031-08-31',true);
    INSERT INTO public.grade_cohort(id,tenant_id,school_id,education_stage,entry_year,expected_graduation_year,name)
    VALUES(f.cohort_id,f.tenant_id,f.school_id,'junior',2030,2033,'Synthetic cohort');
    INSERT INTO public.grade(id,tenant_id,school_id,name,status,academic_year_id,grade_cohort_id)
    VALUES(f.grade_id,f.tenant_id,f.school_id,'Synthetic grade','active',f.year_id,f.cohort_id);
    INSERT INTO public.school_class(id,tenant_id,school_id,grade_id,name,code,status,academic_year_id,grade_cohort_id)
    VALUES(f.class_id,f.tenant_id,f.school_id,f.grade_id,'Synthetic class',f.class_id::text,'active',f.year_id,f.cohort_id);
    INSERT INTO public.student(id,tenant_id,school_id,class_id,student_no,name,status)
    SELECT id,f.tenant_id,f.school_id,f.class_id,id::text,'Synthetic student','active'
    FROM (VALUES(f.student_id),(f.spare_student_id)) AS students(id);
    INSERT INTO public.student_enrollment(tenant_id,school_id,student_id,academic_year_id,grade_cohort_id,class_id,
      status,start_date,end_date)
    VALUES(f.tenant_id,f.school_id,f.student_id,f.year_id,f.cohort_id,f.class_id,'transferred','2030-09-01','2030-10-01');
  END LOOP;
END $$;

CREATE TEMP TABLE enrollment_history ON COMMIT PRESERVE ROWS AS
SELECT 'academic_year'::text AS table_name,y.id,y.tenant_id,to_jsonb(y) AS payload
FROM public.academic_year y JOIN pg_temp.enrollment_fixture f USING (tenant_id)
UNION ALL
SELECT 'grade_cohort',g.id,g.tenant_id,to_jsonb(g)
FROM public.grade_cohort g JOIN pg_temp.enrollment_fixture f USING (tenant_id)
UNION ALL
SELECT 'student_enrollment',e.id,e.tenant_id,to_jsonb(e)
FROM public.student_enrollment e JOIN pg_temp.enrollment_fixture f USING (tenant_id);
`

const studentEnrollmentRLSVerify = `
SET LOCAL search_path=public,pg_temp;
DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['academic_year','grade_cohort','student_enrollment'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=('public.'||target)::regclass AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
        AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
        AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
    ) OR (SELECT count(*) FROM pg_temp.enrollment_history WHERE table_name=target)<>2 THEN
      RAISE EXCEPTION 'Missing policy or historical rows for %',target;
    END IF;
  END LOOP;
END $$;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.enrollment_history,pg_temp.enrollment_fixture TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;
DO $$
DECLARE own pg_temp.enrollment_fixture%ROWTYPE;
DECLARE other pg_temp.enrollment_fixture%ROWTYPE;
DECLARE history pg_temp.enrollment_history%ROWTYPE;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE probe jsonb;
DECLARE affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.enrollment_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.enrollment_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.enrollment_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1',history.table_name) INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical % changed',history.table_name; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visibility of %',history.table_name; END IF;
        EXECUTE format('UPDATE public.%I SET id=id WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected update of %',history.table_name; END IF;
        EXECUTE format('DELETE FROM public.%I WHERE id=$1',history.table_name) USING history.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected deletion of %',history.table_name; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 探针使用外部租户已有的父记录和未占用的键，避免外键或同校当前学年约束掩盖 RLS。
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  FOR history IN SELECT * FROM pg_temp.enrollment_history WHERE tenant_id=other.tenant_id LOOP
    probe := history.payload || jsonb_build_object('id',gen_random_uuid()) ||
      CASE history.table_name
        WHEN 'academic_year' THEN jsonb_build_object('start_year',2031,'end_year',2032,'starts_at','2031-09-01',
          'ends_at','2032-08-31','is_current',false)
        WHEN 'grade_cohort' THEN jsonb_build_object('entry_year',2031,'expected_graduation_year',2034)
        ELSE jsonb_build_object('student_id',other.spare_student_id,'status','enrolled','end_date',NULL) END;
    BEGIN
      EXECUTE format('INSERT INTO public.%I SELECT (jsonb_populate_record(NULL::public.%I,$1)).*',
        history.table_name,history.table_name) USING probe;
      RAISE EXCEPTION 'Unexpected insert into %',history.table_name;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%' THEN RAISE; END IF;
    END;
  END LOOP;
END $$;
`
