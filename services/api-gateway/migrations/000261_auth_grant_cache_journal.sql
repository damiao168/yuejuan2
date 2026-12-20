-- 缓存只保存角色、权限和角色范围。已有授权以业务表为准，无需为存量账户回填标记。
-- 变更触发器和迁移账本在同一事务提交，从首次读取开始覆盖后续写入。
CREATE TABLE public.auth_grant_journal (
  tenant_id UUID,
  user_id UUID,
  writer_xid XID8 NOT NULL,
  CHECK (tenant_id IS NOT NULL OR user_id IS NULL),
  UNIQUE NULLS NOT DISTINCT (tenant_id, user_id, writer_xid)
);

CREATE INDEX idx_auth_grant_journal_cleanup ON public.auth_grant_journal (writer_xid);

CREATE TABLE public.auth_grant_epoch (
  singleton BOOLEAN PRIMARY KEY CHECK (singleton),
  generation UUID NOT NULL
);

INSERT INTO public.auth_grant_epoch VALUES (true, pg_catalog.gen_random_uuid());

-- 000139 的默认授权也覆盖本迁移。运行进程只调用核对函数，不能直接访问或清理旁表。
REVOKE ALL ON TABLE public.auth_grant_journal, public.auth_grant_epoch
FROM PUBLIC, edugrade_tenant_runtime;

ALTER TABLE public.auth_grant_journal ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.auth_grant_journal FORCE ROW LEVEL SECURITY;
ALTER TABLE public.auth_grant_epoch ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.auth_grant_epoch FORCE ROW LEVEL SECURITY;

-- 内置身份只有当前数据库所有者可使用。pg_restore 保留函数所有者，无需另配集群角色。
GRANT SELECT, INSERT, DELETE, TRUNCATE ON public.auth_grant_journal TO pg_database_owner;
GRANT SELECT, UPDATE ON public.auth_grant_epoch TO pg_database_owner;
GRANT SELECT (tenant_id, user_id, token_hash, expires_at, revoked_at)
ON public.auth_session TO pg_database_owner;

CREATE POLICY auth_grant_journal_read
ON public.auth_grant_journal FOR SELECT TO pg_database_owner
USING (true);

CREATE POLICY auth_grant_journal_append
ON public.auth_grant_journal FOR INSERT TO pg_database_owner
WITH CHECK (writer_xid = pg_catalog.pg_current_xact_id_if_assigned());

CREATE POLICY auth_grant_journal_cleanup
ON public.auth_grant_journal FOR DELETE TO pg_database_owner
USING (true);

CREATE POLICY auth_grant_epoch_read
ON public.auth_grant_epoch FOR SELECT TO pg_database_owner
USING (true);

CREATE POLICY auth_grant_epoch_rotate
ON public.auth_grant_epoch FOR UPDATE TO pg_database_owner
USING (true) WITH CHECK (singleton);

CREATE FUNCTION public.auth_record_grant_change()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  old_tenant UUID;
  old_user UUID;
  new_tenant UUID;
  new_user UUID;
