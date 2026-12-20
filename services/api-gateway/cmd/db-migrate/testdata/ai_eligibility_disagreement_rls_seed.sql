CREATE TEMP TABLE ai_governance_fixture ON COMMIT PRESERVE ROWS AS
SELECT n, tenant_id, actor_id, exam_id, question_id, submission_id, segment_id,
  gen_random_uuid() AS policy_id, gen_random_uuid() AS decision_id, gen_random_uuid() AS disagreement_id,
  gen_random_uuid() AS ai_grade_id, gen_random_uuid() AS human_grade_id, gen_random_uuid() AS review_task_id
FROM pg_temp.release_evidence_fixture;

INSERT INTO public.ai_eligibility_policy (id, tenant_id, subject_code, education_stage, archetype_code, risk_tier,
  min_ocr_quality, min_parser_quality, min_eval_n, max_severe_error_rate, allowed_modes_json, version, status)
SELECT policy_id, tenant_id, 'physics', 'senior', 'exact_text', 'R2', 0.8, 0.8, 10, 0.01, '["AI_ASSIST"]', 1, 'active'
FROM pg_temp.ai_governance_fixture;

INSERT INTO public.ai_eligibility_decision (id, tenant_id, run_item_id, policy_id, policy_version,
  input_snapshot_json, decision, reasons_json, output_constraint_json)
SELECT decision_id, tenant_id, 'shared-historical-run-item', policy_id, 1, '{"subject_code":"physics"}', 'HUMAN_PRIMARY',
  '[{"code":"rubric_incomplete"}]', '{"allow_model_final_score":false}'
FROM pg_temp.ai_governance_fixture;

INSERT INTO public.ai_grade (id, tenant_id, answer_segment_id, question_id, question_no, question_type, answer_version,
  grader_type, rule_version, suggested_score, max_score, confidence, needs_human_review, created_by)
SELECT ai_grade_id, tenant_id, segment_id, question_id, 'Q1', 'calculation', 'fixture-answer', 'llm_subjective',
  'fixture-rule', 8, 10, 0.9, true, actor_id FROM pg_temp.ai_governance_fixture;

INSERT INTO public.review_task (id, tenant_id, exam_id, question_id, question_no, answer_segment_id, submission_id,
  anonymous_code, source, status, created_by)
SELECT review_task_id, tenant_id, exam_id, question_id, 'Q1', segment_id, submission_id, 'SYNTHETIC',
  'subjective_default_review', 'submitted', actor_id FROM pg_temp.ai_governance_fixture;

INSERT INTO public.human_grade (id, tenant_id, review_task_id, answer_segment_id, reviewer_id, score, max_score,
  grade_round, ai_grade_id)
SELECT human_grade_id, tenant_id, review_task_id, segment_id, actor_id, 2, 10, 'single', ai_grade_id
FROM pg_temp.ai_governance_fixture;

INSERT INTO public.ai_human_disagreement (id, tenant_id, exam_id, question_id, submission_id, answer_segment_id,
  ai_candidate_id, human_grade_id, ai_candidate_score, human_score, max_score, delta, absolute_delta,
  difference_type, severity, risk_tier)
SELECT disagreement_id, tenant_id, exam_id, question_id, submission_id, segment_id, ai_grade_id, human_grade_id,
  8, 2, 10, 6, 6, 'score', 'severe', 'R2' FROM pg_temp.ai_governance_fixture;

CREATE TEMP TABLE ai_governance_history ON COMMIT PRESERVE ROWS AS
SELECT 'ai_eligibility_policy'::text AS table_name, p.id, p.tenant_id, to_jsonb(p) AS payload
FROM public.ai_eligibility_policy p JOIN pg_temp.ai_governance_fixture f ON f.policy_id=p.id
UNION ALL
SELECT 'ai_eligibility_decision', d.id, d.tenant_id, to_jsonb(d)
FROM public.ai_eligibility_decision d JOIN pg_temp.ai_governance_fixture f ON f.decision_id=d.id
UNION ALL
SELECT 'ai_human_disagreement', d.id, d.tenant_id, to_jsonb(d)
FROM public.ai_human_disagreement d JOIN pg_temp.ai_governance_fixture f ON f.disagreement_id=d.id;
