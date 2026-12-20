SET LOCAL search_path = public, pg_temp;
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE target text;
BEGIN
  IF (SELECT count(*) FROM pg_temp.seed_quality_history) <> 10 THEN
    RAISE EXCEPTION 'Expected five historical Seed rows per tenant';
  END IF;
  FOR target IN SELECT DISTINCT table_name FROM pg_temp.seed_quality_history LOOP
    IF NOT EXISTS (
      SELECT FROM pg_class t JOIN pg_policy p ON p.polrelid=t.oid
      WHERE t.oid=to_regclass(format('public.%I', target))
        AND t.relrowsecurity AND t.relforcerowsecurity AND p.polcmd='*'
        AND p.polname='edugrade_tenant_isolation'
        AND pg_get_expr(p.polqual, p.polrelid) LIKE '%edugrade_tenant_matches(tenant_id)%'
        AND pg_get_expr(p.polwithcheck, p.polrelid) LIKE '%edugrade_tenant_matches(tenant_id)%'
    ) THEN
      RAISE EXCEPTION 'Missing forced tenant policy for %', target;
    END IF;
  END LOOP;
END $$;

CREATE ROLE phase022_000264_login NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS;
GRANT edugrade_tenant_runtime TO phase022_000264_login;
GRANT SELECT ON pg_temp.seed_quality_fixture, pg_temp.seed_quality_history TO edugrade_tenant_runtime;
SET LOCAL SESSION AUTHORIZATION phase022_000264_login;
SET LOCAL ROLE edugrade_tenant_runtime;

DO $$
DECLARE
  scope text;
  row_sample pg_temp.seed_quality_history%ROWTYPE;
  f pg_temp.seed_quality_fixture%ROWTYPE;
  actual jsonb;
  payload jsonb;
  key_column text;
  insert_sql text;
  expected boolean;
  affected bigint;
  other_tenant uuid;
