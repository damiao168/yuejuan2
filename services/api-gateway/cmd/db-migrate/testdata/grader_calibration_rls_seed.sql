SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TEMP TABLE calibration_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
  gen_random_uuid() AS actor_id, gen_random_uuid() AS grader_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS question_id, gen_random_uuid() AS other_question_id,
  gen_random_uuid() AS profile_id, gen_random_uuid() AS snapshot_id, gen_random_uuid() AS submission_id,
  gen_random_uuid() AS page_asset_id, gen_random_uuid() AS crop_asset_id, gen_random_uuid() AS page_id,
  gen_random_uuid() AS segment_id, gen_random_uuid() AS final_grade_id, gen_random_uuid() AS gold_id,
  gen_random_uuid() AS policy_id, gen_random_uuid() AS session_id, gen_random_uuid() AS attempt_id,
  gen_random_uuid() AS qualification_id, gen_random_uuid() AS open_session_id, gen_random_uuid() AS spare_passed_id,
  gen_random_uuid() AS write_policy_id, gen_random_uuid() AS write_session_id,
  gen_random_uuid() AS write_attempt_id, gen_random_uuid() AS write_qualification_id
FROM generate_series(1, 2) AS n;

SET LOCAL edugrade.tenant_id = 'maintenance';

DO $$
DECLARE f pg_temp.calibration_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.calibration_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic calibration institution', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic calibration school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES
      (f.actor_id, f.tenant_id, f.school_id, 'calibration-manager', 'Calibration manager', 'unused', 'active'),
      (f.grader_id, f.tenant_id, f.school_id, 'calibration-grader', 'Calibration grader', 'unused', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status,
      grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic calibration exam', 'physics', 'quiz', 20, 'grading',
      'human_review_required', 'manual_after_confirmation', f.actor_id);
    INSERT INTO public.question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'short_answer', 10, 1, 'active'),
      (f.other_question_id, f.tenant_id, f.exam_id, 'Q2', 'short_answer', 10, 2, 'active');
    INSERT INTO public.subject_profile (id, tenant_id, code, education_stage, subject_code, version)
    VALUES (f.profile_id, f.tenant_id, 'synthetic-calibration', 'junior', 'physics', 1);
    INSERT INTO public.exam_question_snapshot (id, tenant_id, exam_id, question_id, subject_profile_id,
      subject_profile_version, archetype_code, allowed_evidence_types, risk_tier, profile_snapshot_json,
      archetype_snapshot_json, rubric_snapshot_json, scoring_policy_snapshot_json, content_hash)
    VALUES (f.snapshot_id, f.tenant_id, f.exam_id, f.question_id, f.profile_id, 1, 'exact_text',
      '["exact_text"]', 'R1', '{}', '{}', '{}', '{"mode":"AI_ASSIST"}', repeat('c', 64));
    INSERT INTO public.submission (id, tenant_id, exam_id, source_type, status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, 'manual_import', 'created', f.actor_id);
    INSERT INTO public.file_asset (id, tenant_id, school_id, exam_id, submission_id, owner_type, owner_id,
      original_name, content_type, size_bytes, hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES
      (f.page_asset_id, f.tenant_id, f.school_id, f.exam_id, f.submission_id, 'submission_page', f.submission_id,
        'page.png', 'image/png', 1, repeat('a', 64), 'calibration-tests', f.page_asset_id::text, 'private', f.actor_id),
      (f.crop_asset_id, f.tenant_id, f.school_id, f.exam_id, f.submission_id, 'answer_segment_crop', f.segment_id,
        'crop.png', 'image/png', 1, repeat('b', 64), 'calibration-tests', f.crop_asset_id::text, 'private', f.actor_id);
    INSERT INTO public.submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.page_id, f.tenant_id, f.submission_id, f.page_asset_id, 1, 'accepted');
    INSERT INTO public.answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no,
      bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.page_id, f.question_id, 'Q1',
      '{"x":0.1,"y":0.1,"w":0.5,"h":0.5}', 'manual', 'accepted');
    INSERT INTO public.final_grade (id, tenant_id, exam_id, question_id, question_no, answer_segment_id,
      submission_id, anonymous_code, score, max_score, source, status, created_by)
    VALUES (f.final_grade_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id, f.submission_id,
      'synthetic', 5, 10, 'single_review', 'pending_confirmation', f.actor_id);
    INSERT INTO public.grading_gold_paper (id, tenant_id, exam_id, question_id, submission_id, nominated_by)
    VALUES (f.gold_id, f.tenant_id, f.exam_id, f.question_id, f.submission_id, f.actor_id);
    INSERT INTO public.grading_gold_paper_version (tenant_id, gold_paper_id, version, exam_question_snapshot_id,
      reference_score, max_score, rubric_snapshot_json, explanation, source_grade_ids_json, nominated_by,
      approved_by, approved_at, frozen_answer_segment_id, frozen_crop_file_asset_id, frozen_crop_sha256,
      frozen_crop_owner_type, frozen_crop_owner_id)
    VALUES (f.tenant_id, f.gold_id, 1, f.snapshot_id, 5, 10, '{}', 'Synthetic approved reference',
      jsonb_build_array(f.final_grade_id), f.actor_id, f.grader_id, now(), f.segment_id, f.crop_asset_id,
      repeat('b', 64), 'answer_segment_crop', f.segment_id);
    UPDATE public.grading_gold_paper SET active_version = 1, status = 'active' WHERE id = f.gold_id;

    INSERT INTO public.grader_calibration_policy (id, tenant_id, exam_id, question_id, archetype_code,
      max_score, minimum_samples, maximum_mae, minimum_exact_agreement, minimum_within_one_agreement,
      maximum_severe_rate, severe_error_threshold, qualification_validity_days)
    VALUES (f.policy_id, f.tenant_id, f.exam_id, f.question_id, 'exact_text', 10, 1, 1, 0.5, 1, 0, 3, 30);
    -- 开放会话和第二份完成会话为策略写入断言提供独立的真实外键目标。
    INSERT INTO public.grader_calibration_session (id, tenant_id, exam_id, question_id, grader_id,
      exam_question_snapshot_id, gold_version, policy_snapshot_json, sample_manifest_json, status,
      completed_at, metrics_json)
    SELECT sample.id, f.tenant_id, f.exam_id, f.question_id, f.grader_id, f.snapshot_id, repeat('d', 64),
      '{"minimum_samples":1}', jsonb_build_array(jsonb_build_object('gold_id', f.gold_id, 'version', 1)),
      sample.status, CASE WHEN sample.status = 'passed' THEN now() END,
      CASE WHEN sample.status = 'passed' THEN '{"sample_count":1}'::jsonb END
    FROM (VALUES (f.session_id, 'passed'), (f.open_session_id, 'in_progress'),
      (f.spare_passed_id, 'passed')) AS sample(id, status);
    INSERT INTO public.grader_calibration_attempt (id, tenant_id, session_id, gold_paper_id, gold_version,
      submitted_score, reference_score, exact_match, within_one, absolute_error, severe_disagreement)
    VALUES (f.attempt_id, f.tenant_id, f.session_id, f.gold_id, 1, 5, 5, true, true, 0, false);
    INSERT INTO public.grader_question_qualification (id, tenant_id, exam_id, question_id, grader_id, status,
      valid_until, calibration_session_id, gold_version, metric_snapshot_json)
    VALUES (f.qualification_id, f.tenant_id, f.exam_id, f.question_id, f.grader_id, 'qualified',
      now() + interval '1 day', f.session_id, repeat('d', 64), '{"sample_count":1}');
  END LOOP;
