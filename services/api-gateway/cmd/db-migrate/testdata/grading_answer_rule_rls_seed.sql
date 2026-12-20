SET LOCAL search_path = public, pg_temp;
SET LOCAL edugrade.tenant_id = 'maintenance';

CREATE TEMP TABLE grading_answer_rule_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, gen_random_uuid() AS tenant_id, gen_random_uuid() AS school_id, gen_random_uuid() AS actor_id,
  gen_random_uuid() AS exam_id, gen_random_uuid() AS question_id, gen_random_uuid() AS submission_id,
  gen_random_uuid() AS asset_id, gen_random_uuid() AS page_id, gen_random_uuid() AS segment_id,
  gen_random_uuid() AS answer_id, gen_random_uuid() AS rule_id
FROM generate_series(1, 2) AS n;

INSERT INTO public.tenant(id, tenant_id, code, name, status)
SELECT tenant_id, tenant_id, tenant_id::text, 'Synthetic grading tenant', 'active' FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.school(id, tenant_id, code, name, status)
SELECT school_id, tenant_id, school_id::text, 'Synthetic grading school', 'active' FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.app_user(id, tenant_id, school_id, username, display_name, password_hash, status)
SELECT actor_id, tenant_id, school_id, 'grading-editor', 'Synthetic grading editor', 'unused', 'active'
FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.exam(id, tenant_id, school_id, name, subject, exam_type, total_score, status, grading_mode, publish_policy, created_by)
SELECT exam_id, tenant_id, school_id, 'Synthetic grading exam', 'physics', 'quiz', 1, 'draft',
  'auto_objective_only', 'manual_after_confirmation', actor_id
FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.question(id, tenant_id, exam_id, question_no, question_type, score, sort_order, status)
SELECT question_id, tenant_id, exam_id, 'Q1', 'multiple_choice', 1, 1, 'active' FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.submission(id, tenant_id, exam_id, candidate_no, source_type, status, collected_by)
SELECT submission_id, tenant_id, exam_id, n::text, 'pdf_upload', 'pages_uploaded', actor_id
FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.file_asset(id, tenant_id, exam_id, owner_type, owner_id, original_name, content_type, size_bytes,
  hash_sha256, storage_bucket, storage_key, visibility, uploaded_by)
SELECT asset_id, tenant_id, exam_id, 'exam', exam_id, 'source.png', 'image/png', 1,
  repeat('a', 64), 'grading-tests', asset_id::text, 'private', actor_id FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.submission_page(id, tenant_id, submission_id, file_asset_id, page_no, status)
SELECT page_id, tenant_id, submission_id, asset_id, 1, 'accepted' FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.answer_segment(id, tenant_id, submission_id, submission_page_id, question_id, question_no, bbox, source, status)
SELECT segment_id, tenant_id, submission_id, page_id, question_id, 'Q1', '{}', 'manual', 'accepted'
FROM pg_temp.grading_answer_rule_fixture;

-- 保留有效和已软删除的答案以及已发布和草稿规则，升级后按整行核对版本、来源和归属。
INSERT INTO public.answer_segment_answer(id, tenant_id, answer_segment_id, answer_text, answer_payload, source, confidence, recorded_by, deleted_at)
SELECT answer_id, tenant_id, segment_id, CASE WHEN n=1 THEN 'A' ELSE 'C' END,
  jsonb_build_object('answers', jsonb_build_array(CASE WHEN n=1 THEN 'A' ELSE 'C' END)),
  CASE WHEN n=1 THEN 'manual_entry' ELSE 'ocr_text' END,
  CASE WHEN n=2 THEN 0.91 END, actor_id, CASE WHEN n=2 THEN now() END
FROM pg_temp.grading_answer_rule_fixture;
INSERT INTO public.scoring_rule(id, tenant_id, exam_id, question_id, version, rule_type, config, status, revision,
  content_hash, created_by, published_by, published_at)
SELECT rule_id, tenant_id, exam_id, question_id, 1, 'multiple_choice',
  '{"allow_partial":true,"score_per_correct_option":0.5}', CASE WHEN n=1 THEN 'published' ELSE 'draft' END,
  n+1, repeat('b', 64), actor_id, CASE WHEN n=1 THEN actor_id END, CASE WHEN n=1 THEN now() END
FROM pg_temp.grading_answer_rule_fixture;

CREATE TEMP TABLE grading_answer_rule_history ON COMMIT PRESERVE ROWS AS
SELECT 'answer_segment_answer'::text AS table_name, a.id, a.tenant_id, to_jsonb(a) AS payload
FROM pg_temp.grading_answer_rule_fixture f JOIN public.answer_segment_answer a ON a.id=f.answer_id
UNION ALL
SELECT 'scoring_rule', r.id, r.tenant_id, to_jsonb(r)
FROM pg_temp.grading_answer_rule_fixture f JOIN public.scoring_rule r ON r.id=f.rule_id;
