-- 同一考试的任务列表按优先级从高到低、创建时间和编号从小到大续页。
-- 既有受派人和答题区索引无法定位整场考试。软删除的任务不参与列表和汇总。
CREATE INDEX idx_review_task_exam_queue
  ON review_task (tenant_id, exam_id, priority DESC, created_at, id)
  WHERE deleted_at IS NULL;
