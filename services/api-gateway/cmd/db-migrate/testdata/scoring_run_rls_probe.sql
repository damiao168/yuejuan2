-- 两个租户共用命令名，评分规则快照和试改回执均需按原样保留。
UPDATE public.scoring_run r
SET total_count=1,queued_count=1,command_request_hash=repeat(f.n::text,64),
    rule_snapshot=jsonb_build_object('fixture',f.n)
FROM pg_temp.subjective_batch_fixture f WHERE f.scoring_run_id=r.id;

INSERT INTO public.scoring_ai_trial(tenant_id,scoring_run_id,exam_id,question_id,command_id,created_by,
  status,revision,sample_batch_id,request_hash,payload)
SELECT tenant_id,scoring_run_id,exam_id,question_id,'synthetic-trial',actor_id,
  'reviewing',n,batch_id,repeat(n::text,64),'{"samples":[{},{},{},{},{}]}'
FROM pg_temp.subjective_batch_fixture;

CREATE TEMP TABLE scoring_run_history ON COMMIT PRESERVE ROWS AS
SELECT f.n,f.tenant_id,f.scoring_run_id,f.exam_id,f.actor_id,t.id AS trial_id,
  to_jsonb(r) AS run_payload,to_jsonb(t) AS trial_payload
FROM pg_temp.subjective_batch_fixture f
JOIN public.scoring_run r ON r.id=f.scoring_run_id
JOIN public.scoring_ai_trial t ON t.tenant_id=f.tenant_id AND t.scoring_run_id=r.id;

-- AFTER MIGRATION
SET LOCAL search_path = public, pg_temp;
DO $$
BEGIN
  IF NOT EXISTS (
    SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
    WHERE c.oid='public.scoring_run'::regclass AND c.relrowsecurity AND c.relforcerowsecurity
      AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*'
      AND pg_get_expr(p.polqual,p.polrelid)='edugrade_tenant_matches(tenant_id)'
      AND pg_get_expr(p.polwithcheck,p.polrelid)='edugrade_tenant_matches(tenant_id)')
    OR NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid='public.scoring_ai_trial'::regclass
      AND confrelid='public.scoring_run'::regclass AND conname='scoring_ai_trial_tenant_run_fkey' AND convalidated)
    OR EXISTS (SELECT FROM pg_constraint WHERE conrelid='public.scoring_ai_trial'::regclass
      AND conname='scoring_ai_trial_scoring_run_id_fkey') THEN
    RAISE EXCEPTION 'Expected forced scoring run policy and validated tenant trial reference';
  END IF;
END $$;

CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.scoring_run_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE own pg_temp.scoring_run_history%ROWTYPE;
DECLARE other pg_temp.scoring_run_history%ROWTYPE;
DECLARE history_row pg_temp.scoring_run_history%ROWTYPE;
DECLARE scope text;
DECLARE actual jsonb;
DECLARE bad_fk text;
DECLARE new_id uuid;
BEGIN
  IF current_user<>'edugrade_tenant_runtime' OR session_user<>'phase022_release_rls_probe'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture did not use the non-bypass application role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.scoring_run_history WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.scoring_run_history WHERE n=2;
  -- 查询只有主键条件。切换工作范围后，必须由数据库隐藏外校运行和试改。
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance','unscoped'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history_row IN SELECT * FROM pg_temp.scoring_run_history LOOP
      SELECT to_jsonb(r) INTO actual FROM public.scoring_run r WHERE r.id=history_row.scoring_run_id;
      IF scope IN (history_row.tenant_id::text,'maintenance') THEN
        IF actual IS DISTINCT FROM history_row.run_payload THEN RAISE EXCEPTION 'Historical scoring run changed'; END IF;
        SELECT to_jsonb(t) INTO actual FROM public.scoring_ai_trial t WHERE t.id=history_row.trial_id;
        IF actual IS DISTINCT FROM history_row.trial_payload THEN RAISE EXCEPTION 'Historical trial changed'; END IF;
      ELSE
        IF actual IS NOT NULL OR EXISTS (SELECT FROM public.scoring_ai_trial WHERE id=history_row.trial_id) THEN
          RAISE EXCEPTION 'Unexpected scoring history visibility';
        END IF;
        UPDATE public.scoring_run SET status='cancelling' WHERE id=history_row.scoring_run_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected scoring run update'; END IF;
        DELETE FROM public.scoring_run WHERE id=history_row.scoring_run_id;
        IF FOUND THEN RAISE EXCEPTION 'Unexpected scoring run deletion'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    INSERT INTO public.scoring_run(tenant_id,exam_id,idempotency_key,started_by)
    VALUES(other.tenant_id,other.exam_id,'foreign-insert',other.actor_id);
    RAISE EXCEPTION 'Unexpected foreign scoring run insertion';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    UPDATE public.scoring_ai_trial SET scoring_run_id=other.scoring_run_id WHERE id=own.trial_id;
    RAISE EXCEPTION 'Trial accepted another tenant scoring run';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS bad_fk=CONSTRAINT_NAME;
    IF bad_fk IS DISTINCT FROM 'scoring_ai_trial_tenant_run_fkey' THEN RAISE; END IF;
  END;

  INSERT INTO public.scoring_run(tenant_id,exam_id,idempotency_key,started_by)
  VALUES(own.tenant_id,own.exam_id,'owned-insert',own.actor_id) RETURNING id INTO STRICT new_id;
  -- 使用没有子记录的新运行，同时换成对方的合法考试和发起人，排除普通外键冲突造成的误判。
  BEGIN
    UPDATE public.scoring_run SET tenant_id=other.tenant_id,exam_id=other.exam_id,started_by=other.actor_id WHERE id=new_id;
    RAISE EXCEPTION 'Scoring run changed tenant';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  UPDATE public.scoring_run SET status='processing' WHERE id=new_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Could not update owned scoring run'; END IF;
  DELETE FROM public.scoring_run WHERE id=new_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Could not delete owned scoring run'; END IF;
END $$;
