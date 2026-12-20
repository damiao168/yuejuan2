SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';
CREATE TEMP TABLE activity_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,tenant_id,school_id,actor_id,exam_id,gen_random_uuid() AS audit_id
FROM pg_temp.question_material_fixture;

INSERT INTO public.audit_log(id,tenant_id,actor_id,action,target_type,target_id)
SELECT audit_id,tenant_id,actor_id,'exam.created','exam',exam_id FROM pg_temp.activity_fixture;
CREATE TEMP TABLE activity_history ON COMMIT PRESERVE ROWS AS
SELECT e.id,e.tenant_id,e.source_audit_id,to_jsonb(e) AS payload
FROM public.activity_event e JOIN pg_temp.activity_fixture f ON f.audit_id=e.source_audit_id;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.activity_event'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')
    OR (SELECT count(*) FROM pg_temp.activity_history)<>2 THEN
    RAISE EXCEPTION 'Expected the forced activity policy and two historical events';
  END IF;
END $$;

-- 迁移测试的函数所有者可能绕过 RLS。直接核对插入时的作用域，用不会随异常回滚的序列记录故障注入。
CREATE TEMP SEQUENCE activity_rejected_calls;
CREATE FUNCTION pg_temp.reject_synthetic_published_activity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM NEW.tenant_id::text THEN
    RAISE EXCEPTION 'activity projection used the wrong scope';
  END IF;
  IF NEW.event_type='score.published' THEN
    PERFORM nextval('pg_temp.activity_rejected_calls');
    RAISE EXCEPTION 'fixture rejected activity projection';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER reject_synthetic_published_activity BEFORE INSERT ON public.activity_event
