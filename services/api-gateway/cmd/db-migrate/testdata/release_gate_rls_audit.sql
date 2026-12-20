DO $audit$
DECLARE
  a CONSTANT JSONB := current_setting('release_gate_probe.a')::jsonb;
  a_tenant CONSTANT UUID := (a->>'tenant')::uuid;
  target RECORD;
  audit_key UUID;
  projected_school UUID;
  projected_exam UUID;
BEGIN
  FOR target IN SELECT * FROM (VALUES
    ('release_gate_evidence',(a->'release_gate_evidence'->>'id')::uuid),
    ('release_gate_waiver_request',(a->'release_gate_waiver_request'->>'id')::uuid),
    ('release_gate_waiver',(a->'release_gate_waiver_request'->>'id')::uuid)
  ) AS fixtures(kind,id) LOOP
    PERFORM set_config('edugrade.tenant_id','',true);
    INSERT INTO public.audit_log(tenant_id,actor_id,action,target_type,target_id)
      VALUES (a_tenant,(a->>'actor')::uuid,'synthetic.release_gate.audit',target.kind,target.id)
      RETURNING id INTO audit_key;
    IF current_setting('edugrade.tenant_id',true) IS DISTINCT FROM '' THEN
      RAISE EXCEPTION 'Audit trigger did not restore the caller tenant';
    END IF;
    PERFORM set_config('edugrade.tenant_id',a_tenant::text,true);
    SELECT school_id,exam_id INTO projected_school,projected_exam FROM public.audit_log_scope WHERE audit_id=audit_key;
    IF projected_school IS DISTINCT FROM (a->>'school')::uuid
       OR projected_exam IS DISTINCT FROM (a->>'exam')::uuid THEN
      RAISE EXCEPTION 'Audit target did not retain school/exam projection for %',target.kind;
    END IF;
  END LOOP;
  RAISE NOTICE 'Release-gate audit projection needed tenant binding under a non-bypass SECURITY DEFINER owner';
END;
$audit$;