END $$;

CREATE TEMP TABLE calibration_history ON COMMIT PRESERVE ROWS AS
SELECT 'grader_calibration_policy'::text AS table_name, p.tenant_id, p.id, to_jsonb(p) AS payload
FROM public.grader_calibration_policy p JOIN pg_temp.calibration_fixture f USING (tenant_id)
UNION ALL
SELECT 'grader_calibration_session', s.tenant_id, s.id, to_jsonb(s)
FROM public.grader_calibration_session s JOIN pg_temp.calibration_fixture f USING (tenant_id)
UNION ALL
SELECT 'grader_calibration_attempt', a.tenant_id, a.id, to_jsonb(a)
FROM public.grader_calibration_attempt a JOIN pg_temp.calibration_fixture f USING (tenant_id)
UNION ALL
SELECT 'grader_question_qualification', q.tenant_id, q.id, to_jsonb(q)
FROM public.grader_question_qualification q JOIN pg_temp.calibration_fixture f USING (tenant_id);

-- 每张表单独使用未占用的唯一键和已提交的父记录，使越界插入确实由行策略拒绝。
CREATE FUNCTION pg_temp.insert_calibration_fixture(target text, f pg_temp.calibration_fixture) RETURNS uuid
LANGUAGE plpgsql AS $$
DECLARE written uuid;
BEGIN
  CASE target
    WHEN 'grader_calibration_policy' THEN
      INSERT INTO public.grader_calibration_policy (id, tenant_id, exam_id, question_id, archetype_code,
        max_score, minimum_samples, maximum_mae, minimum_exact_agreement, minimum_within_one_agreement,
        maximum_severe_rate, severe_error_threshold, qualification_validity_days)
      VALUES (f.write_policy_id, f.tenant_id, f.exam_id, f.other_question_id, 'exact_text', 10, 1, 1, 0.5, 1, 0, 3, 30)
      RETURNING id INTO written;
    WHEN 'grader_calibration_session' THEN
      INSERT INTO public.grader_calibration_session (id, tenant_id, exam_id, question_id, grader_id,
        exam_question_snapshot_id, gold_version, policy_snapshot_json, sample_manifest_json, status,
        completed_at, metrics_json)
      VALUES (f.write_session_id, f.tenant_id, f.exam_id, f.question_id, f.grader_id, f.snapshot_id, repeat('d', 64),
        '{}', '[{}]', 'failed', now(), '{"sample_count":1}') RETURNING id INTO written;
    WHEN 'grader_calibration_attempt' THEN
      INSERT INTO public.grader_calibration_attempt (id, tenant_id, session_id, gold_paper_id, gold_version,
        submitted_score, reference_score, exact_match, within_one, absolute_error, severe_disagreement)
      VALUES (f.write_attempt_id, f.tenant_id, f.open_session_id, f.gold_id, 1, 6, 5, false, true, 1, false)
      RETURNING id INTO written;
    WHEN 'grader_question_qualification' THEN
      INSERT INTO public.grader_question_qualification (id, tenant_id, exam_id, question_id, grader_id, status,
        valid_until, calibration_session_id, gold_version, metric_snapshot_json)
      VALUES (f.write_qualification_id, f.tenant_id, f.exam_id, f.question_id, f.grader_id, 'qualified',
        now() + interval '1 day', f.spare_passed_id, repeat('d', 64), '{"sample_count":1}') RETURNING id INTO written;
  END CASE;
  RETURN written;
END $$;
