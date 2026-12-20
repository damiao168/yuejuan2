-- 验收 Worker、AI 建议与审计已落库，同时确认未生成最终成绩；仅查询隔离夹具的固定租户与 ID。
CREATE TEMP TABLE story060_expected (migration_count INT NOT NULL);
INSERT INTO story060_expected VALUES (:'expected_migration_count'::INT);

DO $$
DECLARE
  expected_migration_count INT;
  migration_count INT;
  batch_count INT;
  worker_task_count INT;
  worker_attempt_count INT;
  grade_count INT;
  audit_count INT;
  final_count INT;
BEGIN
  SELECT expected.migration_count INTO expected_migration_count FROM story060_expected expected;
  SELECT count(*) INTO migration_count FROM schema_migration;
  IF migration_count <> expected_migration_count THEN
    RAISE EXCEPTION 'expected % migrations, found %', expected_migration_count, migration_count;
  END IF;

  IF EXISTS (SELECT 1 FROM app_user WHERE tenant_id = '00000000-0000-0000-0000-000000000001'
      AND username = 'story060_subjective_worker') THEN
    RAISE EXCEPTION 'the native executor should not require a subjective worker account';
  END IF;

  SELECT count(*) INTO batch_count
  FROM subjective_grading_batch
  WHERE tenant_id = '00000000-0000-0000-0000-000000000001'
    AND idempotency_key = 'story060-real-worker-batch'
    AND status = 'completed'
    AND total_count = 1
    AND succeeded_count = 1
    AND failed_count = 0;
  IF batch_count <> 1 THEN
    RAISE EXCEPTION 'expected one completed subjective batch, found %', batch_count;
  END IF;

  SELECT count(*) INTO worker_task_count
  FROM agent_worker_task
  WHERE tenant_id = '00000000-0000-0000-0000-000000000001'
    AND queue_name = 'subjective-grading'
    AND source_type = 'subjective_grading_run'
    AND status = 'succeeded';
  IF worker_task_count <> 1 THEN
    RAISE EXCEPTION 'expected one succeeded subjective worker task, found %', worker_task_count;
  END IF;

  -- 用已提交的尝试记录核对实际消费者，防止旧 Worker 处理的任务被当作新队列验收。
  SELECT count(*) INTO worker_attempt_count
  FROM agent_worker_task task
  JOIN agent_worker_task_attempt attempt ON attempt.tenant_id = task.tenant_id AND attempt.task_id = task.id
  WHERE task.tenant_id = '00000000-0000-0000-0000-000000000001'
    AND task.queue_name = 'subjective-grading'
    AND task.status = 'succeeded'
    AND attempt.status = 'succeeded'
    AND attempt.worker_service = 'subjective-grading-worker'
    AND attempt.worker_instance_id LIKE 'go-subjective-%';
  IF worker_attempt_count <> 1 THEN
    RAISE EXCEPTION 'expected one completed Go subjective attempt, found %', worker_attempt_count;
  END IF;

  SELECT count(*) INTO grade_count
  FROM ai_grade
  WHERE tenant_id = '00000000-0000-0000-0000-000000000001'
    AND answer_segment_id = '00000000-0000-0000-0000-000000000614'
    AND status = 'succeeded'
    AND grader_type = 'llm_subjective'
    AND mock = false
    AND needs_human_review = true
    AND confidence = 0
    AND answer_version = '00000000-0000-0000-0000-000000000615'
    AND model_version = 'e2e-api-model-v1'
    AND prompt_version = 'subjective-governed-cn-subject-routing-v6'
    AND rubric_version = 'rubric-v3'
    AND delivery_mode = 'teacher_suggestion'
    AND capability_profile = 'local-pilot-v1'
    AND adapter_name = 'openai_compatible'
    AND adapter_attempts BETWEEN 1 AND 2
    AND adapter_latency_ms >= 0;
  IF grade_count <> 1 THEN
    RAISE EXCEPTION 'expected one governed AI suggestion, found %', grade_count;
  END IF;

  SELECT count(*) INTO audit_count
  FROM audit_log
  WHERE tenant_id = '00000000-0000-0000-0000-000000000001'
    AND action = 'subjective.worker_completed'
    AND target_type = 'subjective_grading_run';
  IF audit_count <> 1 THEN
    RAISE EXCEPTION 'expected one worker completion audit event, found %', audit_count;
  END IF;

  SELECT count(*) INTO final_count
  FROM final_grade
  WHERE tenant_id = '00000000-0000-0000-0000-000000000001'
    AND answer_segment_id = '00000000-0000-0000-0000-000000000614';
  IF final_count <> 0 THEN
    RAISE EXCEPTION 'grading agent must not create final grades';
  END IF;
END $$;

SELECT 'STORY-060 PostgreSQL governance verification passed' AS result;