BEGIN
  -- TRUNCATE 没有单行归属，用当前事务的全局标记使旧缓存失效。
  IF TG_OP = 'TRUNCATE' THEN
    INSERT INTO public.auth_grant_journal (tenant_id, user_id, writer_xid)
    VALUES (NULL, NULL, pg_current_xact_id())
    ON CONFLICT DO NOTHING;
    RETURN NULL;
  END IF;

  IF TG_OP <> 'INSERT' THEN
    old_tenant := OLD.tenant_id;
  END IF;
  IF TG_OP <> 'DELETE' THEN
    new_tenant := NEW.tenant_id;
  END IF;

  IF TG_TABLE_NAME = 'user_role' THEN
    IF TG_OP <> 'INSERT' THEN
      old_user := OLD.user_id;
    END IF;
    IF TG_OP <> 'DELETE' THEN
      new_user := NEW.user_id;
    END IF;
    IF TG_OP = 'UPDATE' AND (OLD.tenant_id, OLD.user_id, OLD.role_id, OLD.data_scope, OLD.deleted_at)
        IS NOT DISTINCT FROM (NEW.tenant_id, NEW.user_id, NEW.role_id, NEW.data_scope, NEW.deleted_at) THEN
      RETURN NULL;
    END IF;
  ELSIF TG_TABLE_NAME = 'role_permission' THEN
    IF TG_OP = 'UPDATE' AND (OLD.tenant_id, OLD.role_id, OLD.permission_id, OLD.deleted_at)
        IS NOT DISTINCT FROM (NEW.tenant_id, NEW.role_id, NEW.permission_id, NEW.deleted_at) THEN
      RETURN NULL;
    END IF;
  ELSIF TG_OP = 'UPDATE' AND (OLD.tenant_id, OLD.id, OLD.code, OLD.deleted_at)
      IS NOT DISTINCT FROM (NEW.tenant_id, NEW.id, NEW.code, NEW.deleted_at) THEN
    RETURN NULL;
  END IF;

  -- 迁移归属时记录新旧主体。带顶层事务号的键只在本事务内去重，不和强审计争同一版本行。
  -- 标记表没有指向业务行的外键，角色写入无需为记录标记再锁租户或账号。
  INSERT INTO public.auth_grant_journal (tenant_id, user_id, writer_xid)
  SELECT tenant_id, user_id, pg_current_xact_id()
  FROM (VALUES (old_tenant, old_user), (new_tenant, new_user)) AS affected(tenant_id, user_id)
  WHERE tenant_id IS NOT NULL
  ON CONFLICT DO NOTHING;

  RETURN NULL;
END;
$$;

ALTER FUNCTION public.auth_record_grant_change() OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_record_grant_change() FROM PUBLIC, edugrade_tenant_runtime;

DO $$
DECLARE
  source_table TEXT;
BEGIN
  FOREACH source_table IN ARRAY ARRAY['permission', 'role', 'role_permission', 'user_role'] LOOP
    EXECUTE format(
      'CREATE TRIGGER zz_auth_grant_change AFTER INSERT OR UPDATE OR DELETE ON public.%I '
      'FOR EACH ROW EXECUTE FUNCTION public.auth_record_grant_change()', source_table);
    EXECUTE format(
      'CREATE TRIGGER zz_auth_grant_truncate AFTER TRUNCATE ON public.%I '
      'FOR EACH STATEMENT EXECUTE FUNCTION public.auth_record_grant_change()', source_table);
  END LOOP;
END;
$$;

