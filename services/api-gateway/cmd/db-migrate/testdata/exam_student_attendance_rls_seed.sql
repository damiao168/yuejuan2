SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE attendance_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id, gen_random_uuid() AS actor_id,
  gen_random_uuid() AS year_id, gen_random_uuid() AS cohort_id, gen_random_uuid() AS grade_id,
  gen_random_uuid() AS class_id, gen_random_uuid() AS exam_id, gen_random_uuid() AS student_id,
  gen_random_uuid() AS spare_student_id
FROM generate_series(1, 2) AS n;

INSERT INTO public.tenant(id, tenant_id, code, name, status)
SELECT tenant_id, tenant_id, tenant_id::text, 'Synthetic attendance tenant', 'active' FROM pg_temp.attendance_fixture;
INSERT INTO public.school(id, tenant_id, code, name, status)
SELECT school_id, tenant_id, school_id::text, 'Synthetic attendance school', 'active' FROM pg_temp.attendance_fixture;
INSERT INTO public.app_user(id, tenant_id, school_id, username, display_name, password_hash, status)
SELECT actor_id, tenant_id, school_id, 'attendance-editor', 'Synthetic attendance editor', 'unused', 'active'
FROM pg_temp.attendance_fixture;
INSERT INTO public.academic_year(id, tenant_id, school_id, name, start_year, end_year, starts_at, ends_at)
SELECT year_id, tenant_id, school_id, 'Synthetic year', 2026, 2027, DATE '2026-09-01', DATE '2027-08-31' FROM pg_temp.attendance_fixture;
INSERT INTO public.grade_cohort(id, tenant_id, school_id, education_stage, entry_year, expected_graduation_year, name)
SELECT cohort_id, tenant_id, school_id, 'junior', 2026, 2029, 'Synthetic cohort' FROM pg_temp.attendance_fixture;
INSERT INTO public.grade(id, tenant_id, school_id, name, status, academic_year_id, grade_cohort_id)
SELECT grade_id, tenant_id, school_id, 'Synthetic grade', 'active', year_id, cohort_id FROM pg_temp.attendance_fixture;
INSERT INTO public.school_class(id, tenant_id, school_id, grade_id, name, code, status, academic_year_id, grade_cohort_id)
SELECT class_id, tenant_id, school_id, grade_id, 'Synthetic class', 'attendance', 'active', year_id, cohort_id
FROM pg_temp.attendance_fixture;
INSERT INTO public.student(id, tenant_id, school_id, class_id, student_no, name, status)
SELECT student.id, f.tenant_id, f.school_id, f.class_id, student.id::text, 'Synthetic student', 'inactive'
FROM pg_temp.attendance_fixture f CROSS JOIN LATERAL (VALUES (f.student_id), (f.spare_student_id)) student(id);
INSERT INTO public.exam(id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
SELECT exam_id, tenant_id, school_id, 'Synthetic attendance exam', 'physics', 'quiz', 10, 'draft',
  'human_review_required', 'manual_after_confirmation', actor_id
FROM pg_temp.attendance_fixture;

-- 在升级前固定活动和软删除的历史行；两种状态都应保留为有效引用。
INSERT INTO public.exam_student_attendance(tenant_id, exam_id, student_id, status, reason, marked_by, deleted_at)
SELECT tenant_id, exam_id, student_id, 'absent', 'Historical attendance ' || n, actor_id,
  CASE WHEN n=2 THEN now() END
FROM pg_temp.attendance_fixture;

CREATE TEMP TABLE attendance_history ON COMMIT PRESERVE ROWS AS
SELECT a.id, a.tenant_id, to_jsonb(a) AS payload
FROM pg_temp.attendance_fixture f JOIN public.exam_student_attendance a
  ON a.tenant_id=f.tenant_id AND a.exam_id=f.exam_id;