FOR EACH ROW EXECUTE FUNCTION pg_temp.reject_synthetic_published_activity();

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.activity_fixture,pg_temp.activity_history TO edugrade_tenant_runtime;
GRANT SELECT ON SEQUENCE pg_temp.activity_rejected_calls TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.activity_fixture%ROWTYPE;
DECLARE other pg_temp.activity_fixture%ROWTYPE;
DECLARE history_row record;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE visible_at timestamptz;
DECLARE projected_id uuid:=gen_random_uuid();
DECLARE rejected_id uuid:=gen_random_uuid();
DECLARE skipped_id uuid:=gen_random_uuid();
DECLARE recovered_id uuid:=gen_random_uuid();
DECLARE foreign_id uuid:=gen_random_uuid();
DECLARE unscoped_id uuid:=gen_random_uuid();
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS(SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture did not use the non-bypass application role';
  END IF;
  IF has_table_privilege('public.activity_event','INSERT') OR has_table_privilege('public.activity_event','UPDATE')
    OR has_table_privilege('public.activity_event','DELETE') OR has_table_privilege('public.activity_event','TRUNCATE')
    OR has_function_privilege('public.project_key_activity(uuid)','EXECUTE')
    OR has_function_privilege('public.project_key_activity_trigger()','EXECUTE') THEN
    RAISE EXCEPTION 'Runtime can still modify or invoke the activity projector directly';
  END IF;

  SELECT * INTO STRICT own FROM pg_temp.activity_fixture WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.activity_fixture WHERE n=2;
  FOREACH scope IN ARRAY ARRAY['unscoped',own.tenant_id::text,other.tenant_id::text,'00000000-0000-0000-0000-000000000001','maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.activity_history LOOP
      SELECT to_jsonb(e) INTO actual FROM public.activity_event e WHERE e.id=history_row.id;
      IF scope IN (history_row.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history_row.payload THEN RAISE EXCEPTION 'Historical activity changed'; END IF;
      ELSIF actual IS NOT NULL THEN
        RAISE EXCEPTION 'Unexpected activity visibility';
      END IF;
    END LOOP;
  END LOOP;

  -- 000303 仍允许审计追加。缺失租户或当前租户与审计不符时，不能让投影随之跨校写入。
  INSERT INTO public.audit_log(id,tenant_id,actor_id,action,target_type,target_id)
  VALUES(unscoped_id,other.tenant_id,other.actor_id,'exam.created','exam',other.exam_id);
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  INSERT INTO public.audit_log(id,tenant_id,actor_id,action,target_type,target_id)
  VALUES(foreign_id,other.tenant_id,other.actor_id,'exam.created','exam',other.exam_id);
  IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM own.tenant_id::text THEN
    RAISE EXCEPTION 'A mismatched audit changed the tenant scope';
  END IF;

  -- 维护调用方可以追加审计，但投影绑定审计行所属租户，完成及出错后都须把维护范围还给调用方。
  PERFORM set_config('edugrade.tenant_id','maintenance',true);
  IF EXISTS(SELECT FROM public.activity_event WHERE source_audit_id IN (foreign_id,unscoped_id)) THEN
    RAISE EXCEPTION 'A mismatched or unscoped audit created activity in a different school';
  END IF;
  INSERT INTO public.audit_log(id,tenant_id,actor_id,action,target_type,target_id,created_at)
  VALUES(projected_id,own.tenant_id,own.actor_id,'exam.collection_started','exam',own.exam_id,now()+interval '1 second');
  IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM 'maintenance' THEN RAISE EXCEPTION 'Projection retained a tenant setting'; END IF;

  INSERT INTO public.audit_log(id,tenant_id,actor_id,action,target_type,target_id)
  VALUES(rejected_id,own.tenant_id,own.actor_id,'score.published','exam',own.exam_id),
        (skipped_id,own.tenant_id,own.actor_id,'synthetic.not_projected','exam',own.exam_id);
  IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM 'maintenance'
    OR NOT EXISTS(SELECT FROM pg_temp.activity_rejected_calls WHERE is_called AND last_value=1) THEN
    RAISE EXCEPTION 'Projection failure did not occur once or retained a tenant setting';
  END IF;
  SELECT happened_at INTO STRICT visible_at FROM public.activity_event WHERE source_audit_id=projected_id
    AND tenant_id=own.tenant_id AND school_id=own.school_id AND actor_id=own.actor_id AND event_type='exam.collection_started';
  IF EXISTS(SELECT FROM public.activity_event WHERE source_audit_id IN (rejected_id,skipped_id))
    OR NOT EXISTS(SELECT FROM public.platform_school_metrics WHERE tenant_id=own.tenant_id AND last_activity_at=visible_at)
    OR EXISTS(SELECT FROM public.platform_school_metrics WHERE tenant_id=other.tenant_id AND last_activity_at=visible_at) THEN
    RAISE EXCEPTION 'Activity projection or school summary changed outside the intended event';
  END IF;

  -- 同一事务的下一条允许事件仍须投影，并接续失败和跳过事件已经写入的审计摘要。
  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  INSERT INTO public.audit_log(id,tenant_id,actor_id,action,target_type,target_id,created_at)
  VALUES(recovered_id,own.tenant_id,own.actor_id,'score.confirmed','exam',own.exam_id,now()+interval '2 seconds');
  IF NOT EXISTS(SELECT FROM public.audit_log a
      JOIN public.audit_log b ON b.tenant_id=a.tenant_id AND b.previous_hash=a.record_hash
      JOIN public.audit_log c ON c.tenant_id=b.tenant_id AND c.previous_hash=b.record_hash
      JOIN public.audit_log d ON d.tenant_id=c.tenant_id AND d.previous_hash=c.record_hash
      JOIN public.activity_event e ON e.source_audit_id=d.id AND e.tenant_id=d.tenant_id
      JOIN public.platform_school_metrics m ON m.tenant_id=e.tenant_id AND m.last_activity_at=e.happened_at
      WHERE a.id=projected_id AND b.id=rejected_id AND c.id=skipped_id AND d.id=recovered_id
        AND d.record_hash IS NOT NULL AND e.event_type='score.confirmed')
    OR (SELECT count(*) FROM public.audit_log_scope WHERE audit_id IN (projected_id,rejected_id,skipped_id,recovered_id)
          AND tenant_id=own.tenant_id AND school_id=own.school_id AND exam_id=own.exam_id)<>4 THEN
    RAISE EXCEPTION 'Failed activity disrupted audit chain, school attribution, or later projection';
  END IF;
END $$;
