SET LOCAL search_path = public, pg_temp;

DO $$
BEGIN
  IF (SELECT count(*) FROM pg_temp.attendance_history) <> 2 OR NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.exam_student_attendance'::regclass
      AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)'
  ) THEN
    RAISE EXCEPTION 'Expected a forced attendance policy and two historical rows';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.attendance_fixture, pg_temp.attendance_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.attendance_fixture%ROWTYPE;
  other pg_temp.attendance_fixture%ROWTYPE;
  historical record;
  scope text;
  actual jsonb;
  affected bigint;
  original_revision bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.attendance_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.attendance_fixture WHERE n=2;

  FOREACH scope IN ARRAY ARRAY['unscoped', own.tenant_id::text, other.tenant_id::text, 'maintenance', 'unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR historical IN SELECT * FROM pg_temp.attendance_history LOOP
      SELECT to_jsonb(a) INTO actual FROM public.exam_student_attendance a WHERE id=historical.id;
      IF scope IN (historical.tenant_id::text, 'maintenance') THEN
        IF actual IS DISTINCT FROM historical.payload THEN
          RAISE EXCEPTION 'Visible historical attendance changed';
        END IF;
      ELSE
        IF actual IS NOT NULL THEN
          RAISE EXCEPTION 'Unexpected historical attendance visible to scope %', scope;
        END IF;
        UPDATE public.exam_student_attendance SET reason='Unexpected update' WHERE id=historical.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected hidden attendance update'; END IF;
        DELETE FROM public.exam_student_attendance WHERE id=historical.id;
        GET DIAGNOSTICS affected=ROW_COUNT;
        IF affected<>0 THEN RAISE EXCEPTION 'Unexpected hidden attendance deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  -- 本租户维护历史记录时，出勤变更仍使导入修订递增并重新打开集合。
  PERFORM set_config('edugrade.tenant_id', own.tenant_id::text, true);
  UPDATE public.capture_collection SET completed_at=now(), completed_by=own.actor_id
  WHERE tenant_id=own.tenant_id AND exam_id=own.exam_id RETURNING revision INTO STRICT original_revision;
  INSERT INTO public.exam_student_attendance(tenant_id, exam_id, student_id, status, reason, marked_by)
  VALUES(own.tenant_id, own.exam_id, own.spare_student_id, 'expected', 'Allowed insert', own.actor_id);
  IF NOT EXISTS (
    SELECT FROM public.capture_collection
    WHERE tenant_id=own.tenant_id AND exam_id=own.exam_id AND completed_at IS NULL AND completed_by IS NULL
      AND revision=original_revision+1
  ) THEN
    RAISE EXCEPTION 'Attendance write did not reopen capture collection';
  END IF;
END $$;

-- 只在回滚的验证事务停用触发器，否则导入集合的策略可先拒绝写入，掩盖出勤表自己的 WITH CHECK。
RESET SESSION AUTHORIZATION;
ALTER TABLE public.exam_student_attendance DISABLE TRIGGER capture_collection_attendance;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.attendance_fixture%ROWTYPE;
  other pg_temp.attendance_fixture%ROWTYPE;
  scope text;
BEGIN
  SELECT * INTO STRICT own FROM pg_temp.attendance_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.attendance_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['unscoped', own.tenant_id::text] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    BEGIN
      INSERT INTO public.exam_student_attendance(tenant_id, exam_id, student_id, status, reason, marked_by)
      VALUES(other.tenant_id, other.exam_id, other.spare_student_id, 'expected', 'Denied insert', other.actor_id);
      RAISE EXCEPTION 'Unexpected attendance insert for scope %', scope;
    EXCEPTION WHEN insufficient_privilege THEN
      IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "exam_student_attendance"%' THEN RAISE; END IF;
    END;
  END LOOP;

  BEGIN
    UPDATE public.exam_student_attendance
    SET tenant_id=other.tenant_id, exam_id=other.exam_id, student_id=other.spare_student_id, marked_by=other.actor_id
    WHERE tenant_id=own.tenant_id AND student_id=own.spare_student_id;
    RAISE EXCEPTION 'Unexpected attendance transfer to another tenant';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "exam_student_attendance"%' THEN RAISE; END IF;
  END;
END $$;
