-- 替换现有触发器函数，保留触发器绑定、直接写入的领域事件和全部历史记录。
-- 迁移提交后默认继续生成事件；数据库级开关由部署方设置，只对新连接生效。
CREATE OR REPLACE FUNCTION enqueue_business_mutation_outbox()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
  before_data JSONB := CASE WHEN TG_OP = 'INSERT' THEN NULL ELSE to_jsonb(OLD) END;
  after_data JSONB := CASE WHEN TG_OP = 'DELETE' THEN NULL ELSE to_jsonb(NEW) END;
  row_data JSONB := COALESCE(after_data, before_data);
  safe_before JSONB;
  safe_after JSONB;
  row_id UUID;
  row_tenant_id UUID;
  actor_text TEXT;
  actor_uuid UUID;
  mutation_reason TEXT;
  request_id TEXT := NULLIF(current_setting('edugrade.request_id', true), '');
  strong_audit BOOLEAN := true;
BEGIN
  row_id := (row_data->>'id')::uuid;
  row_tenant_id := (row_data->>'tenant_id')::uuid;
  safe_before := before_data - ARRAY[
    'password_hash', 'token_hash', 'api_key', 'secret', 'secret_value',
    'access_token', 'refresh_token', 'original_content', 'answer_content'
  ];
  safe_after := after_data - ARRAY[
    'password_hash', 'token_hash', 'api_key', 'secret', 'secret_value',
    'access_token', 'refresh_token', 'original_content', 'answer_content'
  ];

  actor_text := COALESCE(
    NULLIF(row_data->>'published_by', ''),
    NULLIF(row_data->>'confirmed_by', ''),
    NULLIF(row_data->>'reviewed_by', ''),
    NULLIF(row_data->>'arbitrated_by', ''),
    NULLIF(row_data->>'approved_by', ''),
    NULLIF(row_data->>'reviewer_id', ''),
    NULLIF(row_data->>'generated_by', ''),
    NULLIF(row_data->>'created_by', ''),
    NULLIF(row_data->>'updated_by', ''),
    NULLIF(row_data->>'operator_id', '')
  );
  IF actor_text ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$' THEN
    actor_uuid := actor_text::uuid;
  END IF;
  mutation_reason := COALESCE(
    NULLIF(row_data->>'reason', ''),
    NULLIF(row_data->>'review_reason', ''),
    NULLIF(row_data->>'decision_reason', ''),
    'transactional database mutation'
  );

  -- 强审计沿用既有范围。登录时间、普通文件上传和提交处理的日常变更不进入审计链。
  IF TG_TABLE_NAME = 'submission' THEN
    strong_audit := false;
  ELSIF TG_TABLE_NAME = 'app_user' AND TG_OP = 'UPDATE' THEN
    strong_audit :=
      before_data->>'status' IS DISTINCT FROM after_data->>'status' OR
      before_data->>'password_hash' IS DISTINCT FROM after_data->>'password_hash' OR
      before_data->>'school_id' IS DISTINCT FROM after_data->>'school_id' OR
      before_data->>'deleted_at' IS DISTINCT FROM after_data->>'deleted_at';
  ELSIF TG_TABLE_NAME = 'file_asset' THEN
    strong_audit := TG_OP = 'DELETE' OR (
      TG_OP = 'UPDATE' AND (
        before_data->>'lifecycle_status' IS DISTINCT FROM after_data->>'lifecycle_status' AND
        after_data->>'lifecycle_status' IN ('pending_delete', 'delete_failed', 'deleted', 'missing_object', 'orphan_recovered')
      )
    ) OR (
      TG_OP = 'UPDATE' AND (
        before_data->>'legal_hold' IS DISTINCT FROM after_data->>'legal_hold' OR
        before_data->>'retention_until' IS DISTINCT FROM after_data->>'retention_until'
      )
    );
  ELSIF TG_TABLE_NAME = 'review_task' THEN
    strong_audit := TG_OP = 'UPDATE' AND
      before_data->>'status' IS DISTINCT FROM after_data->>'status' AND
      after_data->>'status' IN ('submitted', 'completed', 'returned');
  END IF;

  IF strong_audit THEN
    INSERT INTO audit_log (
      tenant_id, actor_id, action, target_type, target_id,
      before_value, after_value, reason, request_id
    ) VALUES (
      row_tenant_id, actor_uuid,
      'strong.' || TG_TABLE_NAME || '.' || lower(TG_OP),
      TG_TABLE_NAME, row_id, safe_before, safe_after, mutation_reason, request_id
    );
  END IF;

  -- 只有显式 off 才跳过事件及唤醒信号。上面的审计仍与业务写入同事务，失败时一起回滚。
  IF current_setting('edugrade.emit_mutation_outbox', true) IS DISTINCT FROM 'off' THEN
    INSERT INTO event_outbox (
      tenant_id, aggregate_type, aggregate_id, event_type, payload
    ) VALUES (
      row_tenant_id,
      TG_TABLE_NAME,
      row_id,
      TG_TABLE_NAME || '.' || lower(TG_OP),
      jsonb_strip_nulls(jsonb_build_object(
        'operation', lower(TG_OP),
        'status', row_data->>'status',
        'revision', row_data->>'revision',
        'request_correlation', request_id
      ))
    );
    PERFORM pg_notify('edugrade_outbox', row_tenant_id::text);
  END IF;
  RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END
$$;

CREATE OR REPLACE FUNCTION audit_exam_management_archive_command()
RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE facts JSONB;
BEGIN
  facts := jsonb_build_object('command_id',NEW.command_id,'kind',NEW.kind,
    'revision',NEW.result_json->'revision','archived_at',NEW.result_json->'archived_at',
    'subject_ids',(SELECT jsonb_agg(item->'id') FROM jsonb_array_elements(NEW.result_json->'exams') item));
  INSERT INTO audit_log(tenant_id,actor_id,action,target_type,target_id,after_value,reason)
  VALUES(NEW.tenant_id,NEW.actor_id,'exam.management.' || NEW.action,
    CASE WHEN NEW.kind='session' THEN 'exam_session' ELSE 'exam' END,NEW.target_id,
    facts,NEW.result_json->>'archive_reason');
  -- 归档回执和审计必须一起提交，即使部署停用事件副本。
  IF current_setting('edugrade.emit_mutation_outbox', true) IS DISTINCT FROM 'off' THEN
    INSERT INTO event_outbox(tenant_id,aggregate_type,aggregate_id,event_type,payload)
    VALUES(NEW.tenant_id,'exam_management',NEW.target_id,'exam.management.' || NEW.action,facts);
  END IF;
  RETURN NEW;
END $$;

COMMENT ON FUNCTION enqueue_business_mutation_outbox() IS
'保留既有强审计范围。部署显式设置 edugrade.emit_mutation_outbox=off 时，跳过通用事件与唤醒信号。';

COMMENT ON FUNCTION audit_exam_management_archive_command() IS
'审计与归档回执同事务。部署显式设置 edugrade.emit_mutation_outbox=off 时，跳过归档事件。';
