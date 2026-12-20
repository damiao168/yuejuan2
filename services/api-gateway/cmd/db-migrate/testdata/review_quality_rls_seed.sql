SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE review_quality_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
  gen_random_uuid() AS first_reviewer_id, gen_random_uuid() AS second_reviewer_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS question_id, gen_random_uuid() AS submission_id,
  gen_random_uuid() AS asset_id, gen_random_uuid() AS page_id, gen_random_uuid() AS segment_id,
  gen_random_uuid() AS first_task_id, gen_random_uuid() AS second_task_id,
  gen_random_uuid() AS policy_id, gen_random_uuid() AS session_id,
  gen_random_uuid() AS window_id, gen_random_uuid() AS incident_id
FROM generate_series(1, 2) AS n;

DO $$
DECLARE f pg_temp.review_quality_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.review_quality_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic review institution', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic review school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES
      (f.first_reviewer_id, f.tenant_id, f.school_id, 'first-reviewer', 'First reviewer', 'unused', 'active'),
      (f.second_reviewer_id, f.tenant_id, f.school_id, 'second-reviewer', 'Second reviewer', 'unused', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status,
      grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic review exam', 'physics', 'quiz', 10, 'grading',
      'human_review_required', 'manual_after_confirmation', f.first_reviewer_id);
    INSERT INTO public.question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'short_answer', 10, 1, 'active');
    INSERT INTO public.submission (id, tenant_id, exam_id, source_type, status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, 'manual_import', 'created', f.first_reviewer_id);
    INSERT INTO public.file_asset (id, tenant_id, school_id, exam_id, submission_id, owner_type, owner_id,
      original_name, content_type, size_bytes, hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES (f.asset_id, f.tenant_id, f.school_id, f.exam_id, f.submission_id, 'submission_page', f.submission_id,
      'synthetic.png', 'image/png', 1, repeat('a', 64), 'review-quality-tests', f.asset_id::text,
      'private', f.first_reviewer_id);
    INSERT INTO public.submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.page_id, f.tenant_id, f.submission_id, f.asset_id, 1, 'accepted');
    INSERT INTO public.answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no,
      bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.page_id, f.question_id, 'Q1',
      '{"x":0.1,"y":0.1,"w":0.5,"h":0.5}', 'manual', 'accepted');
    INSERT INTO public.review_task (id, tenant_id, exam_id, question_id, question_no, answer_segment_id,
      submission_id, anonymous_code, source, status, assigned_to, created_by, grade_round)
    VALUES
      (f.first_task_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id,
        f.submission_id, 'synthetic', 'double_mark_required', 'assigned', f.first_reviewer_id,
        f.first_reviewer_id, 'first_mark'),
      (f.second_task_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id,
        f.submission_id, 'synthetic', 'double_mark_required', 'assigned', f.second_reviewer_id,
        f.first_reviewer_id, 'second_mark');
    INSERT INTO public.double_mark_policy (id, tenant_id, exam_id, question_id, threshold, resolution_strategy, created_by)
    VALUES (f.policy_id, f.tenant_id, f.exam_id, f.question_id, 2.5, 'average', f.first_reviewer_id);
    INSERT INTO public.double_mark_session (id, tenant_id, exam_id, question_id, question_no, answer_segment_id,
      submission_id, anonymous_code, first_review_task_id, second_review_task_id, first_reviewer_id,
      second_reviewer_id, threshold, resolution_strategy, status, created_by)
    VALUES (f.session_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id, f.submission_id,
      'synthetic', f.first_task_id, f.second_task_id, f.first_reviewer_id, f.second_reviewer_id,
      2.5, 'average', 'pending', f.first_reviewer_id);
    INSERT INTO public.grader_quality_window (id, tenant_id, exam_id, question_id, grader_id,
      window_size, window_start, window_end, sample_count, mean_error, mae, exact_agreement, severe_rate,
      ewma_bias, status)
    VALUES (f.window_id, f.tenant_id, f.exam_id, f.question_id, f.first_reviewer_id,
      20, now() - interval '1 day', now(), 20, 2, 2, 0.2, 0.4, 0.35, 'critical');
    INSERT INTO public.grading_quality_incident (id, tenant_id, exam_id, question_id, grader_id,
      source_window_id, incident_type, severity, metric_snapshot_json, affected_range_json)
    VALUES (f.incident_id, f.tenant_id, f.exam_id, f.question_id, f.first_reviewer_id,
      f.window_id, 'grader_bias_high', 'critical', '{"sample_count":20}', '{"window_size":20}');
  END LOOP;
END $$;

-- 保存整行升级前快照；写入候选避开存量行的唯一键，失败时可据 SQLSTATE 判断是否由 RLS 拒绝。
CREATE TEMP TABLE review_quality_history ON COMMIT PRESERVE ROWS AS
SELECT source.*, gen_random_uuid() AS write_id FROM (
  SELECT f.n, p.tenant_id, p.id, 'double_mark_policy' AS table_name, to_jsonb(p) AS payload,
    '{"question_id":null}'::jsonb AS write_patch
  FROM public.double_mark_policy p JOIN pg_temp.review_quality_fixture f ON f.policy_id = p.id
  UNION ALL
  SELECT f.n, s.tenant_id, s.id, 'double_mark_session', to_jsonb(s), '{}'
  FROM public.double_mark_session s JOIN pg_temp.review_quality_fixture f ON f.session_id = s.id
  UNION ALL
  SELECT f.n, w.tenant_id, w.id, 'grader_quality_window', to_jsonb(w), '{"window_size":50,"status":"insufficient_data","ewma_bias":null}'
  FROM public.grader_quality_window w JOIN pg_temp.review_quality_fixture f ON f.window_id = w.id
  UNION ALL
  SELECT f.n, i.tenant_id, i.id, 'grading_quality_incident', to_jsonb(i), '{"incident_type":"severe_seed_failure"}'
  FROM public.grading_quality_incident i JOIN pg_temp.review_quality_fixture f ON f.incident_id = i.id
) AS source;
