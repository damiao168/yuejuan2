SET LOCAL search_path = public, pg_temp;

CREATE TEMP TABLE blueprint_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
  gen_random_uuid() AS actor_id, gen_random_uuid() AS exam_id
FROM generate_series(1, 2) AS n;

INSERT INTO public.tenant(id, tenant_id, code, name, status)
SELECT tenant_id, tenant_id, tenant_id::text, 'Synthetic blueprint tenant', 'active'
FROM pg_temp.blueprint_fixture;
INSERT INTO public.school(id, tenant_id, code, name, status)
SELECT school_id, tenant_id, school_id::text, 'Synthetic blueprint school', 'active'
FROM pg_temp.blueprint_fixture;
INSERT INTO public.app_user(id, tenant_id, school_id, username, display_name, password_hash, status)
SELECT actor_id, tenant_id, school_id, 'blueprint-editor', 'Synthetic blueprint editor', 'unused', 'active'
FROM pg_temp.blueprint_fixture;
INSERT INTO public.exam(id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
SELECT exam_id, tenant_id, school_id, 'Synthetic blueprint exam', 'mathematics', 'quiz', 10, 'draft',
  'human_review_required', 'manual_after_confirmation', actor_id
FROM pg_temp.blueprint_fixture;

-- 同时保留活动分区和已软删除分区，避免迁移验证漏掉历史行。
INSERT INTO public.exam_blueprint_section(tenant_id, exam_id, title, question_type, question_count, score_per_question, sort_order, deleted_at)
SELECT tenant_id, exam_id, 'Historical short answers ' || n, 'short_answer', 2, 5, 1, NULL
FROM pg_temp.blueprint_fixture
UNION ALL
SELECT tenant_id, exam_id, 'Retired calculations ' || n, 'calculation', 1, 10, 2, now()
FROM pg_temp.blueprint_fixture;

CREATE TEMP TABLE blueprint_history ON COMMIT PRESERVE ROWS AS
SELECT f.n, section.id, section.tenant_id, to_jsonb(section) AS payload
FROM pg_temp.blueprint_fixture f
JOIN public.exam_blueprint_section section
  ON section.tenant_id=f.tenant_id AND section.exam_id=f.exam_id;
