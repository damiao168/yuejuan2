SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DO $$
BEGIN
  IF current_database() !~ '_test$' THEN
    RAISE EXCEPTION 'Use a dedicated, disposable database with a name ending in _test';
  END IF;
  IF (SELECT max(left(filename, 6)) FROM public.schema_migration) IS DISTINCT FROM '000257' THEN
    RAISE EXCEPTION 'Expected migration ledger at 000257';
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = session_user AND rolsuper) THEN
    RAISE EXCEPTION 'The disposable fixture needs a superuser to set session authorization';
  END IF;
END $$;

CREATE TEMP TABLE backmark_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
  gen_random_uuid() AS original_reviewer_id, gen_random_uuid() AS assignee_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS question_id,
  gen_random_uuid() AS submission_id, gen_random_uuid() AS asset_id, gen_random_uuid() AS page_id,
  gen_random_uuid() AS segment_id, gen_random_uuid() AS task_id, gen_random_uuid() AS original_grade_id,
  gen_random_uuid() AS batch_id, gen_random_uuid() AS item_id, gen_random_uuid() AS grade_id,
  gen_random_uuid() AS spare_batch_id, gen_random_uuid() AS spare_item_id, gen_random_uuid() AS empty_batch_id,
  gen_random_uuid() AS write_batch_id, gen_random_uuid() AS write_item_id, gen_random_uuid() AS write_grade_id
FROM generate_series(1, 2) AS n;

SET LOCAL edugrade.tenant_id = 'maintenance';

DO $$
DECLARE f pg_temp.backmark_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.backmark_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic backmark institution', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic backmark school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES
      (f.original_reviewer_id, f.tenant_id, f.school_id, 'original-reviewer', 'Original reviewer', 'unused', 'active'),
      (f.assignee_id, f.tenant_id, f.school_id, 'backmark-assignee', 'Backmark assignee', 'unused', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status,
      grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic backmark exam', 'physics', 'quiz', 10, 'grading',
      'human_review_required', 'manual_after_confirmation', f.original_reviewer_id);
    INSERT INTO public.question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'short_answer', 10, 1, 'active');
    INSERT INTO public.submission (id, tenant_id, exam_id, source_type, status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, 'manual_import', 'created', f.original_reviewer_id);
    INSERT INTO public.file_asset (id, tenant_id, school_id, exam_id, submission_id, owner_type, owner_id,
      original_name, content_type, size_bytes, hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES (f.asset_id, f.tenant_id, f.school_id, f.exam_id, f.submission_id, 'submission_page', f.submission_id,
      'synthetic.png', 'image/png', 1, repeat('a', 64), 'backmark-tests', f.asset_id::text, 'private', f.original_reviewer_id);
    INSERT INTO public.submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.page_id, f.tenant_id, f.submission_id, f.asset_id, 1, 'accepted');
    INSERT INTO public.answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no,
      bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.page_id, f.question_id, 'Q1',
      '{"x":0.1,"y":0.1,"w":0.5,"h":0.5}', 'manual', 'accepted');
    INSERT INTO public.review_task (id, tenant_id, exam_id, question_id, question_no, answer_segment_id,
      submission_id, anonymous_code, source, status, assigned_to, created_by)
    VALUES (f.task_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id, f.submission_id, 'synthetic',
      'manual_sample', 'completed', f.original_reviewer_id, f.original_reviewer_id);
    INSERT INTO public.human_grade (id, tenant_id, review_task_id, answer_segment_id, reviewer_id, score,
      max_score, grade_round)
    VALUES (f.original_grade_id, f.tenant_id, f.task_id, f.segment_id, f.original_reviewer_id, 5, 10, 'single');
    INSERT INTO public.backmark_batch (id, tenant_id, exam_id, question_id, source_incident_id,
      selector_json, policy_json, affected_count, status, created_by)
    VALUES
      (f.batch_id, f.tenant_id, f.exam_id, f.question_id, 'synthetic-review', '{"sample":1}',
        '{"disposition":"confirm"}', 1, 'ready_for_confirmation', f.original_reviewer_id),
      (f.spare_batch_id, f.tenant_id, f.exam_id, f.question_id, 'synthetic-cancelled-batch', '{}',
        '{}', 1, 'cancelled', f.original_reviewer_id),
      (f.empty_batch_id, f.tenant_id, f.exam_id, f.question_id, 'synthetic-empty-batch', '{}',
        '{}', 0, 'cancelled', f.original_reviewer_id);
    INSERT INTO public.backmark_item (id, tenant_id, batch_id, review_task_id, original_grade_id,
      original_reviewer_id, reassigned_to, original_score, max_score, status)
    VALUES
      (f.item_id, f.tenant_id, f.batch_id, f.task_id, f.original_grade_id,
        f.original_reviewer_id, f.assignee_id, 5, 10, 'in_progress'),
      (f.spare_item_id, f.tenant_id, f.spare_batch_id, f.task_id, f.original_grade_id,
        f.original_reviewer_id, f.assignee_id, 5, 10, 'cancelled');
    INSERT INTO public.backmark_grade (id, tenant_id, backmark_item_id, reviewer_id, score, max_score,
      rubric_selections, comments)
    VALUES (f.grade_id, f.tenant_id, f.item_id, f.assignee_id, 6, 10, '[]', 'Synthetic candidate score');
    UPDATE public.backmark_item SET new_grade_id = f.grade_id, new_score = 6, diff = 1,
      status = 'diff_ready', revision = 2 WHERE id = f.item_id;
  END LOOP;
