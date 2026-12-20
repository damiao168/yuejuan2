DO $verify$
DECLARE
  a CONSTANT JSONB := current_setting('release_gate_probe.a')::jsonb;
  b CONSTANT JSONB := current_setting('release_gate_probe.b')::jsonb;
  a_tenant CONSTANT UUID := (a->>'tenant')::uuid;
  a_exam CONSTANT UUID := (a->>'exam')::uuid;
  a_actor CONSTANT UUID := (a->>'actor')::uuid;
  a_reviewer CONSTANT UUID := (a->>'reviewer')::uuid;
  target TEXT;
  scope RECORD;
  a_id UUID;
  b_id UUID;
  visible_a JSONB;
  visible_b JSONB;
  affected BIGINT;
  new_policy UUID;
  new_evidence UUID;
  pending_waiver UUID;
  insert_statement TEXT;
  failed_scope TEXT;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR EXISTS (
    SELECT FROM pg_roles WHERE rolname=current_user AND (rolsuper OR rolbypassrls)
  ) THEN RAISE EXCEPTION 'Expected non-bypass runtime role'; END IF;

  FOREACH target IN ARRAY ARRAY['release_gate_policy','release_gate_evidence','release_gate_waiver_request','release_gate_waiver_decision'] LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class c JOIN pg_policy p ON p.polrelid=c.oid
      WHERE c.oid=to_regclass('public.'||target) AND c.relrowsecurity AND c.relforcerowsecurity
        AND p.polname='edugrade_tenant_isolation' AND p.polcmd='*' AND p.polqual IS NOT NULL AND p.polwithcheck IS NOT NULL
    ) THEN RAISE EXCEPTION '% is missing its forced read/write policy',target; END IF;
    a_id := (a->target->>'id')::uuid;
    b_id := (b->target->>'id')::uuid;
    FOR scope IN SELECT * FROM (VALUES
      ('',false,false),(a->>'tenant',true,false),(b->>'tenant',false,true),('maintenance',true,true),('',false,false)
    ) AS scopes(setting,see_a,see_b) LOOP
      PERFORM set_config('edugrade.tenant_id',scope.setting,true);
      EXECUTE format('SELECT to_jsonb(item) FROM public.%I item WHERE id=$1',target) INTO visible_a USING a_id;
      EXECUTE format('SELECT to_jsonb(item) FROM public.%I item WHERE id=$1',target) INTO visible_b USING b_id;
      IF visible_a IS DISTINCT FROM (CASE WHEN scope.see_a THEN a->target ELSE NULL END)
        OR visible_b IS DISTINCT FROM (CASE WHEN scope.see_b THEN b->target ELSE NULL END)
      THEN RAISE EXCEPTION '% historical rows changed or escaped tenant visibility',target; END IF;
    END LOOP;
    PERFORM set_config('edugrade.tenant_id',a_tenant::text,true);
    EXECUTE format('UPDATE public.%I SET id=id WHERE id=$1',target) USING b_id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected <> 0 THEN RAISE EXCEPTION '% updated a foreign row',target; END IF;
    EXECUTE format('DELETE FROM public.%I WHERE id=$1',target) USING b_id;
    GET DIAGNOSTICS affected=ROW_COUNT;
    IF affected <> 0 THEN RAISE EXCEPTION '% deleted a foreign row',target; END IF;
    RAISE NOTICE '% historical rows and tenant visibility verified',target;
  END LOOP;

  -- 发布使用新策略和新证据。先验证同租户闭环，再用合法但未占用的键验证拒绝来自 RLS。
  UPDATE public.release_gate_policy SET status='retired' WHERE id=(a->'release_gate_policy'->>'id')::uuid;
  GET DIAGNOSTICS affected=ROW_COUNT;
  IF affected <> 1 THEN RAISE EXCEPTION 'Tenant failed to retire its old policy'; END IF;
  INSERT INTO public.release_gate_policy(tenant_id,exam_id,version,created_by)
    VALUES (a_tenant,a_exam,'new-active',a_actor) RETURNING id INTO new_policy;
  INSERT INTO public.release_gate_evidence(tenant_id,exam_id,policy_id,phase,evaluation,evidence_hash,created_by)
    VALUES (a_tenant,a_exam,new_policy,'preview','{}',repeat('c',64),a_actor) RETURNING id INTO new_evidence;
  INSERT INTO public.release_gate_waiver_request(tenant_id,exam_id,policy_id,evidence_id,issue_code,reason,requested_by)
    VALUES (a_tenant,a_exam,new_policy,new_evidence,'synthetic_warning','Post-upgrade waiver',a_actor) RETURNING id INTO pending_waiver;

  FOREACH failed_scope IN ARRAY ARRAY['',b->>'tenant'] LOOP
    PERFORM set_config('edugrade.tenant_id',failed_scope,true);
    FOREACH insert_statement IN ARRAY ARRAY[
      $sql$INSERT INTO public.release_gate_policy(tenant_id,exam_id,version,status,created_by)
         VALUES ($1,$2,'blocked-retired','retired',$3)$sql$,
      $sql$INSERT INTO public.release_gate_evidence(tenant_id,exam_id,policy_id,phase,evaluation,evidence_hash,created_by)
         VALUES ($1,$2,$4,'preview','{}',repeat('d',64),$3)$sql$,
      $sql$INSERT INTO public.release_gate_waiver_request(tenant_id,exam_id,policy_id,evidence_id,issue_code,reason,requested_by)
         VALUES ($1,$2,$4,$5,'synthetic_warning','Blocked waiver',$3)$sql$,
      $sql$INSERT INTO public.release_gate_waiver_decision(tenant_id,waiver_id,status,reason,decided_by)
         VALUES ($1,$6,'approved','Blocked decision',$7)$sql$
    ] LOOP
      BEGIN
        EXECUTE insert_statement USING a_tenant,a_exam,a_actor,new_policy,new_evidence,pending_waiver,a_reviewer;
        RAISE EXCEPTION 'Missing or foreign tenant accepted insert: %',insert_statement;
      EXCEPTION WHEN insufficient_privilege THEN
        NULL;
      END;
    END LOOP;
  END LOOP;
  PERFORM set_config('edugrade.tenant_id',a_tenant::text,true);
  INSERT INTO public.release_gate_waiver_decision(tenant_id,waiver_id,status,reason,decided_by)
    VALUES (a_tenant,pending_waiver,'approved','Post-upgrade decision',a_reviewer);
  RAISE NOTICE 'Own-tenant policy rotation, evidence, waiver and decision succeeded';
END;
$verify$;
