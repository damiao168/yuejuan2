SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE print_ledger_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id, gen_random_uuid() AS actor_id,
  gen_random_uuid() AS year_id, gen_random_uuid() AS cohort_id, gen_random_uuid() AS grade_id,
  gen_random_uuid() AS class_id, gen_random_uuid() AS student_id, gen_random_uuid() AS exam_id,
  gen_random_uuid() AS asset_id, gen_random_uuid() AS paper_id, gen_random_uuid() AS template_id,
  gen_random_uuid() AS batch_id, gen_random_uuid() AS sheet_id, gen_random_uuid() AS page_id,
  gen_random_uuid() AS export_id, gen_random_uuid() AS task_id
FROM generate_series(1, 2) AS n;

DO $$
DECLARE f pg_temp.print_ledger_fixture%ROWTYPE;
BEGIN
  FOR f IN SELECT * FROM pg_temp.print_ledger_fixture ORDER BY n LOOP
    INSERT INTO public.tenant (id, tenant_id, name, code, status)
    VALUES (f.tenant_id, f.tenant_id, 'Synthetic print institution', f.tenant_id::text, 'active');
    INSERT INTO public.school (id, tenant_id, name, code, status)
    VALUES (f.school_id, f.tenant_id, 'Synthetic print school', f.school_id::text, 'active');
    INSERT INTO public.app_user (id, tenant_id, school_id, username, display_name, password_hash, status)
    VALUES (f.actor_id, f.tenant_id, f.school_id, 'print-operator', 'Synthetic print operator', 'unused', 'active');
    INSERT INTO public.academic_year (id, tenant_id, school_id, name, start_year, end_year, starts_at, ends_at)
    VALUES (f.year_id, f.tenant_id, f.school_id, 'Synthetic print year', 2026, 2027, '2026-09-01', '2027-08-31');
    INSERT INTO public.grade_cohort (id, tenant_id, school_id, education_stage, entry_year, expected_graduation_year, name)
    VALUES (f.cohort_id, f.tenant_id, f.school_id, 'junior', 2026, 2029, 'Synthetic print cohort');
    INSERT INTO public.grade (id, tenant_id, school_id, name, status, academic_year_id, grade_cohort_id)
    VALUES (f.grade_id, f.tenant_id, f.school_id, 'Synthetic print grade', 'active', f.year_id, f.cohort_id);
    INSERT INTO public.school_class (id, tenant_id, school_id, grade_id, name, code, status, academic_year_id, grade_cohort_id)
    VALUES (f.class_id, f.tenant_id, f.school_id, f.grade_id, 'Synthetic print class', f.class_id::text, 'active', f.year_id, f.cohort_id);
    INSERT INTO public.student (id, tenant_id, school_id, class_id, student_no, name, status)
    VALUES (f.student_id, f.tenant_id, f.school_id, f.class_id, f.student_id::text, 'Synthetic print student', 'active');
    INSERT INTO public.exam (id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
    VALUES (f.exam_id, f.tenant_id, f.school_id, 'Synthetic print exam', 'physics', 'quiz', 10, 'draft',
      'human_review_required', 'manual_after_confirmation', f.actor_id);
    INSERT INTO public.file_asset (id, tenant_id, school_id, exam_id, owner_type, owner_id, original_name, content_type,
      size_bytes, hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
    VALUES (f.asset_id, f.tenant_id, f.school_id, f.exam_id, 'exam', f.exam_id, 'synthetic-print.pdf', 'application/pdf',
      1, repeat('a', 64), 'print-ledger-tests', f.asset_id::text, 'private', f.actor_id);
    INSERT INTO public.exam_paper (id, tenant_id, exam_id, file_asset_id, version_no, status, uploaded_by)
    VALUES (f.paper_id, f.tenant_id, f.exam_id, f.asset_id, 1, 'draft', f.actor_id);
    INSERT INTO public.answer_sheet_template (id, tenant_id, exam_id, exam_paper_id, version_no, name, status, page_count,
      layout, content_hash, created_by, locked_by, locked_at)
    VALUES (f.template_id, f.tenant_id, f.exam_id, f.paper_id, 1, 'Synthetic print template', 'locked', 1, '{}',
      repeat('b', 64), f.actor_id, f.actor_id, now());
    INSERT INTO public.answer_sheet_print_batch (id, tenant_id, exam_id, template_id, template_content_hash, key_id,
      idempotency_key, request_hash, sheet_count, page_count, issued_by)
    VALUES (f.batch_id, f.tenant_id, f.exam_id, f.template_id, repeat('b', 64), 'synthetic-key', 'historical-issue',
      repeat('c', 64), 1, 1, f.actor_id);
    INSERT INTO public.answer_sheet_print_sheet (id, tenant_id, print_batch_id, exam_id, template_id,
      template_content_hash, student_id, ordinal)
    VALUES (f.sheet_id, f.tenant_id, f.batch_id, f.exam_id, f.template_id, repeat('b', 64), f.student_id, 1);
    INSERT INTO public.answer_sheet_print_page (id, tenant_id, print_sheet_id, page_no, nonce, barcode_value)
    VALUES (f.page_id, f.tenant_id, f.sheet_id, 1, gen_random_uuid(), 'synthetic-barcode');
    INSERT INTO public.agent_worker_task (id, tenant_id, task_type, queue_name, source_type, source_id, payload_schema_version,
      idempotency_key, created_by)
    VALUES (f.task_id, f.tenant_id, 'export', 'print-package', 'export_job', f.export_id, 'export-job-v1',
      'historical-export', f.actor_id);
    INSERT INTO public.export_job (id, tenant_id, actor_id, kind, exam_id, idempotency_key, authorization_hash, parameters, task_id)
    VALUES (f.export_id, f.tenant_id, f.actor_id, 'print_package', f.exam_id, 'historical-export', repeat('d', 64),
      jsonb_build_object('print_batch_id', f.batch_id), f.task_id);
  END LOOP;
END;
$$;

-- 保存完整升级前台账，证明策略切换不重写批次、序列或已签发条码。
CREATE TEMP TABLE print_ledger_history ON COMMIT PRESERVE ROWS AS
SELECT n, f.tenant_id, f.batch_id, f.sheet_id, f.page_id, f.export_id, f.task_id,
  to_jsonb(b) AS batch_payload, to_jsonb(s) AS sheet_payload, to_jsonb(p) AS page_payload,
  to_jsonb(j) AS export_payload
FROM pg_temp.print_ledger_fixture AS f
JOIN public.answer_sheet_print_batch AS b ON (b.tenant_id, b.id) = (f.tenant_id, f.batch_id)
JOIN public.answer_sheet_print_sheet AS s ON (s.tenant_id, s.id) = (f.tenant_id, f.sheet_id)
JOIN public.answer_sheet_print_page AS p ON (p.tenant_id, p.id) = (f.tenant_id, f.page_id)
JOIN public.export_job AS j ON (j.tenant_id, j.id) = (f.tenant_id, f.export_id);
