-- 正式成绩工作簿复用私有导出作业、所有者隔离和产物过期流程。
-- 只扩展考试绑定约束，存量审计、报表和打印包作业保留原有类型和产物键。
ALTER TABLE export_job
  DROP CONSTRAINT export_job_kind_exam_check,
  ADD CONSTRAINT export_job_kind_exam_check CHECK (
    (kind = 'audit' AND exam_id IS NULL) OR
    (kind IN ('exam_report','print_package','formal_score_workbook') AND exam_id IS NOT NULL)
  );
