-- 迁移器使用另一条连接。历史快照须留在测试连接，才能在升级后比较。
DO $seed$
DECLARE
  fixture RECORD;
  tenant_key UUID;
  school_key UUID;
  exam_key UUID;
  actor_key UUID;
  reviewer_key UUID;
  policy_key UUID;
  evidence_key UUID;
  waiver_key UUID;
  decision_key UUID;
BEGIN
  FOR fixture IN SELECT label FROM (VALUES ('a'),('b')) AS fixtures(label) LOOP
    tenant_key := gen_random_uuid();
    school_key := gen_random_uuid();
    exam_key := gen_random_uuid();
    actor_key := gen_random_uuid();
    reviewer_key := gen_random_uuid();
    INSERT INTO public.tenant(id,tenant_id,code,name,status)
      VALUES (tenant_key,tenant_key,tenant_key::text,'Synthetic gate tenant','active');
    INSERT INTO public.school(id,tenant_id,code,name,status)
      VALUES (school_key,tenant_key,school_key::text,'Synthetic gate school','active');
    INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status) VALUES
      (actor_key,tenant_key,school_key,'release-fixture-author','Synthetic author','unused','active'),
      (reviewer_key,tenant_key,school_key,'release-fixture-reviewer','Synthetic reviewer','unused','active');
    INSERT INTO public.exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
      VALUES (exam_key,tenant_key,school_key,'Synthetic gate exam','math','unit_test',100,'draft','ai_assisted','manual',actor_key);
    INSERT INTO public.release_gate_policy(tenant_id,exam_id,version,policy,created_by)
      VALUES (tenant_key,exam_key,'legacy-'||fixture.label,'{"require_warning_acknowledgement":true}',actor_key)
      RETURNING id INTO policy_key;
    INSERT INTO public.release_gate_evidence(tenant_id,exam_id,policy_id,phase,evaluation,evidence_hash,created_by)
      VALUES (tenant_key,exam_key,policy_key,'preview','{"synthetic":true}',repeat(fixture.label,64),actor_key)
      RETURNING id INTO evidence_key;
    INSERT INTO public.release_gate_waiver_request(tenant_id,exam_id,policy_id,evidence_id,issue_code,reason,requested_by)
      VALUES (tenant_key,exam_key,policy_key,evidence_key,'synthetic_warning','Legacy waiver',actor_key)
      RETURNING id INTO waiver_key;
    INSERT INTO public.release_gate_waiver_decision(tenant_id,waiver_id,status,reason,decided_by)
      VALUES (tenant_key,waiver_key,'approved','Legacy decision',reviewer_key)
      RETURNING id INTO decision_key;
    PERFORM set_config('release_gate_probe.'||fixture.label, jsonb_build_object(
      'tenant',tenant_key,'school',school_key,'exam',exam_key,'actor',actor_key,'reviewer',reviewer_key,
      'release_gate_policy',(SELECT to_jsonb(p) FROM public.release_gate_policy p WHERE p.id=policy_key),
      'release_gate_evidence',(SELECT to_jsonb(e) FROM public.release_gate_evidence e WHERE e.id=evidence_key),
      'release_gate_waiver_request',(SELECT to_jsonb(w) FROM public.release_gate_waiver_request w WHERE w.id=waiver_key),
      'release_gate_waiver_decision',(SELECT to_jsonb(d) FROM public.release_gate_waiver_decision d WHERE d.id=decision_key)
    )::text,false);
  END LOOP;
END;
$seed$;
