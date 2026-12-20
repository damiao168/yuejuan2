SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DO $$
BEGIN
  IF current_database() !~ '_test$' THEN
    RAISE EXCEPTION 'Use a dedicated, disposable database with a name ending in _test';
  END IF;
  IF (SELECT max(left(filename, 6)) FROM public.schema_migration) IS DISTINCT FROM '000255' THEN
    RAISE EXCEPTION 'Expected migration ledger at 000255';
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = session_user AND rolsuper) THEN
    RAISE EXCEPTION 'The disposable fixture needs a superuser to set session authorization';
  END IF;
END $$;

-- 每个租户使用独立的真实外键、发布快照和工作流记录，在应用候选策略前写入。
CREATE TEMP TABLE phase022_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
  gen_random_uuid() AS actor_id, gen_random_uuid() AS year_id,
  gen_random_uuid() AS cohort_id, gen_random_uuid() AS grade_id,
  gen_random_uuid() AS class_id, gen_random_uuid() AS student_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS question_id,
  gen_random_uuid() AS submission_id, gen_random_uuid() AS file_id,
  gen_random_uuid() AS page_id, gen_random_uuid() AS segment_id,
  gen_random_uuid() AS final_id, gen_random_uuid() AS submission_grade_id,
  gen_random_uuid() AS release_id, gen_random_uuid() AS restart_release_id,
  gen_random_uuid() AS legacy_appeal_id, gen_random_uuid() AS question_appeal_id,
  gen_random_uuid() AS job_id, gen_random_uuid() AS spare_job_id,
  gen_random_uuid() AS regrade_item_id, gen_random_uuid() AS regrade_event_id,
  gen_random_uuid() AS question_event_id, gen_random_uuid() AS adjustment_id,
  gen_random_uuid() AS write_job_id, gen_random_uuid() AS write_item_id,
  gen_random_uuid() AS write_regrade_event_id, gen_random_uuid() AS write_question_event_id,
  gen_random_uuid() AS write_adjustment_id
FROM generate_series(1, 2) AS n;

CREATE TEMP TABLE phase022_rows (
  table_name text NOT NULL,
  tenant_id uuid NOT NULL,
  row_id uuid NOT NULL,
  payload jsonb NOT NULL
) ON COMMIT PRESERVE ROWS;

SET LOCAL edugrade.tenant_id = 'maintenance';

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  v record;
  target record;
