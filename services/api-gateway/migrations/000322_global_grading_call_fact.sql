-- 全局文本评分使用部署凭据，没有学校配置 ID。只接纳由网关明确标记的外部建议调用。
-- 图像评分仍须提供受管连接及模型名。旧记录和调用用量不改写。
ALTER TABLE model_call_fact DROP CONSTRAINT chk_model_call_fact_identity;
ALTER TABLE model_call_fact ADD CONSTRAINT chk_model_call_fact_identity CHECK (
  provider_key ~ '^[a-z0-9][a-z0-9._-]{0,127}$'
  AND adapter_type ~ '^[a-z0-9][a-z0-9._-]{0,127}$'
  AND (
    (managed_model_api_config_id IS NOT NULL AND btrim(model_name) <> '')
    OR (managed_model_api_config_id IS NULL
      AND deployment_key ~ '^[a-z0-9][a-z0-9._-]{0,127}$'
      AND (adapter_type !~* 'openai[-_ ]?compatible'
        OR (adapter_type = 'openai_compatible' AND route_mode = 'cloud_suggestion'
          AND route_reason = 'configured grading-agent API'
          AND deployment_region <> 'managed' AND model_name = ''
          AND answer_segment_id IS NOT NULL AND question_id IS NOT NULL)))
  )
  AND btrim(model_version) <> ''
  AND btrim(prompt_version) <> ''
  AND btrim(rubric_version) <> ''
  AND btrim(capability_profile) <> ''
  AND btrim(deployment_region) <> ''
);
