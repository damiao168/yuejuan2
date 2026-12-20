SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

DO $$
BEGIN
  IF current_database() !~ '_test$' THEN
    RAISE EXCEPTION 'Use a dedicated, disposable database with a name ending in _test';
  END IF;
  IF (SELECT max(left(filename, 6)) FROM public.schema_migration) IS DISTINCT FROM '000256' THEN
    RAISE EXCEPTION 'Expected migration ledger at 000256';
  END IF;
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = session_user AND rolsuper) THEN
    RAISE EXCEPTION 'The disposable fixture needs a superuser to set session authorization';
  END IF;
END $$;

CREATE TEMP TABLE phase022_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id,
  gen_random_uuid() AS actor_id, gen_random_uuid() AS year_id,
  gen_random_uuid() AS cohort_id, gen_random_uuid() AS grade_id,
  gen_random_uuid() AS class_id, gen_random_uuid() AS student_id, gen_random_uuid() AS spare_student_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS question_id, gen_random_uuid() AS snapshot_id,
  gen_random_uuid() AS submission_id, gen_random_uuid() AS file_id, gen_random_uuid() AS page_id,
  gen_random_uuid() AS spare_submission_id, gen_random_uuid() AS spare_file_id, gen_random_uuid() AS spare_page_id,
  gen_random_uuid() AS segment_id, gen_random_uuid() AS spare_segment_id,
  gen_random_uuid() AS history_group_id, gen_random_uuid() AS spare_group_id, gen_random_uuid() AS write_group_id,
  gen_random_uuid() AS history_sample_id, gen_random_uuid() AS write_sample_id,
  gen_random_uuid() AS history_decision_id, gen_random_uuid() AS write_decision_id,
  gen_random_uuid() AS history_candidate_id, gen_random_uuid() AS write_candidate_id
FROM generate_series(1, 2) AS n;

CREATE TEMP TABLE phase022_rows (
  table_name text NOT NULL,
  tenant_id uuid NOT NULL,
  row_id uuid NOT NULL,
  segment_id uuid,
  payload jsonb NOT NULL
) ON COMMIT PRESERVE ROWS;