CREATE FUNCTION public.auth_grant_cache_metadata(
  p_token_hash TEXT,
  p_cached_tenant_id UUID,
  p_cached_user_id UUID,
  p_cached_generation UUID,
  p_cached_snapshot TEXT,
  p_cached_at TIMESTAMPTZ
)
RETURNS TABLE (generation UUID, snapshot TEXT, captured_at TIMESTAMPTZ, cache_hit BOOLEAN)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  -- 预鉴权连接还没有租户，主体仅由会话 token 定位。调用方在同一语句独立校验完整会话和账号状态。
  WITH subject AS MATERIALIZED (
    SELECT s.tenant_id, s.user_id, e.generation
    FROM public.auth_session AS s
    CROSS JOIN public.auth_grant_epoch AS e
    WHERE e.singleton AND s.token_hash = p_token_hash
      AND s.revoked_at IS NULL AND s.expires_at > statement_timestamp()
      AND COALESCE(NULLIF(current_setting('edugrade.tenant_id', true), ''), 'unscoped') IN ('unscoped', s.tenant_id::text)
      AND pg_current_xact_id_if_assigned() IS NULL
  ), candidate AS MATERIALIZED (
    SELECT s.*,
      CASE WHEN p_cached_tenant_id = s.tenant_id AND p_cached_user_id = s.user_id
        AND p_cached_generation = s.generation
        AND p_cached_at <= statement_timestamp() AND p_cached_at > statement_timestamp() - interval '60 seconds'
        AND octet_length(p_cached_snapshot) <= 16384 AND pg_input_is_valid(p_cached_snapshot, 'pg_snapshot')
      THEN p_cached_snapshot::pg_snapshot END AS previous_snapshot
    FROM subject AS s
  ), decision AS MATERIALIZED (
    -- 当前快照只读到可见标记。较小的事务号可能晚提交，需检查旧快照的事务可见性。
    SELECT c.generation, c.previous_snapshot IS NOT NULL AND NOT EXISTS (
      SELECT 1 FROM public.auth_grant_journal AS j
      WHERE j.tenant_id = c.tenant_id AND j.user_id = c.user_id
        AND j.writer_xid >= pg_snapshot_xmin(c.previous_snapshot)
        AND NOT pg_visible_in_snapshot(j.writer_xid, c.previous_snapshot)
      UNION ALL
      SELECT 1 FROM public.auth_grant_journal AS j
      WHERE j.tenant_id = c.tenant_id AND j.user_id IS NULL
        AND j.writer_xid >= pg_snapshot_xmin(c.previous_snapshot)
        AND NOT pg_visible_in_snapshot(j.writer_xid, c.previous_snapshot)
      UNION ALL
      SELECT 1 FROM public.auth_grant_journal AS j
      WHERE j.tenant_id IS NULL AND j.user_id IS NULL
        AND j.writer_xid >= pg_snapshot_xmin(c.previous_snapshot)
        AND NOT pg_visible_in_snapshot(j.writer_xid, c.previous_snapshot)
    ) AS cache_hit
    FROM candidate AS c
  )
  -- 无会话、世代缺失或连接上有未提交写入时也返回一行，让调用方可以继续回源。
  SELECT d.generation,
    CASE WHEN NOT d.cache_hit THEN pg_current_snapshot()::text END,
    CASE WHEN NOT d.cache_hit THEN statement_timestamp() END,
    COALESCE(d.cache_hit, false)
  FROM (VALUES (true)) AS seed(present)
  LEFT JOIN decision AS d ON seed.present
$$;

ALTER FUNCTION public.auth_grant_cache_metadata(TEXT, UUID, UUID, UUID, TEXT, TIMESTAMPTZ)
OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_grant_cache_metadata(TEXT, UUID, UUID, UUID, TEXT, TIMESTAMPTZ)
FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_grant_cache_metadata(TEXT, UUID, UUID, UUID, TEXT, TIMESTAMPTZ)
TO edugrade_tenant_runtime;

CREATE FUNCTION public.auth_compact_grant_journal(p_limit INTEGER)
RETURNS integer
LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  boundary XID8;
  deleted INTEGER;
BEGIN
  IF p_limit IS NULL OR p_limit NOT BETWEEN 1 AND 100000 THEN
    RAISE EXCEPTION 'authorization journal cleanup limit must be 1 to 100000' USING ERRCODE = '22023';
  END IF;

  -- 普通写入不取世代行锁。清理先串行，再删界线前已结束的事务标记，保留在途写入。
  PERFORM 1 FROM public.auth_grant_epoch WHERE singleton FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'authorization cache epoch is missing';
  END IF;
  boundary := pg_snapshot_xmin(pg_current_snapshot());

  WITH batch AS MATERIALIZED (
    SELECT ctid
    FROM public.auth_grant_journal
    WHERE writer_xid < boundary
    ORDER BY writer_xid
    LIMIT p_limit
  )
  DELETE FROM public.auth_grant_journal AS j
  USING batch WHERE j.ctid = batch.ctid;

  GET DIAGNOSTICS deleted = ROW_COUNT;
  IF deleted > 0 THEN
    UPDATE public.auth_grant_epoch SET generation = gen_random_uuid() WHERE singleton;
  END IF;
  RETURN deleted;
END;
$$;

ALTER FUNCTION public.auth_compact_grant_journal(INTEGER) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_compact_grant_journal(INTEGER) FROM PUBLIC, edugrade_tenant_runtime;
