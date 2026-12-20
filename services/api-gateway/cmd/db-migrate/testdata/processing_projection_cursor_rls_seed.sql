SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE processing_cursor_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id, gen_random_uuid() AS actor_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS spare_exam_id
FROM generate_series(1, 2) AS n;

INSERT INTO public.tenant(id, tenant_id, code, name, status)
SELECT tenant_id, tenant_id, tenant_id::text, 'Synthetic projection tenant', 'active' FROM pg_temp.processing_cursor_fixture;
INSERT INTO public.school(id, tenant_id, code, name, status)
SELECT school_id, tenant_id, school_id::text, 'Synthetic projection school', 'active' FROM pg_temp.processing_cursor_fixture;
INSERT INTO public.app_user(id, tenant_id, school_id, username, display_name, password_hash, status)
SELECT actor_id, tenant_id, school_id, 'projection-editor', 'Synthetic projection editor', 'unused', 'active'
FROM pg_temp.processing_cursor_fixture;
INSERT INTO public.exam(id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
SELECT exams.id, f.tenant_id, f.school_id, 'Synthetic projection exam', 'physics', 'quiz', 10, 'draft',
  'human_review_required', 'manual_after_confirmation', f.actor_id
FROM pg_temp.processing_cursor_fixture f
CROSS JOIN LATERAL (VALUES (f.exam_id), (f.spare_exam_id)) AS exams(id);

-- 租约中的游标和等待重试的游标都保留完整快照。空考试为越权写入提供有效外键。
INSERT INTO public.processing_projection_cursor(tenant_id, exam_id, requested_version, projected_version, requested_at,
  projected_at, available_at, lease_owner, lease_expires_at, attempt_count, last_error)
SELECT tenant_id, exam_id, 8+n, n+2, '2026-01-02 00:00:00+00', '2026-01-01 00:00:00+00',
  '2026-01-02 00:01:00+00', CASE WHEN n=1 THEN 'historical-projector:lease' END,
  CASE WHEN n=1 THEN '2099-01-01 00:00:00+00'::timestamptz END, n,
  CASE WHEN n=2 THEN 'synthetic retry error' END
FROM pg_temp.processing_cursor_fixture;

CREATE TEMP TABLE processing_cursor_history ON COMMIT PRESERVE ROWS AS
SELECT f.tenant_id, f.exam_id, to_jsonb(c) AS payload
FROM pg_temp.processing_cursor_fixture f
JOIN public.processing_projection_cursor c ON c.tenant_id=f.tenant_id AND c.exam_id=f.exam_id;
