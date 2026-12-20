CREATE TEMP TABLE subject_assessment_fixture ON COMMIT PRESERVE ROWS AS
SELECT f.n,f.tenant_id,f.exam_id,f.question_id,gen_random_uuid() AS another_question,
  p.id AS profile_id,gen_random_uuid() AS config_id
FROM pg_temp.question_material_fixture f
JOIN public.subject_profile p ON p.tenant_id=f.tenant_id AND p.code='junior.mathematics.standard' AND p.version=1;

INSERT INTO public.question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
SELECT another_question,tenant_id,exam_id,'Q2','short_answer',0,2,'active' FROM pg_temp.subject_assessment_fixture;

INSERT INTO public.question_assessment_config(id,tenant_id,exam_id,question_id,subject_profile_id,
  archetype_code,allowed_evidence_types,risk_tier,scoring_policy_json,revision)
SELECT config_id,tenant_id,exam_id,question_id,profile_id,
  'short_constructed','["text_span"]','R2',jsonb_build_object('mode','HUMAN_PRIMARY','synthetic_tenant',n),n+2
FROM pg_temp.subject_assessment_fixture;

CREATE TEMP TABLE subject_assessment_history ON COMMIT PRESERVE ROWS AS
SELECT 'subject_profile'::text AS table_name,f.n,p.id,p.tenant_id,to_jsonb(p) AS payload
FROM pg_temp.subject_assessment_fixture f JOIN public.subject_profile p ON p.id=f.profile_id
UNION ALL
SELECT 'question_assessment_config',f.n,c.id,c.tenant_id,to_jsonb(c)
FROM pg_temp.subject_assessment_fixture f JOIN public.question_assessment_config c ON c.id=f.config_id;
