-- 学校助手按功能单独归集用量，避免与普通管理端对话混算。旧事件和日用量无需回填。
-- 迁移器在同一事务内替换约束并校验存量行，执行期间会锁定模型用量账本。
ALTER TABLE model_usage_event
  DROP CONSTRAINT model_usage_event_feature_check,
  ADD CONSTRAINT model_usage_event_feature_check CHECK (
    feature IN ('paper_import','school_ai_chat','school_ai_assistant','subjective_grading','model_probe','model_evaluation','other')
  );
