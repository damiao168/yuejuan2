-- 两张评分评估派生表共享此触发器。草稿重算先清理旧派生记录，再在同一事务内写入并完成运行。
-- BEFORE DELETE 需要返回 OLD 才会删除。原有父运行状态校验继续拒绝对非草稿派生记录的删除。
CREATE OR REPLACE FUNCTION enforce_grading_evaluation_computed_write()
RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE run_status TEXT;
BEGIN
  IF TG_OP = 'DELETE' THEN
    SELECT status INTO run_status FROM grading_evaluation_run WHERE tenant_id = OLD.tenant_id AND id = OLD.run_id;
  ELSE
    SELECT status INTO run_status FROM grading_evaluation_run WHERE tenant_id = NEW.tenant_id AND id = NEW.run_id;
  END IF;
  IF NOT FOUND OR run_status <> 'draft' THEN
    RAISE EXCEPTION 'derived metrics may only be written while completing a draft run' USING ERRCODE = '23514';
  END IF;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END;
$$;
