SET LOCAL search_path = public, pg_temp;
CREATE ROLE phase022_release_rls_probe NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_release_rls_probe;
GRANT SELECT ON pg_temp.exam_question_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_release_rls_probe;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  own pg_temp.exam_question_history%ROWTYPE;
  other pg_temp.exam_question_history%ROWTYPE;
  history pg_temp.exam_question_history%ROWTYPE;
  scope text;
  actual_exam jsonb;
  actual_question jsonb;
  damaged_key text;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_release_rls_probe'
    OR NOT row_security_active('public.exam') OR NOT row_security_active('public.question')
    OR (SELECT count(*) FROM pg_class WHERE oid IN ('public.exam'::regclass,'public.question'::regclass)
        AND relforcerowsecurity) <> 2 THEN
    RAISE EXCEPTION 'Exam and question policies must run together under a restricted role';
  END IF;
  SELECT * INTO STRICT own FROM pg_temp.exam_question_history WHERE n=1;
  SELECT * INTO STRICT other FROM pg_temp.exam_question_history WHERE n=2;

  -- 只给主键，不能让测试自带的租户过滤掩盖策略缺失。复用连接后必须清除上次作用域。
  FOREACH scope IN ARRAY ARRAY['',own.tenant_id::text,other.tenant_id::text,'maintenance','','invalid'] LOOP
    PERFORM set_config('edugrade.tenant_id',scope,true);
    FOR history IN SELECT * FROM pg_temp.exam_question_history LOOP
      SELECT to_jsonb(e) INTO actual_exam FROM public.exam e WHERE id=history.exam_id;
      SELECT to_jsonb(q) INTO actual_question FROM public.question q WHERE id=history.question_id;
      IF scope IN (history.tenant_id::text, 'maintenance') THEN
        IF actual_exam IS DISTINCT FROM history.original_exam OR actual_question IS DISTINCT FROM history.original_question THEN
          RAISE EXCEPTION 'Upgrade or scope switch changed historical exam or question';
        END IF;
      ELSE
        IF actual_exam IS NOT NULL OR actual_question IS NOT NULL THEN
          RAISE EXCEPTION 'Exam or question visible outside its tenant';
        END IF;
        UPDATE public.exam SET name='unexpected' WHERE id=history.exam_id;
        IF FOUND THEN RAISE EXCEPTION 'Exam update escaped scope'; END IF;
        UPDATE public.question SET stem='unexpected' WHERE id=history.question_id;
        IF FOUND THEN RAISE EXCEPTION 'Question update escaped scope'; END IF;
        DELETE FROM public.question WHERE id=history.question_id;
        IF FOUND THEN RAISE EXCEPTION 'Question delete escaped scope'; END IF;
        DELETE FROM public.exam WHERE id=history.exam_id;
        IF FOUND THEN RAISE EXCEPTION 'Exam delete escaped scope'; END IF;
      END IF;
    END LOOP;
  END LOOP;

  PERFORM set_config('edugrade.tenant_id',own.tenant_id::text,true);
  BEGIN
    INSERT INTO public.exam SELECT (jsonb_populate_record(NULL::public.exam,
        other.original_exam || jsonb_build_object('id',gen_random_uuid()))).*;
    RAISE EXCEPTION 'Foreign exam insert accepted';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    INSERT INTO public.question SELECT (jsonb_populate_record(NULL::public.question,
        other.original_question || jsonb_build_object('id',gen_random_uuid(),'question_no','foreign'))).*;
    RAISE EXCEPTION 'Foreign question insert accepted';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    UPDATE public.exam SET tenant_id=other.tenant_id WHERE id=own.exam_id;
    RAISE EXCEPTION 'Exam tenant reassignment accepted';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;
  BEGIN
    UPDATE public.question SET tenant_id=other.tenant_id WHERE id=own.question_id;
    RAISE EXCEPTION 'Question tenant reassignment accepted';
  EXCEPTION WHEN insufficient_privilege THEN NULL;
  END;

  -- 本校试改本身允许写入，但组合外键仍须拒绝外校的真实题目或考试。
  BEGIN
    UPDATE public.scoring_ai_trial SET question_id=other.question_id WHERE id=own.trial_id;
    RAISE EXCEPTION 'Foreign trial question accepted';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS damaged_key=CONSTRAINT_NAME;
    IF damaged_key IS DISTINCT FROM 'scoring_ai_trial_tenant_question_fkey' THEN RAISE; END IF;
  END;
  BEGIN
    UPDATE public.scoring_ai_trial SET exam_id=other.exam_id WHERE id=own.trial_id;
    RAISE EXCEPTION 'Foreign trial exam accepted';
  EXCEPTION WHEN foreign_key_violation THEN
    GET STACKED DIAGNOSTICS damaged_key=CONSTRAINT_NAME;
    IF damaged_key IS DISTINCT FROM 'scoring_ai_trial_tenant_exam_fkey' THEN RAISE; END IF;
  END;
  UPDATE public.exam SET name='Allowed edit' WHERE id=own.exam_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Scoped exam update denied'; END IF;
  UPDATE public.question SET stem='Allowed edit' WHERE id=own.question_id;
  IF NOT FOUND THEN RAISE EXCEPTION 'Scoped question update denied'; END IF;
  IF NOT EXISTS (SELECT FROM public.exam e JOIN public.question q ON q.exam_id=e.id
                 WHERE e.id=own.exam_id AND q.id=own.question_id AND e.name='Allowed edit' AND q.stem='Allowed edit') THEN
    RAISE EXCEPTION 'Scoped join did not return the edited draft';
  END IF;
END $$;
