-- 只跳过产品活动白名单之外的投影调用；审计正文、同步摘要链和学校归属投影仍按原触发器执行。
-- 白名单与 project_key_activity 的内部校验一致，后者继续保护手动调用与历史回填。
DROP TRIGGER trg_audit_log_project_key_activity ON audit_log;
CREATE TRIGGER trg_audit_log_project_key_activity
AFTER INSERT ON audit_log
FOR EACH ROW
WHEN (NEW.action IN (
    'exam.created',
    'exam.readiness_confirmed',
    'exam.collection_started',
    'submission.pages_processing_started',
    'capture.student_match_confirmed',
    'capture.student_marked_unknown',
    'capture.submissions_merged',
    'capture.submission_split',
    'review.tasks_batch_assigned',
    'review.task_returned',
    'score.confirmed',
    'score.finalized',
    'score.published'
))
EXECUTE FUNCTION project_key_activity_trigger();
