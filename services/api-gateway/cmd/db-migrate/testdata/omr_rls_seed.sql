SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE omr_rls_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id, gen_random_uuid() AS actor_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS question_id, gen_random_uuid() AS submission_id,
  gen_random_uuid() AS asset_id, gen_random_uuid() AS page_id, gen_random_uuid() AS segment_id,
  gen_random_uuid() AS paper_id, gen_random_uuid() AS template_id, gen_random_uuid() AS scoring_id,
  gen_random_uuid() AS omr_id, gen_random_uuid() AS session_id, gen_random_uuid() AS case_id,
  gen_random_uuid() AS spare_session_id, gen_random_uuid() AS task_id
FROM generate_series(1, 2) AS n;

DO $$
DECLARE f pg_temp.omr_rls_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.omr_rls_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic OMR institution', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic OMR school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES (f.actor_id, f.tenant_id, f.school_id, 'omr-operator', 'Synthetic OMR operator', 'unused', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status,
      grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic OMR exam', 'physics', 'quiz', 10, 'grading',
      'human_review_required', 'manual_after_confirmation', f.actor_id);
    INSERT INTO public.question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'single_choice', 10, 1, 'active');
    INSERT INTO public.submission (id, tenant_id, exam_id, source_type, status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, 'manual_import', 'created', f.actor_id);
    INSERT INTO public.file_asset (id, tenant_id, school_id, exam_id, submission_id, owner_type, owner_id,
      original_name, content_type, size_bytes, hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES (f.asset_id, f.tenant_id, f.school_id, f.exam_id, f.submission_id, 'submission_page', f.submission_id,
      'synthetic.png', 'image/png', 1, repeat('a', 64), 'omr-rls-fixture', f.asset_id::text, 'private', f.actor_id);
    INSERT INTO public.submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.page_id, f.tenant_id, f.submission_id, f.asset_id, 1, 'accepted');
    INSERT INTO public.answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no,
      bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.page_id, f.question_id, 'Q1',
      '{"x":0.1,"y":0.1,"w":0.5,"h":0.5}', 'manual', 'accepted');
    INSERT INTO public.exam_paper (id, tenant_id, exam_id, file_asset_id, version_no, status, uploaded_by)
    VALUES (f.paper_id, f.tenant_id, f.exam_id, f.asset_id, 1, 'draft', f.actor_id);
    INSERT INTO public.answer_sheet_template (id, tenant_id, exam_id, exam_paper_id, version_no, name,
      status, page_count, layout, content_hash, created_by, locked_by, locked_at)
    VALUES (f.template_id, f.tenant_id, f.exam_id, f.paper_id, 1, 'Synthetic OMR template', 'locked',
      1, '{}', repeat('b', 64), f.actor_id, f.actor_id, now());
    INSERT INTO public.scoring_run (id, tenant_id, exam_id, idempotency_key, status, total_count, queued_count, started_by)
    VALUES (f.scoring_id, f.tenant_id, f.exam_id, 'omr-rls', 'processing', 1, 1, f.actor_id);
    INSERT INTO public.agent_worker_task (id, tenant_id, task_type, queue_name, source_type, source_id,
      payload_schema_version, idempotency_key, status, attempt_count, lease_token, lease_expires_at,
      worker_service, worker_instance_id, created_by)
    VALUES (f.task_id, f.tenant_id, 'omr_extract', 'page-processing', 'omr_run', f.omr_id, 'omr-input-v1',
      'omr-rls', 'leased', 1, f.task_id::text, now() + interval '1 hour', 'page-processing', 'omr-fixture', f.actor_id);
    INSERT INTO public.agent_worker_task_attempt (tenant_id, task_id, attempt_no, worker_service, worker_instance_id,
      lease_token, status)
    VALUES (f.tenant_id, f.task_id, 1, 'page-processing', 'omr-fixture', f.task_id::text, 'leased');
    INSERT INTO public.omr_run (id, tenant_id, scoring_run_id, answer_segment_id, crop_file_asset_id, crop_sha256,
      template_id, template_content_hash, profile_version, profile_hash, status, runtime_task_id, attempt_no)
    VALUES (f.omr_id, f.tenant_id, f.scoring_id, f.segment_id, f.asset_id, repeat('a', 64), f.template_id,
      repeat('b', 64), 'synthetic', repeat('c', 64), 'processing', f.task_id, 1);
    INSERT INTO public.omr_calibration_session (id, tenant_id, template_id, template_content_hash,
      question_id, question_ids, question_type, profile_version, profile_hash, reference_file_asset_id,
      reference_sha256, option_labels, minimum_samples, minimum_samples_per_option, minimum_confidence, created_by)
    SELECT ids.id, f.tenant_id, f.template_id, repeat('b', 64), f.question_id, jsonb_build_array(f.question_id),
      'single_choice', 'synthetic', repeat('c', 64), f.asset_id, repeat('a', 64), '["A","B"]',
      100, 10, 0.98, f.actor_id
    FROM (VALUES (f.session_id), (f.spare_session_id)) AS ids(id);
    INSERT INTO public.omr_calibration_case (id, tenant_id, calibration_session_id, omr_run_id,
      answer_segment_id, crop_sha256, observed_decision, observed_options, observed_confidence,
      measurements, question_id, question_no, option_labels)
    VALUES (f.case_id, f.tenant_id, f.session_id, f.omr_id, f.segment_id, repeat('a', 64),
      'selected', '["A"]', 0.99, '[]', f.question_id, 'Q1', '["A","B"]');
  END LOOP;
END $$;

-- 快照保留业务状态、租约关联和校准证据；写入候选使用独立主键及不冲突的会话。
CREATE TEMP TABLE omr_rls_history ON COMMIT PRESERVE ROWS AS
SELECT source.*, gen_random_uuid() AS write_id FROM (
  SELECT f.n, r.tenant_id, r.id, 'omr_run' AS table_name, to_jsonb(r) AS payload, '{}'::jsonb AS write_patch
  FROM public.omr_run r JOIN pg_temp.omr_rls_fixture f ON f.omr_id = r.id
  UNION ALL
  SELECT f.n, s.tenant_id, s.id, 'omr_calibration_session', to_jsonb(s), '{}'
  FROM public.omr_calibration_session s JOIN pg_temp.omr_rls_fixture f ON s.id IN (f.session_id, f.spare_session_id)
  UNION ALL
  SELECT f.n, c.tenant_id, c.id, 'omr_calibration_case', to_jsonb(c), jsonb_build_object('calibration_session_id', f.spare_session_id)
  FROM public.omr_calibration_case c JOIN pg_temp.omr_rls_fixture f ON f.case_id = c.id
) AS source;
