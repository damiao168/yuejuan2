SET LOCAL search_path = public, pg_temp;
CREATE TEMP TABLE binding_fixture ON COMMIT PRESERVE ROWS AS
SELECT f.*,gen_random_uuid() AS old_class,gen_random_uuid() AS spare_class
FROM pg_temp.attendance_fixture f;
INSERT INTO public.school_class(id,tenant_id,school_id,grade_id,name,code,status,academic_year_id,grade_cohort_id)
SELECT c.id,f.tenant_id,f.school_id,f.grade_id,'Synthetic class',c.id::text,'active',f.year_id,f.cohort_id
FROM pg_temp.binding_fixture f CROSS JOIN LATERAL (VALUES (f.old_class),(f.spare_class)) c(id);

-- 每校同时保留有效行和已软删行。另留一个未占用的班级，避免唯一键冲突掩盖写入策略。
INSERT INTO public.exam_class(tenant_id,exam_id,class_id,deleted_at)
SELECT tenant_id,exam_id,c.id,CASE WHEN c.id=old_class THEN now() END
FROM pg_temp.binding_fixture f CROSS JOIN LATERAL (VALUES (f.class_id),(f.old_class)) c(id);
INSERT INTO public.teacher_class(tenant_id,teacher_id,class_id,deleted_at)
SELECT tenant_id,actor_id,c.id,CASE WHEN c.id=old_class THEN now() END
FROM pg_temp.binding_fixture f CROSS JOIN LATERAL (VALUES (f.class_id),(f.old_class)) c(id);

