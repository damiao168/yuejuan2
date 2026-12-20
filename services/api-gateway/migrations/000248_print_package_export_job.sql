-- 打印包沿用私有导出作业和产物过期表。PDF 页数写入复用的 row_count，API 另用 page_count。
-- 保留历史审计与报表行及对象键。新增类型必须绑定考试，已生成 PDF 必须至少有一页。
ALTER TABLE export_job
  DROP CONSTRAINT export_job_check,
  ADD CONSTRAINT export_job_kind_exam_check CHECK (
    (kind = 'audit' AND exam_id IS NULL) OR
    (kind IN ('exam_report','print_package') AND exam_id IS NOT NULL)
  ),
  ADD CONSTRAINT export_job_print_page_count_check CHECK (kind <> 'print_package' OR row_count IS NULL OR row_count > 0);
