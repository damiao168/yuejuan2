SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE exam_template_tenants ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS id FROM generate_series(1,2) AS n;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT id,id,id::text,'Synthetic template tenant','active' FROM pg_temp.exam_template_tenants;

-- 平台租户可能有学校专用模板。后续同时检查模板和直接读取的科目、题型分段。
CREATE TEMP TABLE exam_template_platform_school ON COMMIT PRESERVE ROWS AS
SELECT gen_random_uuid() AS id, '00000000-0000-0000-0000-000000000001'::uuid AS tenant_id;
INSERT INTO public.school(id,tenant_id,code,name,status)
SELECT id,tenant_id,id::text,'Synthetic platform school','active' FROM pg_temp.exam_template_platform_school;

CREATE TEMP TABLE exam_template_history ON COMMIT PRESERVE ROWS AS
SELECT source.kind, COALESCE(tenant.id,school.tenant_id) AS tenant_id,
       gen_random_uuid() AS template_id, gen_random_uuid() AS subject_id, gen_random_uuid() AS section_id,
       CASE WHEN source.kind='private' THEN school.id END AS school_id
FROM (VALUES ('tenant-a',1),('tenant-b',2),('shared',NULL),('private',NULL),('draft',NULL),
             ('deleted-template',NULL),('deleted-subject',NULL),('deleted-section',NULL)) AS source(kind,n)
LEFT JOIN pg_temp.exam_template_tenants tenant USING (n)
CROSS JOIN pg_temp.exam_template_platform_school school;

INSERT INTO public.exam_template(id,tenant_id,school_id,code,name,education_stage,version,status,deleted_at)
SELECT template_id,tenant_id,school_id,template_id::text,'Synthetic template','junior',2,
       CASE WHEN kind='draft' THEN 'draft' ELSE 'active' END,
       CASE WHEN kind='deleted-template' THEN now() END
FROM pg_temp.exam_template_history;
INSERT INTO public.exam_template_subject(id,tenant_id,exam_template_id,subject_code,total_score,duration_minutes,sort_order,deleted_at)
SELECT subject_id,tenant_id,template_id,'math',100,90,1,CASE WHEN kind='deleted-subject' THEN now() END
FROM pg_temp.exam_template_history;
INSERT INTO public.exam_template_section(id,tenant_id,exam_template_subject_id,title,question_type,question_count,score_per_question,sort_order,deleted_at)
SELECT section_id,tenant_id,subject_id,'Synthetic section','short_answer',5,10,1,CASE WHEN kind='deleted-section' THEN now() END
FROM pg_temp.exam_template_history;

CREATE TEMP TABLE exam_template_history_rows ON COMMIT PRESERVE ROWS AS
SELECT 'exam_template'::text AS relation, history.kind, template.id, template.tenant_id,
       history.kind IN ('shared','deleted-subject','deleted-section') AS shared_read, to_jsonb(template) AS payload
FROM pg_temp.exam_template_history history JOIN public.exam_template template ON template.id=history.template_id
UNION ALL
SELECT 'exam_template_subject', history.kind, subject.id, subject.tenant_id,
       history.kind IN ('shared','deleted-section'), to_jsonb(subject)
FROM pg_temp.exam_template_history history JOIN public.exam_template_subject subject ON subject.id=history.subject_id
UNION ALL
SELECT 'exam_template_section', history.kind, section.id, section.tenant_id,
       history.kind='shared', to_jsonb(section)
FROM pg_temp.exam_template_history history JOIN public.exam_template_section section ON section.id=history.section_id;
