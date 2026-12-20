SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE release_evidence_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id, gen_random_uuid() AS actor_id,
  gen_random_uuid() AS year_id, gen_random_uuid() AS cohort_id, gen_random_uuid() AS grade_id,
  gen_random_uuid() AS class_id, gen_random_uuid() AS student_id, gen_random_uuid() AS exam_id,
  gen_random_uuid() AS question_id, gen_random_uuid() AS submission_id, gen_random_uuid() AS source_asset_id,
  gen_random_uuid() AS source_page_id, gen_random_uuid() AS segment_id, gen_random_uuid() AS final_id,
  gen_random_uuid() AS paper_id, gen_random_uuid() AS template_id, gen_random_uuid() AS published_id,
  gen_random_uuid() AS draft_id, gen_random_uuid() AS candidate_id, gen_random_uuid() AS published_fact_id,
  gen_random_uuid() AS draft_fact_id, gen_random_uuid() AS candidate_fact_id,
  gen_random_uuid() AS published_page_id, gen_random_uuid() AS draft_page_id, gen_random_uuid() AS candidate_page_id,
  gen_random_uuid() AS published_asset_id, gen_random_uuid() AS draft_asset_id, gen_random_uuid() AS candidate_asset_id
FROM generate_series(1, 2) AS n;

DO $$
DECLARE
  f pg_temp.release_evidence_fixture%ROWTYPE;
  version record;
