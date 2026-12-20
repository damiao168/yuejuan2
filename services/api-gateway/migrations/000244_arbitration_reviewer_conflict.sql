-- 仲裁任务保存创建时的回避规则。未允许原阅卷人参与时，任务可以未分配，或分给两位原阅卷人以外的人员。
-- 在同一事务内锁表、检查存量并安装约束，避免检查后有新的冲突记录写入。存量冲突由业务人员核实，迁移不改写记录。
DO $$
DECLARE
  previous_scope TEXT := current_setting('edugrade.tenant_id', true);
BEGIN
  LOCK TABLE arbitration_task IN ACCESS EXCLUSIVE MODE;
  PERFORM set_config('edugrade.tenant_id', 'maintenance', true);

  IF EXISTS (
    SELECT 1 FROM arbitration_task
    WHERE NOT allow_same_arbitrator AND assigned_to IN (first_reviewer_id, second_reviewer_id)
  ) THEN
    RAISE EXCEPTION 'existing arbitration tasks violate reviewer recusal'
      USING ERRCODE = '23514', CONSTRAINT = 'ck_arbitration_reviewer_conflict';
  END IF;

  ALTER TABLE arbitration_task ADD CONSTRAINT ck_arbitration_reviewer_conflict CHECK (
    allow_same_arbitrator OR assigned_to IS NULL OR (assigned_to <> first_reviewer_id AND assigned_to <> second_reviewer_id)
  );

  PERFORM set_config('edugrade.tenant_id', COALESCE(previous_scope, ''), true);
END $$;