BEGIN
  IF current_user <> 'edugrade_tenant_runtime' OR session_user <> 'phase022_000264_login'
    OR EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user, session_user) AND (rolsuper OR rolbypassrls)) THEN
    RAISE EXCEPTION 'Fixture must use the non-bypass runtime identity';
  END IF;

  -- 同一会话依次核对两租户、维护和无作用域，读取不附带租户参数以直接检验策略。
  FOREACH scope IN ARRAY ARRAY['',
    (SELECT tenant_id::text FROM pg_temp.seed_quality_fixture WHERE n=1),
    (SELECT tenant_id::text FROM pg_temp.seed_quality_fixture WHERE n=2), 'maintenance', ''] LOOP
    PERFORM set_config('edugrade.tenant_id', scope, true);
    FOR row_sample IN SELECT * FROM pg_temp.seed_quality_history LOOP
      expected := scope IN (row_sample.tenant_id::text, 'maintenance');
      key_column := CASE WHEN row_sample.table_name='seed_sampling_cursor' THEN 'grader_id' ELSE 'id' END;
      EXECUTE format('SELECT to_jsonb(r) FROM public.%I r WHERE %I=$1', row_sample.table_name, key_column)
        INTO actual USING row_sample.key_id;
      IF actual IS DISTINCT FROM (CASE WHEN expected THEN row_sample.payload ELSE NULL END) THEN
        RAISE EXCEPTION 'Unexpected historical row in % at scope %', row_sample.table_name, quote_literal(scope);
      END IF;

      IF NOT expected THEN
        EXECUTE format('UPDATE public.%I SET tenant_id=tenant_id WHERE %I=$1', row_sample.table_name, key_column)
          USING row_sample.key_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN
          RAISE EXCEPTION 'Unexpected cross-tenant update on %', row_sample.table_name;
        END IF;
        EXECUTE format('DELETE FROM public.%I WHERE %I=$1', row_sample.table_name, key_column) USING row_sample.key_id;
        GET DIAGNOSTICS affected = ROW_COUNT;
        IF affected <> 0 THEN
          RAISE EXCEPTION 'Unexpected cross-tenant delete on %', row_sample.table_name;
        END IF;
      ELSIF row_sample.table_name='seed_observation' THEN
        -- 观察记录即使对同租户或维护连接可见，也必须保留原有的只追加限制。
        BEGIN
          UPDATE public.seed_observation SET error=error WHERE id=row_sample.key_id;
          RAISE EXCEPTION 'Modified immutable observation';
        EXCEPTION WHEN SQLSTATE '55000' THEN
          IF SQLERRM <> 'Seed observations are immutable quality evidence' THEN RAISE; END IF;
        END;
        BEGIN
          DELETE FROM public.seed_observation WHERE id=row_sample.key_id;
          RAISE EXCEPTION 'Deleted immutable observation';
        EXCEPTION WHEN SQLSTATE '55000' THEN
          IF SQLERRM <> 'Seed observations are immutable quality evidence' THEN RAISE; END IF;
        END;
      ELSIF scope <> 'maintenance' THEN
        SELECT tenant_id INTO STRICT other_tenant FROM pg_temp.seed_quality_fixture WHERE tenant_id<>row_sample.tenant_id;
        BEGIN
          EXECUTE format('UPDATE public.%I SET tenant_id=$2 WHERE %I=$1', row_sample.table_name, key_column)
            USING row_sample.key_id, other_tenant;
          RAISE EXCEPTION 'Moved row outside tenant scope in %', row_sample.table_name;
        EXCEPTION WHEN insufficient_privilege THEN NULL;
        END;
      END IF;

      SELECT * INTO STRICT f FROM pg_temp.seed_quality_fixture WHERE tenant_id=row_sample.tenant_id;
      -- 候选使用未占用的键和真实同租户父记录。合法写入在子事务内回滚，便于原样复验历史。
      payload := row_sample.payload || CASE row_sample.table_name
        WHEN 'seed_sampling_policy' THEN jsonb_build_object('id', f.write_policy_id, 'question_id', f.spare_question_id)
        WHEN 'seed_sampling_cursor' THEN jsonb_build_object('grader_id', f.manager_id)
        WHEN 'seed_task' THEN jsonb_build_object('id', f.write_task_id, 'status', 'expired')
        WHEN 'seed_observation' THEN jsonb_build_object('id', f.write_observation_id, 'seed_task_id', f.open_task_id)
      END;
      insert_sql := format('INSERT INTO public.%1$I SELECT (jsonb_populate_record(NULL::public.%1$I, $1)).*',
        row_sample.table_name);
      IF expected THEN
        BEGIN
          EXECUTE insert_sql USING payload;
          GET DIAGNOSTICS affected = ROW_COUNT;
          IF affected <> 1 THEN RAISE EXCEPTION 'Scoped insert did not create one % row', row_sample.table_name; END IF;
          RAISE SQLSTATE 'YZ264' USING MESSAGE = 'roll back allowed candidate';
        EXCEPTION WHEN SQLSTATE 'YZ264' THEN NULL;
        END;
      ELSE
        BEGIN
          EXECUTE insert_sql USING payload;
          RAISE EXCEPTION 'Inserted outside tenant scope in %', row_sample.table_name;
        EXCEPTION WHEN insufficient_privilege THEN NULL;
        END;
      END IF;
    END LOOP;
  END LOOP;

  SELECT * INTO STRICT f FROM pg_temp.seed_quality_fixture WHERE n=1;
  PERFORM set_config('edugrade.tenant_id', f.tenant_id::text, true);
  UPDATE public.seed_sampling_policy SET revision=revision+1
  WHERE id IN (SELECT policy_id FROM pg_temp.seed_quality_fixture);
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 THEN RAISE EXCEPTION 'Policy revision escaped its tenant'; END IF;
  UPDATE public.seed_sampling_cursor SET claims_since_seed=0
  WHERE grader_id IN (SELECT grader_id FROM pg_temp.seed_quality_fixture);
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 THEN RAISE EXCEPTION 'Sampling cursor update escaped its tenant'; END IF;

  -- 模拟正常提交使用任务自身归属写观察并完成任务，另一租户的待处理任务留在原状态。
  INSERT INTO public.seed_observation (tenant_id, seed_task_id, exam_id, question_id, grader_id, gold_paper_id,
    gold_version, submitted_score, reference_score, error, observation_kind, criterion_observation_json)
  SELECT t.tenant_id,t.id,t.exam_id,t.question_id,t.grader_id,t.gold_paper_id,t.gold_version,
    5,t.reference_score,0,'criterion','{}'
  FROM public.seed_task t JOIN pg_temp.seed_quality_fixture sample ON sample.open_task_id=t.id;
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 THEN RAISE EXCEPTION 'Seed submission escaped its tenant'; END IF;
  UPDATE public.seed_task SET status='completed',revision=revision+1
  WHERE id IN (SELECT open_task_id FROM pg_temp.seed_quality_fixture);
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 THEN RAISE EXCEPTION 'Seed completion escaped its tenant'; END IF;

  -- 书签触发器用种子任务查考试。归档后必须拒绝内容更新，仍允许个人标记转墓碑。
  INSERT INTO public.review_bookmark (tenant_id,owner_id,seed_task_id,reason)
  VALUES (f.tenant_id,f.grader_id,f.completed_task_id,'synthetic');
  UPDATE public.exam SET archived_at=now(),archived_by=f.manager_id,archive_reason='synthetic archive' WHERE id=f.exam_id;
  BEGIN
    UPDATE public.review_bookmark SET reason='new content' WHERE seed_task_id=f.completed_task_id;
    RAISE EXCEPTION 'Changed Seed bookmark content after archive';
  EXCEPTION WHEN SQLSTATE '55000' THEN
    IF SQLERRM <> 'exam_archived: archived exam business content is read-only' THEN RAISE; END IF;
  END;
  UPDATE public.review_bookmark SET deleted_at=now(),reason='',revision=revision+1
  WHERE seed_task_id=f.completed_task_id;
  GET DIAGNOSTICS affected = ROW_COUNT;
  IF affected <> 1 THEN RAISE EXCEPTION 'Archived Seed bookmark did not allow personal cleanup'; END IF;

  PERFORM set_config('edugrade.tenant_id', 'maintenance', true);
  IF NOT EXISTS (
    SELECT FROM public.seed_task t JOIN pg_temp.seed_quality_fixture sample ON sample.open_task_id=t.id
    WHERE sample.n=2 AND t.status='in_progress'
      AND NOT EXISTS (SELECT FROM public.seed_observation o WHERE o.tenant_id=t.tenant_id AND o.seed_task_id=t.id)
  ) THEN
    RAISE EXCEPTION 'Submission changed the unrelated tenant';
  END IF;
END $$;

RESET SESSION AUTHORIZATION;
