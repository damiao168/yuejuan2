-- 现有终评沿用原时间和 UUID 顺序。统一赋 0 避免更新历史评分并触发审计或归档限制。
-- 新终评由数据库按序列分配顺序给号。事务回滚会留下空号，序号不表示提交时间。
ALTER TABLE final_grade ADD COLUMN grade_sequence BIGINT NOT NULL DEFAULT 0;
ALTER TABLE final_grade ALTER COLUMN grade_sequence DROP DEFAULT;
ALTER TABLE final_grade ALTER COLUMN grade_sequence ADD GENERATED ALWAYS AS IDENTITY;

-- 取每个答题区当前终评时排除软删除，最新终评失效后可取前一条记录。
CREATE INDEX idx_final_grade_live_sequence
  ON final_grade (tenant_id, answer_segment_id, grade_sequence DESC, created_at DESC, id DESC)
  WHERE deleted_at IS NULL;