-- 成员的主键由分组和片段组成。测试按全局唯一的合成对象定位，谓词不提前过滤租户。
CREATE FUNCTION pg_temp.phase022_row_predicate(target text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE WHEN target = 'answer_group_member'
    THEN 'group_id = $1 AND segment_id = $2'
    ELSE 'id = $1 AND $2::uuid IS NULL' END
$$;

-- 写入范围测试共用相同输入。子表的父对象提前建立，越界测试不依赖先成功写入另一张表。
CREATE FUNCTION pg_temp.phase022_write_row(target text, f pg_temp.phase022_fixture, historical boolean DEFAULT false)
RETURNS uuid LANGUAGE plpgsql AS $$
DECLARE written uuid;
BEGIN
  CASE target
    WHEN 'answer_group' THEN
      INSERT INTO public.answer_group (id, tenant_id, exam_id, question_id, exam_question_snapshot_id,
        build_input_hash, algorithm_version, representation_version, member_count, representative_submission_id,
        homogeneity, minimum_sample, created_by)
      VALUES (CASE WHEN historical THEN f.history_group_id ELSE f.write_group_id END, f.tenant_id, f.exam_id,
        f.question_id, f.snapshot_id, repeat('a', 64), 'deterministic-complete-link-v2',
        'normalized-char-bigram-v2', 2, f.submission_id, 0.95, 1, f.actor_id)
      RETURNING id INTO written;
    WHEN 'answer_group_member' THEN
      INSERT INTO public.answer_group_member (tenant_id, group_id, submission_id, segment_id, representation_hash,
        similarity, outlier_score, is_representative)
      VALUES (f.tenant_id, f.history_group_id, CASE WHEN historical THEN f.submission_id ELSE f.spare_submission_id END,
        CASE WHEN historical THEN f.segment_id ELSE f.spare_segment_id END, repeat('b', 64), 0.95, 0.05, historical)
      RETURNING group_id INTO written;
    WHEN 'answer_group_sample_review' THEN
      INSERT INTO public.answer_group_sample_review (id, tenant_id, group_id, segment_id, outcome, notes, reviewed_by)
      VALUES (CASE WHEN historical THEN f.history_sample_id ELSE f.write_sample_id END, f.tenant_id,
        CASE WHEN historical THEN f.history_group_id ELSE f.spare_group_id END, f.segment_id,
        'accepted', 'Synthetic sample', f.actor_id)
      RETURNING id INTO written;
    WHEN 'answer_group_decision' THEN
      INSERT INTO public.answer_group_decision (id, tenant_id, group_id, score_candidate_json,
        rubric_selection_json, sample_size, min_sample, created_by, updated_by)
      VALUES (CASE WHEN historical THEN f.history_decision_id ELSE f.write_decision_id END, f.tenant_id,
        CASE WHEN historical THEN f.history_group_id ELSE f.spare_group_id END,
        '{"score":6}', '{"points":["synthetic"]}', 1, 1, f.actor_id, f.actor_id)
      RETURNING id INTO written;
    WHEN 'answer_group_automation_candidate' THEN
      -- 活动分值候选在行策略前查父分组。隔离用待人工候选命中行策略，版本约束在独立场景单测。
      INSERT INTO public.answer_group_automation_candidate (id, tenant_id, group_id, submission_id, segment_id,
        decision_revision, candidate_kind, score_candidate_json, rubric_selection_json, status, algorithm_version, created_by)
      VALUES (CASE WHEN historical THEN f.history_candidate_id ELSE f.write_candidate_id END, f.tenant_id,
        CASE WHEN historical THEN f.history_group_id ELSE f.spare_group_id END, f.submission_id, f.segment_id,
        1, 'group_score', '{"score":6}', '{"points":["synthetic"]}',
        CASE WHEN historical THEN 'active' ELSE 'manual_required' END, 'deterministic-complete-link-v2', f.actor_id)
      RETURNING id INTO written;
  END CASE;
  RETURN written;
END $$;

SET LOCAL edugrade.tenant_id = 'maintenance';

DO $$
DECLARE
  f pg_temp.phase022_fixture%ROWTYPE;
  target record;
BEGIN
  FOR f IN SELECT * FROM pg_temp.phase022_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic institution', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES (f.actor_id, f.tenant_id, f.school_id, 'phase022-actor', 'Synthetic actor', 'unused', 'active');
    INSERT INTO public.academic_year (id, tenant_id, school_id, name, start_year, end_year, starts_at, ends_at)
    VALUES (f.year_id, f.tenant_id, f.school_id, 'Synthetic year', 2026, 2027, '2026-09-01', '2027-08-31');
    INSERT INTO public.grade_cohort (id, tenant_id, school_id, education_stage, entry_year, expected_graduation_year, name)
    VALUES (f.cohort_id, f.tenant_id, f.school_id, 'junior', 2026, 2029, 'Synthetic cohort');
    INSERT INTO public.grade (id, tenant_id, school_id, name, status, academic_year_id, grade_cohort_id)
    VALUES (f.grade_id, f.tenant_id, f.school_id, 'Synthetic grade', 'active', f.year_id, f.cohort_id);
    INSERT INTO public.school_class (id, tenant_id, school_id, grade_id, name, code, status, academic_year_id, grade_cohort_id)
    VALUES (f.class_id, f.tenant_id, f.school_id, f.grade_id, 'Synthetic class', f.class_id::text, 'active', f.year_id, f.cohort_id);
    INSERT INTO public.student (id, tenant_id, school_id, class_id, student_no, name, status)
    VALUES (f.student_id, f.tenant_id, f.school_id, f.class_id, f.student_id::text, 'Synthetic student', 'active'),
      (f.spare_student_id, f.tenant_id, f.school_id, f.class_id, f.spare_student_id::text, 'Synthetic spare student', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic answer-group exam', 'physics', 'quiz', 10, 'grading',
      'human_review_required', 'manual_after_confirmation', f.actor_id);
    INSERT INTO public.question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'calculation', 10, 1, 'active');
    INSERT INTO public.exam_question_snapshot (id, tenant_id, exam_id, question_id, subject_profile_id, subject_profile_version,
      archetype_code, allowed_evidence_types, risk_tier, profile_snapshot_json, archetype_snapshot_json,
      rubric_snapshot_json, scoring_policy_snapshot_json, content_hash)
    SELECT f.snapshot_id, f.tenant_id, f.exam_id, f.question_id, p.id, p.version, 'exact_text', '["exact_text"]',
      'R1', '{}', '{}', '{}', '{"mode":"AI_ASSIST"}', repeat('c', 64)
    FROM public.subject_profile AS p WHERE p.tenant_id = f.tenant_id AND p.code = 'junior.physics.standard' AND p.version = 1;
    INSERT INTO public.exam_candidate_snapshot
      (tenant_id, exam_id, student_id, student_no_snapshot, student_name_snapshot, grade_id_snapshot, grade_name_snapshot, class_id_snapshot, class_name_snapshot)
    VALUES (f.tenant_id, f.exam_id, f.student_id, f.student_id::text, 'Synthetic student', f.grade_id, 'Synthetic grade', f.class_id, 'Synthetic class'),
      (f.tenant_id, f.exam_id, f.spare_student_id, f.spare_student_id::text, 'Synthetic spare student', f.grade_id, 'Synthetic grade', f.class_id, 'Synthetic class');
    INSERT INTO public.submission (id, tenant_id, exam_id, student_id, candidate_no, source_type, status,
      expected_page_count, actual_page_count, quality_status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, f.student_id, f.student_id::text, 'manual_import',
      'quality_checked', 1, 1, 'passed', f.actor_id),
      (f.spare_submission_id, f.tenant_id, f.exam_id, f.spare_student_id, f.spare_student_id::text, 'manual_import',
        'quality_checked', 1, 1, 'passed', f.actor_id);
    INSERT INTO public.file_asset (id, tenant_id, exam_id, owner_type, owner_id, original_name, content_type, size_bytes,
      hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES (f.file_id, f.tenant_id, f.exam_id, 'exam', f.exam_id, 'synthetic.png', 'image/png', 1,
      repeat(replace(f.file_id::text, '-', ''), 2), 'test', f.file_id::text, 'tenant', f.actor_id),
      (f.spare_file_id, f.tenant_id, f.exam_id, 'exam', f.exam_id, 'synthetic-spare.png', 'image/png', 1,
        repeat(replace(f.spare_file_id::text, '-', ''), 2), 'test', f.spare_file_id::text, 'tenant', f.actor_id);
    INSERT INTO public.submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.page_id, f.tenant_id, f.submission_id, f.file_id, 1, 'accepted'),
      (f.spare_page_id, f.tenant_id, f.spare_submission_id, f.spare_file_id, 1, 'accepted');
    INSERT INTO public.answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no, bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.page_id, f.question_id, 'Q1', '{}', 'manual', 'accepted'),
      (f.spare_segment_id, f.tenant_id, f.spare_submission_id, f.spare_page_id, f.question_id, 'Q1', '{}', 'manual', 'accepted');

    FOR target IN SELECT * FROM (VALUES
      ('answer_group', f.history_group_id, NULL::uuid),
      ('answer_group_member', f.history_group_id, f.segment_id),
      ('answer_group_sample_review', f.history_sample_id, NULL::uuid),
      ('answer_group_decision', f.history_decision_id, NULL::uuid),
      ('answer_group_automation_candidate', f.history_candidate_id, NULL::uuid)
    ) AS history(table_name, row_id, segment_id) LOOP
      PERFORM pg_temp.phase022_write_row(target.table_name, f, true);
      EXECUTE format('INSERT INTO pg_temp.phase022_rows SELECT $3, tenant_id, $1, $2, to_jsonb(row_data)
        FROM public.%I AS row_data WHERE %s', target.table_name, pg_temp.phase022_row_predicate(target.table_name))
        USING target.row_id, target.segment_id, target.table_name;
    END LOOP;

    INSERT INTO public.answer_group (id, tenant_id, exam_id, question_id, exam_question_snapshot_id,
      build_input_hash, algorithm_version, representation_version, member_count, representative_submission_id,
      homogeneity, minimum_sample, created_by)
    VALUES (f.spare_group_id, f.tenant_id, f.exam_id, f.question_id, f.snapshot_id, repeat('d', 64),
      'deterministic-complete-link-v2', 'normalized-char-bigram-v2', 1, f.submission_id, 1, 1, f.actor_id);
    INSERT INTO public.answer_group_member (tenant_id, group_id, submission_id, segment_id, representation_hash,
      similarity, outlier_score, is_representative)
    VALUES (f.tenant_id, f.spare_group_id, f.submission_id, f.segment_id, repeat('b', 64), 1, 0, true);
  END LOOP;
  IF (SELECT count(*) FROM pg_temp.phase022_rows) <> 10 THEN
    RAISE EXCEPTION 'Historical fixture is incomplete';
  END IF;
END $$;