END $$;

CREATE TEMP TABLE backmark_history ON COMMIT PRESERVE ROWS AS
SELECT 'backmark_batch'::text AS table_name, b.tenant_id, b.id, to_jsonb(b) AS payload
FROM public.backmark_batch b JOIN pg_temp.backmark_fixture f USING (tenant_id)
UNION ALL
SELECT 'backmark_item', i.tenant_id, i.id, to_jsonb(i)
FROM public.backmark_item i JOIN pg_temp.backmark_fixture f USING (tenant_id)
UNION ALL
SELECT 'backmark_grade', g.tenant_id, g.id, to_jsonb(g)
FROM public.backmark_grade g JOIN pg_temp.backmark_fixture f USING (tenant_id);

-- 三表的插入各自使用已提交的父记录，避免外键必填条件遮蔽策略拒绝。
CREATE FUNCTION pg_temp.insert_backmark_fixture(target text, f pg_temp.backmark_fixture) RETURNS uuid
LANGUAGE plpgsql AS $$
DECLARE written uuid;
BEGIN
  CASE target
    WHEN 'backmark_batch' THEN
      INSERT INTO public.backmark_batch (id, tenant_id, exam_id, question_id, source_incident_id, created_by)
      VALUES (f.write_batch_id, f.tenant_id, f.exam_id, f.question_id, 'synthetic-isolation', f.original_reviewer_id)
      RETURNING id INTO written;
    WHEN 'backmark_item' THEN
      INSERT INTO public.backmark_item (id, tenant_id, batch_id, review_task_id, original_grade_id,
        original_reviewer_id, reassigned_to, original_score, max_score)
      VALUES (f.write_item_id, f.tenant_id, f.empty_batch_id, f.task_id, f.original_grade_id,
        f.original_reviewer_id, f.assignee_id, 5, 10)
      RETURNING id INTO written;
    WHEN 'backmark_grade' THEN
      INSERT INTO public.backmark_grade (id, tenant_id, backmark_item_id, reviewer_id, score, max_score)
      VALUES (f.write_grade_id, f.tenant_id, f.spare_item_id, f.assignee_id, 7, 10)
      RETURNING id INTO written;
  END CASE;
  RETURN written;
END $$;