BEGIN
  FOR f IN SELECT * FROM pg_temp.phase022_fixture ORDER BY n LOOP
    INSERT INTO tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic institution', f.tenant_id::text, 'active');
    INSERT INTO school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic school', f.school_id::text, 'active');
    INSERT INTO app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES (f.actor_id, f.tenant_id, f.school_id, 'phase022-actor', 'Synthetic actor', 'unused', 'active');
    INSERT INTO academic_year (id, tenant_id, school_id, name, start_year, end_year, starts_at, ends_at)
    VALUES (f.year_id, f.tenant_id, f.school_id, 'Synthetic year', 2026, 2027, '2026-09-01', '2027-08-31');
    INSERT INTO grade_cohort (id, tenant_id, school_id, education_stage, entry_year, expected_graduation_year, name)
    VALUES (f.cohort_id, f.tenant_id, f.school_id, 'junior', 2026, 2029, 'Synthetic cohort');
    INSERT INTO grade (id, tenant_id, school_id, name, status, academic_year_id, grade_cohort_id)
    VALUES (f.grade_id, f.tenant_id, f.school_id, 'Synthetic grade', 'active', f.year_id, f.cohort_id);
    INSERT INTO school_class (id, tenant_id, school_id, grade_id, name, code, status, academic_year_id, grade_cohort_id)
    VALUES (f.class_id, f.tenant_id, f.school_id, f.grade_id, 'Synthetic class', f.class_id::text, 'active', f.year_id, f.cohort_id);
    INSERT INTO student (id, tenant_id, school_id, class_id, student_no, name, status)
    VALUES (f.student_id, f.tenant_id, f.school_id, f.class_id, f.student_id::text, 'Synthetic student', 'active');
    INSERT INTO exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic RLS exam', 'physics', 'quiz', 10, 'grading',
      'human_review_required', 'manual_after_confirmation', f.actor_id);
    INSERT INTO question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'calculation', 10, 1, 'active');
    INSERT INTO exam_candidate_snapshot
      (tenant_id, exam_id, student_id, student_no_snapshot, student_name_snapshot, grade_id_snapshot, grade_name_snapshot, class_id_snapshot, class_name_snapshot)
    VALUES (f.tenant_id, f.exam_id, f.student_id, f.student_id::text, 'Synthetic student', f.grade_id, 'Synthetic grade', f.class_id, 'Synthetic class');
    INSERT INTO submission (id, tenant_id, exam_id, student_id, candidate_no, source_type, status,
      expected_page_count, actual_page_count, quality_status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, f.student_id, f.student_id::text, 'manual_import',
      'quality_checked', 1, 1, 'passed', f.actor_id);
    INSERT INTO file_asset (id, tenant_id, exam_id, owner_type, owner_id, original_name, content_type, size_bytes,
      hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES (f.file_id, f.tenant_id, f.exam_id, 'exam', f.exam_id, 'synthetic.png', 'image/png', 1,
      repeat(replace(f.file_id::text, '-', ''), 2), 'test', f.file_id::text, 'tenant', f.actor_id);
    INSERT INTO submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.page_id, f.tenant_id, f.submission_id, f.file_id, 1, 'accepted');
    INSERT INTO answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no, bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.page_id, f.question_id, 'Q1', '{}', 'manual', 'accepted');
    INSERT INTO final_grade (id, tenant_id, exam_id, question_id, question_no, answer_segment_id, submission_id,
      anonymous_code, score, max_score, source, status, created_by)
    VALUES (f.final_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id, f.submission_id,
      f.student_id::text, 5, 10, 'single_review', 'pending_confirmation', f.actor_id);
    INSERT INTO submission_grade (id, tenant_id, exam_id, submission_id, student_id, anonymous_code,
      total_score, max_score, status, created_by)
    VALUES (f.submission_grade_id, f.tenant_id, f.exam_id, f.submission_id, f.student_id, f.student_id::text,
      5, 10, 'pending_confirmation', f.actor_id);

    FOR v IN SELECT * FROM (VALUES (f.release_id, 1), (f.restart_release_id, 2)) AS versions(id, no) LOOP
      INSERT INTO score_release (id, tenant_id, exam_id, version, source, reason, idempotency_key, created_by)
      VALUES (v.id, f.tenant_id, f.exam_id, v.no, 'initial', 'Synthetic publication', 'phase022:' || v.id, f.actor_id);
      INSERT INTO score_release_item (tenant_id, release_id, student_id, submission_id, total_score, max_score, status, snapshot_hash)
      VALUES (f.tenant_id, v.id, f.student_id, f.submission_id, 5, 10, 'published', repeat('a', 64));
      INSERT INTO score_release_question (tenant_id, release_id, submission_id, question_id, question_no, final_grade_id, score, max_score, source_type)
      VALUES (f.tenant_id, v.id, f.submission_id, f.question_id, 'Q1', f.final_id, 5, 10, 'single_review');
      UPDATE score_release SET status = 'published', published_by = f.actor_id, published_at = now()
      WHERE tenant_id = f.tenant_id AND id = v.id;
    END LOOP;

    INSERT INTO appeal (id, tenant_id, exam_id, submission_id, submission_grade_id, student_id, target_type,
      final_grade_id, question_id, question_no, reason, status, created_by)
    VALUES (f.legacy_appeal_id, f.tenant_id, f.exam_id, f.submission_id, f.submission_grade_id, f.student_id,
      'question', f.final_id, f.question_id, 'Q1', 'Synthetic legacy appeal', 'submitted', f.actor_id);
    INSERT INTO question_appeal (id, tenant_id, exam_id, student_id, submission_id, source_release_id, source_release_version,
      question_id, question_no, source_final_grade_id, source_score, source_max_score, reason_code, reason, created_by)
    VALUES (f.question_appeal_id, f.tenant_id, f.exam_id, f.student_id, f.submission_id, f.release_id, 1,
      f.question_id, 'Q1', f.final_id, 5, 10, 'other', 'Synthetic question appeal', f.actor_id);

    INSERT INTO regrade_job (id, tenant_id, exam_id, question_id, source_release_id, reason_code, reason_text, strategy, idempotency_key, created_by)
    VALUES
      (f.job_id, f.tenant_id, f.exam_id, f.question_id, f.release_id, 'other', 'Synthetic historical regrade',
        'human_recheck', 'phase022-history:' || f.job_id, f.actor_id),
      (f.spare_job_id, f.tenant_id, f.exam_id, f.question_id, f.restart_release_id, 'other', 'Synthetic available regrade',
        'human_recheck', 'phase022-spare:' || f.spare_job_id, f.actor_id);
    INSERT INTO regrade_item (id, tenant_id, job_id, submission_id, old_final_grade_id, old_score, max_score)
    VALUES (f.regrade_item_id, f.tenant_id, f.job_id, f.submission_id, f.final_id, 5, 10);
    INSERT INTO regrade_event (id, tenant_id, job_id, item_id, event_type, actor_id, payload)
    VALUES (f.regrade_event_id, f.tenant_id, f.job_id, NULL, 'created', f.actor_id, '{"fixture":"historical"}');
    INSERT INTO question_appeal_event (id, tenant_id, appeal_id, event_type, actor_id, payload)
    VALUES (f.question_event_id, f.tenant_id, f.question_appeal_id, 'submitted', f.actor_id, '{"fixture":"historical"}');
    INSERT INTO score_adjustment (id, tenant_id, appeal_id, exam_id, submission_id, submission_grade_id,
      final_grade_id, question_id, question_no, previous_score, adjusted_score, delta, reason, adjusted_by)
    VALUES (f.adjustment_id, f.tenant_id, f.legacy_appeal_id, f.exam_id, f.submission_id, f.submission_grade_id, f.final_id,
      f.question_id, 'Q1', 5, 6, 1, 'Synthetic historical adjustment', f.actor_id);

    FOR target IN SELECT * FROM (VALUES
      ('regrade_job', f.job_id), ('regrade_job', f.spare_job_id),
      ('regrade_item', f.regrade_item_id), ('regrade_event', f.regrade_event_id),
      ('question_appeal_event', f.question_event_id), ('score_adjustment', f.adjustment_id)
    ) AS history(table_name, row_id) LOOP
      EXECUTE format('INSERT INTO pg_temp.phase022_rows SELECT $1, tenant_id, id, to_jsonb(row_data)
        FROM public.%I AS row_data WHERE id = $2', target.table_name)
        USING target.table_name, target.row_id;
    END LOOP;
  END LOOP;
  IF (SELECT count(*) FROM pg_temp.phase022_rows) <> 12 THEN
    RAISE EXCEPTION 'Historical fixture is incomplete';
  END IF;
END $$;
