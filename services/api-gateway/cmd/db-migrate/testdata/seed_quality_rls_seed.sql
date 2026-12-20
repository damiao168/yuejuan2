SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE seed_quality_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
  gen_random_uuid() AS manager_id, gen_random_uuid() AS grader_id, gen_random_uuid() AS exam_id,
  gen_random_uuid() AS question_id, gen_random_uuid() AS spare_question_id, gen_random_uuid() AS profile_id,
  gen_random_uuid() AS snapshot_id, gen_random_uuid() AS submission_id, gen_random_uuid() AS asset_id,
  gen_random_uuid() AS crop_id, gen_random_uuid() AS page_id, gen_random_uuid() AS segment_id,
  gen_random_uuid() AS grade_id, gen_random_uuid() AS gold_id, gen_random_uuid() AS policy_id,
  gen_random_uuid() AS completed_task_id, gen_random_uuid() AS open_task_id, gen_random_uuid() AS observation_id,
  gen_random_uuid() AS write_task_id, gen_random_uuid() AS write_policy_id, gen_random_uuid() AS write_observation_id
FROM generate_series(1, 2) AS n;

DO $$
DECLARE f pg_temp.seed_quality_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.seed_quality_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic Seed institution', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic Seed school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES
      (f.manager_id, f.tenant_id, f.school_id, 'seed-manager', 'Seed manager', 'unused', 'active'),
      (f.grader_id, f.tenant_id, f.school_id, 'seed-grader', 'Seed grader', 'unused', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status,
      grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic Seed exam', 'physics', 'quiz', 20, 'grading',
      'human_review_required', 'manual_after_confirmation', f.manager_id);
    INSERT INTO public.question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'short_answer', 10, 1, 'active'),
      (f.spare_question_id, f.tenant_id, f.exam_id, 'Q2', 'short_answer', 10, 2, 'active');
    INSERT INTO public.subject_profile (id, tenant_id, code, education_stage, subject_code, version)
    VALUES (f.profile_id, f.tenant_id, 'synthetic-seed', 'junior', 'physics', 1);
    INSERT INTO public.exam_question_snapshot (id, tenant_id, exam_id, question_id, subject_profile_id,
      subject_profile_version, archetype_code, allowed_evidence_types, risk_tier, profile_snapshot_json,
      archetype_snapshot_json, rubric_snapshot_json, scoring_policy_snapshot_json, content_hash)
    VALUES (f.snapshot_id, f.tenant_id, f.exam_id, f.question_id, f.profile_id, 1, 'exact_text',
      '["exact_text"]', 'R1', '{}', '{}', '{}', '{"mode":"AI_ASSIST"}', repeat('c', 64));
    INSERT INTO public.submission (id, tenant_id, exam_id, source_type, status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, 'manual_import', 'created', f.manager_id);
    INSERT INTO public.file_asset (id, tenant_id, school_id, exam_id, submission_id, owner_type, owner_id,
      original_name, content_type, size_bytes, hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES
      (f.asset_id, f.tenant_id, f.school_id, f.exam_id, f.submission_id, 'submission_page', f.submission_id,
        'page.png', 'image/png', 1, repeat('a', 64), 'seed-rls-fixture', f.asset_id::text, 'private', f.manager_id),
      (f.crop_id, f.tenant_id, f.school_id, f.exam_id, f.submission_id, 'answer_segment_crop', f.segment_id,
        'crop.png', 'image/png', 1, repeat('b', 64), 'seed-rls-fixture', f.crop_id::text, 'private', f.manager_id);
    INSERT INTO public.submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.page_id, f.tenant_id, f.submission_id, f.asset_id, 1, 'accepted');
    INSERT INTO public.answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no,
      bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.page_id, f.question_id, 'Q1',
      '{"x":0.1,"y":0.1,"w":0.5,"h":0.5}', 'manual', 'accepted');
    INSERT INTO public.final_grade (id, tenant_id, exam_id, question_id, question_no, answer_segment_id,
      submission_id, anonymous_code, score, max_score, source, status, created_by)
    VALUES (f.grade_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id, f.submission_id,
      'synthetic', 5, 10, 'single_review', 'pending_confirmation', f.manager_id);

    -- 冻结原卷的裁图归属，走当前 Gold 版本约束，为存量盲测提供完整可读的父记录。
    INSERT INTO public.gold_quality_image_pool (tenant_id, hash_sha256, quality_pool)
    VALUES (f.tenant_id, repeat('b', 64), 'blind');
    INSERT INTO public.grading_gold_paper (id, tenant_id, exam_id, question_id, submission_id, nominated_by, quality_pool)
    VALUES (f.gold_id, f.tenant_id, f.exam_id, f.question_id, f.submission_id, f.manager_id, 'blind');
    INSERT INTO public.grading_gold_paper_version (tenant_id, gold_paper_id, version, exam_question_snapshot_id,
      reference_score, max_score, rubric_snapshot_json, explanation, source_grade_ids_json, nominated_by,
      approved_by, approved_at, frozen_answer_segment_id, frozen_crop_file_asset_id, frozen_crop_sha256,
      frozen_crop_owner_type, frozen_crop_owner_id)
    VALUES (f.tenant_id, f.gold_id, 1, f.snapshot_id, 5, 10, '{}', 'Synthetic approved Seed reference',
      jsonb_build_array(f.grade_id), f.manager_id, f.grader_id, now(), f.segment_id, f.crop_id,
      repeat('b', 64), 'answer_segment_crop', f.segment_id);
    UPDATE public.grading_gold_paper SET active_version=1, status='active' WHERE id=f.gold_id;

    INSERT INTO public.seed_sampling_policy (
      id, tenant_id, exam_id, question_id, rate, min_interval, max_interval, active_gold_fingerprint, status, created_by)
    VALUES (f.policy_id, f.tenant_id, f.exam_id, f.question_id, 0.5, 1, 4, repeat('d', 64), 'active', f.manager_id);
    INSERT INTO public.seed_sampling_cursor (
      tenant_id, exam_id, question_id, grader_id, claims_since_seed, force_at_interval)
    VALUES (f.tenant_id, f.exam_id, f.question_id, f.grader_id, 2, 4);
    INSERT INTO public.seed_task (id, tenant_id, exam_id, question_id, question_no, grader_id, gold_paper_id,
      gold_version, exam_question_snapshot_id, anonymous_code, source_image_url, reference_score, max_score, archetype_code, status)
    SELECT task.id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.grader_id, f.gold_id,
      1, f.snapshot_id, 'synthetic', '/api/v1/answer-segments/' || f.segment_id || '/image', 5, 10, 'exact_text', task.status
    FROM (VALUES (f.completed_task_id, 'completed'), (f.open_task_id, 'in_progress')) AS task(id,status);
    INSERT INTO public.seed_observation (id, tenant_id, seed_task_id, exam_id, question_id, grader_id, gold_paper_id,
      gold_version, submitted_score, reference_score, error, observation_kind, criterion_observation_json)
    VALUES (f.observation_id, f.tenant_id, f.completed_task_id, f.exam_id, f.question_id, f.grader_id,
      f.gold_id, 1, 4, 5, 1, 'criterion', '{}');
  END LOOP;
END $$;

CREATE TEMP TABLE seed_quality_history ON COMMIT PRESERVE ROWS AS
SELECT 'seed_sampling_policy'::text AS table_name, p.tenant_id, p.id AS key_id, to_jsonb(p) AS payload
FROM public.seed_sampling_policy p JOIN pg_temp.seed_quality_fixture f ON f.policy_id=p.id
UNION ALL
SELECT 'seed_sampling_cursor', c.tenant_id, c.grader_id, to_jsonb(c)
FROM public.seed_sampling_cursor c JOIN pg_temp.seed_quality_fixture f ON f.grader_id=c.grader_id
UNION ALL
SELECT 'seed_task', t.tenant_id, t.id, to_jsonb(t)
FROM public.seed_task t JOIN pg_temp.seed_quality_fixture f ON t.id IN (f.completed_task_id,f.open_task_id)
UNION ALL
SELECT 'seed_observation', o.tenant_id, o.id, to_jsonb(o)
FROM public.seed_observation o JOIN pg_temp.seed_quality_fixture f ON f.observation_id=o.id;