BEGIN
  FOR f IN SELECT * FROM pg_temp.release_evidence_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic release tenant', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic release school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES (f.actor_id, f.tenant_id, f.school_id, 'release-operator', 'Release operator', 'unused', 'active');
    INSERT INTO public.academic_year (id, tenant_id, school_id, name, start_year, end_year, starts_at, ends_at)
    VALUES (f.year_id, f.tenant_id, f.school_id, 'Synthetic year', 2026, 2027, '2026-09-01', '2027-08-31');
    INSERT INTO public.grade_cohort (id, tenant_id, school_id, education_stage, entry_year, expected_graduation_year, name)
    VALUES (f.cohort_id, f.tenant_id, f.school_id, 'junior', 2026, 2029, 'Synthetic cohort');
    INSERT INTO public.grade (id, tenant_id, school_id, name, status, academic_year_id, grade_cohort_id)
    VALUES (f.grade_id, f.tenant_id, f.school_id, 'Synthetic grade', 'active', f.year_id, f.cohort_id);
    INSERT INTO public.school_class (id, tenant_id, school_id, grade_id, name, code, status, academic_year_id, grade_cohort_id)
    VALUES (f.class_id, f.tenant_id, f.school_id, f.grade_id, 'Synthetic class', f.class_id::text, 'active', f.year_id, f.cohort_id);
    INSERT INTO public.student (id, tenant_id, school_id, class_id, student_no, name, status)
    VALUES (f.student_id, f.tenant_id, f.school_id, f.class_id, f.student_id::text, 'Synthetic student', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status,
      grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic published exam', 'physics', 'quiz', 10, 'grading',
      'human_review_required', 'manual_after_confirmation', f.actor_id);
    INSERT INTO public.question (id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
    VALUES (f.question_id, f.tenant_id, f.exam_id, 'Q1', 'calculation', 10, 1, 'active');
    INSERT INTO public.submission (id, tenant_id, exam_id, student_id, candidate_no, source_type, status,
      expected_page_count, actual_page_count, quality_status, collected_by)
    VALUES (f.submission_id, f.tenant_id, f.exam_id, f.student_id, f.student_id::text, 'manual_import',
      'quality_checked', 1, 1, 'passed', f.actor_id);
    INSERT INTO public.file_asset (id, tenant_id, exam_id, owner_type, owner_id, original_name, content_type, size_bytes,
      hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES (f.source_asset_id, f.tenant_id, f.exam_id, 'exam', f.exam_id, 'source.png', 'image/png', 1,
      repeat('a', 64), 'release-evidence-tests', f.source_asset_id::text, 'private', f.actor_id);
    INSERT INTO public.submission_page (id, tenant_id, submission_id, file_asset_id, page_no, status)
    VALUES (f.source_page_id, f.tenant_id, f.submission_id, f.source_asset_id, 1, 'accepted');
    INSERT INTO public.answer_segment (id, tenant_id, submission_id, submission_page_id, question_id, question_no, bbox, source, status)
    VALUES (f.segment_id, f.tenant_id, f.submission_id, f.source_page_id, f.question_id, 'Q1', '{}', 'manual', 'accepted');
    INSERT INTO public.final_grade (id, tenant_id, exam_id, question_id, question_no, answer_segment_id, submission_id,
      anonymous_code, score, max_score, source, status, created_by)
    VALUES (f.final_id, f.tenant_id, f.exam_id, f.question_id, 'Q1', f.segment_id, f.submission_id,
      f.student_id::text, 5, 10, 'single_review', 'pending_confirmation', f.actor_id);
    INSERT INTO public.exam_paper (id, tenant_id, exam_id, file_asset_id, version_no, status, uploaded_by)
    VALUES (f.paper_id, f.tenant_id, f.exam_id, f.source_asset_id, 1, 'draft', f.actor_id);
    INSERT INTO public.answer_sheet_template (id, tenant_id, exam_id, exam_paper_id, version_no, name,
      status, page_count, layout, content_hash, created_by, locked_by, locked_at)
    VALUES (f.template_id, f.tenant_id, f.exam_id, f.paper_id, 1, 'Synthetic release template', 'locked',
      1, '{}', repeat('b', 64), f.actor_id, f.actor_id, now());

    -- 当前发布和未发布草稿各留一份冻结证据。候选版本提供独立外键和唯一键用于写入探针。
    FOR version IN SELECT * FROM (VALUES
      (1, f.published_id, f.published_fact_id, f.published_page_id, f.published_asset_id),
      (2, f.draft_id, f.draft_fact_id, f.draft_page_id, f.draft_asset_id),
      (3, f.candidate_id, f.candidate_fact_id, f.candidate_page_id, f.candidate_asset_id)
    ) AS v(number,id,fact_id,page_id,asset_id) LOOP
      INSERT INTO public.score_release (id, tenant_id, exam_id, version, source, reason, idempotency_key, visibility_policy, created_by)
      VALUES (version.id, f.tenant_id, f.exam_id, version.number, 'initial', 'Synthetic publication',
        'release-evidence:' || version.id, '{"show_question_scores":true,"show_high_score_paper":true}', f.actor_id);
      INSERT INTO public.score_release_item (tenant_id, release_id, student_id, submission_id, total_score, max_score, status, snapshot_hash)
      VALUES (f.tenant_id, version.id, f.student_id, f.submission_id, 5, 10, 'published', repeat('c', 64));
      INSERT INTO public.file_asset (id, tenant_id, exam_id, owner_type, owner_id, original_name, content_type, size_bytes,
        hash_sha256, storage_bucket, storage_key, visibility, uploaded_by, legal_hold)
      VALUES (version.asset_id, f.tenant_id, f.exam_id, 'score_release_anonymous_page', version.page_id, 'anonymous.png',
        'image/png', 1, repeat('d', 64), 'release-evidence-tests', version.asset_id::text, 'private', f.actor_id, true);
      IF version.number=3 THEN CONTINUE; END IF;
      INSERT INTO public.score_release_question (id, tenant_id, release_id, submission_id, question_id, question_no,
        final_grade_id, score, max_score, source_type)
      VALUES (version.fact_id, f.tenant_id, version.id, f.submission_id, f.question_id, 'Q1',
        f.final_id, 5, 10, 'single_review');
      INSERT INTO public.score_release_anonymous_page (id, tenant_id, release_id, source_submission_page_id, page_no,
        file_asset_id, source_sha256, derived_sha256, template_id, template_content_hash, redaction_version, created_by)
      VALUES (version.page_id, f.tenant_id, version.id, f.source_page_id, 1, version.asset_id,
        repeat('a', 64), repeat('d', 64), f.template_id, repeat('b', 64), 'identity-regions-v1', f.actor_id);
    END LOOP;
    UPDATE public.score_release SET status='published', published_by=f.actor_id, published_at=now()
    WHERE tenant_id=f.tenant_id AND id=f.published_id;
    INSERT INTO public.score_release_current (tenant_id, exam_id, release_id)
    VALUES (f.tenant_id, f.exam_id, f.published_id);
    IF f.n=2 THEN
      UPDATE public.score_release_anonymous_page SET revoked_by=f.actor_id, revoked_at=now()
      WHERE tenant_id=f.tenant_id AND id=f.published_page_id;
    END IF;
  END LOOP;
END $$;

CREATE TEMP TABLE release_evidence_history ON COMMIT PRESERVE ROWS AS
SELECT 'score_release_question'::text AS table_name, q.tenant_id, q.id, to_jsonb(q) AS payload
FROM public.score_release_question q JOIN pg_temp.release_evidence_fixture f ON q.id IN (f.published_fact_id,f.draft_fact_id)
UNION ALL
SELECT 'score_release_anonymous_page', p.tenant_id, p.id, to_jsonb(p)
FROM public.score_release_anonymous_page p
JOIN pg_temp.release_evidence_fixture f ON p.id IN (f.published_page_id,f.draft_page_id);
