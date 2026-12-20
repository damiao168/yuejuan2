SET LOCAL search_path = public, pg_temp;

CREATE TEMP TABLE question_material_fixture ON COMMIT PRESERVE ROWS AS
SELECT n,gen_random_uuid() AS tenant_id,gen_random_uuid() AS school_id,gen_random_uuid() AS actor_id,
  gen_random_uuid() AS exam_id,gen_random_uuid() AS question_id,gen_random_uuid() AS answer_id,
  gen_random_uuid() AS solution_id,gen_random_uuid() AS version_id,gen_random_uuid() AS rubric_id
FROM generate_series(1,2) AS n;

INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic question material tenant','active' FROM pg_temp.question_material_fixture;
INSERT INTO public.school(id,tenant_id,code,name,status)
SELECT school_id,tenant_id,school_id::text,'Synthetic question material school','active' FROM pg_temp.question_material_fixture;
INSERT INTO public.app_user(id,tenant_id,school_id,username,display_name,password_hash,status)
SELECT actor_id,tenant_id,school_id,'materials-editor','Synthetic materials editor','unused','active' FROM pg_temp.question_material_fixture;
INSERT INTO public.exam(id,tenant_id,school_id,name,subject,exam_type,total_score,status,grading_mode,publish_policy,created_by)
SELECT exam_id,tenant_id,school_id,'Synthetic materials draft exam','mathematics','quiz',10,'draft',
  'human_review_required','manual_after_confirmation',actor_id FROM pg_temp.question_material_fixture;
INSERT INTO public.question(id,tenant_id,exam_id,question_no,question_type,score,sort_order,status)
SELECT question_id,tenant_id,exam_id,'Q1','short_answer',10,1,'active' FROM pg_temp.question_material_fixture;
INSERT INTO public.question_answer_key(id,tenant_id,question_id,answer_version,standard_answer,equivalent_answers,created_by)
SELECT answer_id,tenant_id,question_id,'v1',to_jsonb('Synthetic answer '||n),'["equivalent"]',actor_id
FROM pg_temp.question_material_fixture;
INSERT INTO public.question_solution(id,tenant_id,question_id,solution_version,raw_text,steps,verification_status,created_by)
SELECT solution_id,tenant_id,question_id,'v1','Synthetic explanation '||n,
  '[{"step_no":1,"content":"source step"}]','human_confirmed',actor_id FROM pg_temp.question_material_fixture;
INSERT INTO public.rubric_version(id,tenant_id,question_id,version,status,content_hash,created_by)
SELECT version_id,tenant_id,question_id,'v1','approved',repeat('a',64),actor_id FROM pg_temp.question_material_fixture;
INSERT INTO public.question_rubric(id,tenant_id,question_id,rubric_version_id,status,max_score,points,created_by)
SELECT rubric_id,tenant_id,question_id,version_id,'approved',10,
  '[{"id":"P1","score":10,"description":"Synthetic evidence","required":true}]',actor_id FROM pg_temp.question_material_fixture;

CREATE TEMP TABLE question_material_history ON COMMIT PRESERVE ROWS AS
SELECT 'question_answer_key'::text AS table_name,f.n,a.id,a.tenant_id,to_jsonb(a) AS payload
FROM pg_temp.question_material_fixture f JOIN public.question_answer_key a ON a.id=f.answer_id
UNION ALL
SELECT 'question_solution',f.n,s.id,s.tenant_id,to_jsonb(s)
FROM pg_temp.question_material_fixture f JOIN public.question_solution s ON s.id=f.solution_id
UNION ALL
SELECT 'rubric_version',f.n,v.id,v.tenant_id,to_jsonb(v)
FROM pg_temp.question_material_fixture f JOIN public.rubric_version v ON v.id=f.version_id
UNION ALL
SELECT 'question_rubric',f.n,r.id,r.tenant_id,to_jsonb(r)
FROM pg_temp.question_material_fixture f JOIN public.question_rubric r ON r.id=f.rubric_id;