CREATE TEMP TABLE binding_history ON COMMIT PRESERVE ROWS AS
SELECT 'exam_class'::text AS relation,b.id,b.tenant_id,to_jsonb(b) AS payload
FROM public.exam_class b JOIN pg_temp.binding_fixture f USING (tenant_id)
UNION ALL
SELECT 'teacher_class',b.id,b.tenant_id,to_jsonb(b)
FROM public.teacher_class b JOIN pg_temp.binding_fixture f USING (tenant_id);

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
DECLARE target text;
BEGIN
  FOREACH target IN ARRAY ARRAY['exam_class','teacher_class'] LOOP
    IF (SELECT count(*) FROM pg_temp.binding_history WHERE relation=target)<>4 OR NOT EXISTS (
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
GRANT SELECT ON pg_temp.binding_fixture,pg_temp.binding_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  scope text;
  history pg_temp.binding_history%ROWTYPE;
  actual jsonb;
  affected bigint;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;
  FOREACH scope IN ARRAY ARRAY['unscoped',(SELECT tenant_id::text FROM pg_temp.binding_fixture WHERE n=1),
      (SELECT tenant_id::text FROM pg_temp.binding_fixture WHERE n=2),
      '00000000-0000-0000-0000-000000000001','maintenance',''] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.binding_history LOOP
      EXECUTE format('SELECT to_jsonb(t) FROM public.%I t WHERE id=$1',history.relation) INTO actual USING history.id;
      IF scope IN (history.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history.payload THEN RAISE EXCEPTION 'Historical % changed',history.relation; END IF;
      ELSE
        IF actual IS NOT NULL THEN RAISE EXCEPTION 'Unexpected visibility of %',history.relation; END IF;
        EXECUTE format('UPDATE public.%I SET deleted_at=now() WHERE id=$1',history.relation) USING history.id;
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
  own pg_temp.binding_fixture%ROWTYPE;
  other pg_temp.binding_fixture%ROWTYPE;
  binding record;
  insert_sql text;
  scope text;
  inserted uuid;
  changed uuid;
  failed_constraint text;
BEGIN
  FOR own IN SELECT * FROM pg_temp.binding_fixture LOOP
    SELECT * INTO STRICT other FROM pg_temp.binding_fixture WHERE n<>own.n;
    FOR binding IN SELECT * FROM (VALUES
      ('exam_class','exam_id',own.exam_id,other.exam_id,'fk_exam_class_exam_tenant'),
      ('teacher_class','teacher_id',own.actor_id,other.actor_id,'fk_teacher_class_teacher_tenant')
    ) AS b(relation,parent_key,own_parent,other_parent,parent_fk) LOOP
      insert_sql:=format('INSERT INTO public.%I(tenant_id,%I,class_id) VALUES($1,$2,$3)',binding.relation,binding.parent_key);
      -- 整行都属于另一租户时必须命中本表的 WITH CHECK，不能把相关触发器或外键报错当成通过。
      FOREACH scope IN ARRAY ARRAY['unscoped','00000000-0000-0000-0000-000000000001',own.tenant_id::text] LOOP
        PERFORM set_config('edugrade.tenant_id',scope,true);
        BEGIN
          EXECUTE insert_sql USING other.tenant_id,binding.other_parent,other.spare_class;
          RAISE EXCEPTION 'Unexpected cross-tenant insert into %',binding.relation;
        EXCEPTION WHEN insufficient_privilege THEN
          IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "'||binding.relation||'"%' THEN RAISE; END IF;
        END;
      END LOOP;

      -- 租户列合法但混用另一校的父键时，分别核对 000020 的两条复合外键。
      BEGIN
        EXECUTE insert_sql USING own.tenant_id,binding.other_parent,own.spare_class;
        RAISE EXCEPTION 'Unexpected foreign parent for %',binding.relation;
      EXCEPTION WHEN foreign_key_violation THEN
        GET STACKED DIAGNOSTICS failed_constraint=CONSTRAINT_NAME;
        IF failed_constraint<>binding.parent_fk THEN RAISE; END IF;
      END;
      BEGIN
        EXECUTE insert_sql USING own.tenant_id,binding.own_parent,other.spare_class;
        RAISE EXCEPTION 'Unexpected foreign class for %',binding.relation;
      EXCEPTION WHEN foreign_key_violation THEN
        GET STACKED DIAGNOSTICS failed_constraint=CONSTRAINT_NAME;
        IF failed_constraint<>'fk_'||binding.relation||'_school_class_tenant' THEN RAISE; END IF;
      END;

      EXECUTE insert_sql||' RETURNING id' INTO STRICT inserted USING own.tenant_id,binding.own_parent,own.spare_class;
      BEGIN
        EXECUTE format('UPDATE public.%I SET tenant_id=$1,%I=$2,class_id=$3 WHERE id=$4',binding.relation,binding.parent_key)
          USING other.tenant_id,binding.other_parent,other.spare_class,inserted;
        RAISE EXCEPTION 'Unexpected tenant reassignment of %',binding.relation;
      EXCEPTION WHEN insufficient_privilege THEN
        IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "'||binding.relation||'"%' THEN RAISE; END IF;
      END;
      EXECUTE format('UPDATE public.%I SET deleted_at=now() WHERE id=$1 RETURNING id',binding.relation)
        INTO STRICT changed USING inserted;
      EXECUTE format('DELETE FROM public.%I WHERE id=$1 AND deleted_at IS NOT NULL RETURNING id',binding.relation)
        INTO STRICT changed USING inserted;
    END LOOP;
  END LOOP;
END $$;

DO $$
DECLARE
  own pg_temp.binding_fixture%ROWTYPE;
  other pg_temp.binding_fixture%ROWTYPE;
  readiness_id uuid;
BEGIN
  SELECT * INTO STRICT own FROM pg_temp.binding_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.binding_fixture WHERE n=2;
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  UPDATE public.exam SET status='ready' WHERE id=own.exam_id;
  INSERT INTO public.exam_readiness_snapshot(tenant_id,exam_id,configuration_hash,status,checks,confirmed_by)
  VALUES(own.tenant_id,own.exam_id,'synthetic','passed','[]',own.actor_id) RETURNING id INTO readiness_id;

  -- 000180 对本校新增和删除都要查冻结状态。另一校提交相同的新行只能收到 RLS 拒绝。
  BEGIN
    INSERT INTO public.exam_class(tenant_id,exam_id,class_id) VALUES(own.tenant_id,own.exam_id,own.spare_class);
    RAISE EXCEPTION 'Unexpected new binding on a frozen roster';
  EXCEPTION WHEN SQLSTATE '55000' THEN
    IF SQLERRM<>'exam candidate roster is frozen' THEN RAISE; END IF;
  END;
  BEGIN
    DELETE FROM public.exam_class WHERE exam_id=own.exam_id AND class_id=own.class_id;
    RAISE EXCEPTION 'Frozen roster was mutable or invisible';
  EXCEPTION WHEN SQLSTATE '55000' THEN
    IF SQLERRM<>'exam candidate roster is frozen' THEN RAISE; END IF;
  END;
  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  BEGIN
    INSERT INTO public.exam_class(tenant_id,exam_id,class_id) VALUES(own.tenant_id,own.exam_id,own.spare_class);
    RAISE EXCEPTION 'Unexpected cross-tenant insert on a frozen roster';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "exam_class"%' THEN RAISE; END IF;
  END;

  -- 本校变更学生仍须由 000026 查到当前班级，使准备确认失效。
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  UPDATE public.student SET status='active' WHERE id=own.student_id;
  IF NOT EXISTS (
    SELECT FROM public.exam e JOIN public.exam_readiness_snapshot r ON r.tenant_id=e.tenant_id AND r.exam_id=e.id
    WHERE e.id=own.exam_id AND e.status='configured' AND r.id=readiness_id
      AND r.status='invalidated' AND r.invalidation_reason='student scope changed'
  ) THEN RAISE EXCEPTION 'Student change did not invalidate readiness through the active binding'; END IF;

  -- 已退回可编辑阶段，单独用 000183 的归档事实验证只读限制，避免名册冻结掩盖失效的归档检查。
  UPDATE public.exam SET archived_at=now(),archived_by=own.actor_id WHERE id=own.exam_id;
  BEGIN
    UPDATE public.exam_class SET deleted_at=now() WHERE exam_id=own.exam_id AND class_id=own.class_id;
    RAISE EXCEPTION 'Archived roster was mutable or invisible';
  EXCEPTION WHEN SQLSTATE '55000' THEN
    IF SQLERRM NOT LIKE 'exam_archived:%' THEN RAISE; END IF;
  END;
  BEGIN
    DELETE FROM public.exam_class WHERE exam_id=own.exam_id AND class_id=own.class_id;
    RAISE EXCEPTION 'Unexpected deletion from archived roster';
  EXCEPTION WHEN SQLSTATE '55000' THEN
    IF SQLERRM NOT LIKE 'exam_archived:%' THEN RAISE; END IF;
  END;
  IF NOT EXISTS (SELECT FROM public.exam_class WHERE exam_id=own.exam_id AND class_id=own.class_id AND deleted_at IS NULL)
    THEN RAISE EXCEPTION 'Archived class binding was lost'; END IF;

  -- 旧行可见，改写到另一租户后不可见。归档触发器不得抢先返回另一校的归档状态。
  PERFORM set_config('edugrade.tenant_id',other.tenant_id::text,true);
  BEGIN
    UPDATE public.exam_class SET tenant_id=own.tenant_id,exam_id=own.exam_id,class_id=own.spare_class
    WHERE exam_id=other.exam_id AND class_id=other.class_id;
    RAISE EXCEPTION 'Unexpected cross-tenant reassignment to an archived exam';
  EXCEPTION WHEN insufficient_privilege THEN
    IF SQLERRM NOT LIKE 'new row violates row-level security policy%table "exam_class"%' THEN RAISE; END IF;
  END;
END $$;
