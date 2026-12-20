SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE processing_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id, gen_random_uuid() AS actor_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS submission_id, gen_random_uuid() AS asset_id,
  gen_random_uuid() AS page_id, gen_random_uuid() AS spare_page_id, gen_random_uuid() AS exception_id
FROM generate_series(1, 2) AS n;

INSERT INTO public.tenant(id, tenant_id, code, name, status)
SELECT tenant_id, tenant_id, tenant_id::text, 'Synthetic processing tenant', 'active' FROM pg_temp.processing_fixture;
INSERT INTO public.school(id, tenant_id, code, name, status)
SELECT school_id, tenant_id, school_id::text, 'Synthetic processing school', 'active' FROM pg_temp.processing_fixture;
INSERT INTO public.app_user(id, tenant_id, school_id, username, display_name, password_hash, status)
SELECT actor_id, tenant_id, school_id, 'processing-editor', 'Synthetic processing editor', 'unused', 'active'
FROM pg_temp.processing_fixture;
INSERT INTO public.exam(id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
SELECT exam_id, tenant_id, school_id, 'Synthetic processing exam', 'physics', 'quiz', 10, 'draft',
  'human_review_required', 'manual_after_confirmation', actor_id
FROM pg_temp.processing_fixture;
INSERT INTO public.submission(id, tenant_id, exam_id, candidate_no, source_type, status, collected_by)
SELECT submission_id, tenant_id, exam_id, n::text, 'pdf_upload', 'pages_uploaded', actor_id FROM pg_temp.processing_fixture;
INSERT INTO public.file_asset(id, tenant_id, exam_id, owner_type, owner_id, original_name, content_type, size_bytes,
  hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
SELECT asset_id, tenant_id, exam_id, 'exam', exam_id, 'source.png', 'image/png', 1,
  repeat('a', 64), 'projection-tests', asset_id::text, 'private', actor_id FROM pg_temp.processing_fixture;
INSERT INTO public.submission_page(id, tenant_id, submission_id, file_asset_id, page_no, status)
SELECT pages.page_id, f.tenant_id, f.submission_id, f.asset_id, pages.page_no, 'accepted'
FROM pg_temp.processing_fixture f
CROSS JOIN LATERAL (VALUES (f.page_id, 1), (f.spare_page_id, 2)) pages(page_id, page_no);

-- 保存来源仍有效的待办和人工结案，以发现误重建或覆盖历史状态的迁移。
INSERT INTO public.submission_page_processing_state(tenant_id, page_id, submission_id, exam_id, current_stage,
  blocking, issue_code, parser_quality_json)
SELECT tenant_id, page_id, submission_id, exam_id, 'PARSED', n=1, 'OCR_LOW_CONFIDENCE',
  jsonb_build_object('text_quality', 0.4 + n / 10.0)
FROM pg_temp.processing_fixture;
INSERT INTO public.operational_exception(id, tenant_id, exam_id, source_type, source_id, page_id, code, severity,
  blocking, status, assigned_to, details_json, resolved_at, resolution)
SELECT exception_id, tenant_id, exam_id, 'submission_page', page_id, page_id, 'OCR_LOW_CONFIDENCE', 'P1',
  n=1, CASE WHEN n=1 THEN 'open' ELSE 'resolved' END, CASE WHEN n=2 THEN actor_id END,
  jsonb_build_object('current_stage', 'PARSED'), CASE WHEN n=2 THEN now() END,
  CASE WHEN n=2 THEN 'operator_confirmed' END
FROM pg_temp.processing_fixture;

CREATE TEMP TABLE processing_history ON COMMIT PRESERVE ROWS AS
SELECT f.n, f.tenant_id, f.page_id, f.exception_id, to_jsonb(ps) AS page_fact, to_jsonb(e) AS exception_fact
FROM pg_temp.processing_fixture f
JOIN public.submission_page_processing_state ps ON ps.tenant_id=f.tenant_id AND ps.page_id=f.page_id
JOIN public.operational_exception e ON e.tenant_id=f.tenant_id AND e.id=f.exception_id;
