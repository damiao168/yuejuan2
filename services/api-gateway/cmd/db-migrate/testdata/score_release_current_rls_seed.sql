CREATE TEMP TABLE release_current_history ON COMMIT PRESERVE ROWS AS
SELECT p.tenant_id, p.exam_id, to_jsonb(p) AS payload
FROM public.score_release_current p JOIN pg_temp.release_evidence_fixture f ON f.exam_id=p.exam_id;

CREATE TEMP TABLE student_published_history ON COMMIT PRESERVE ROWS AS
SELECT v.tenant_id, v.exam_id, to_jsonb(v) AS payload
FROM public.student_published_exam v JOIN pg_temp.release_evidence_fixture f ON f.exam_id=v.exam_id;
