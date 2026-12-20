-- 保留 000154 的挑战、凭据哈希与状态。待授权时只有组织代码，不能给所有空租户记录开放读写。
-- 必须和使用下列入口的网关、Worker 配套升级。旧进程直接访问挑战表会被拒绝。
ALTER TABLE public.auth_wechat_login_challenge ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.auth_wechat_login_challenge FORCE ROW LEVEL SECURITY;
REVOKE ALL ON public.auth_wechat_login_challenge FROM PUBLIC, edugrade_tenant_runtime;

-- 沿用 000312 的函数所有者。网关及维护池都不能直接读写表，也不能切换到该角色。
-- 每个入口固定凭据用途、允许的列和状态迁移，返回值不包含任何一方的凭据哈希。
GRANT SELECT (id, state_hash, poll_token_hash, tenant_code, status, error_code, tenant_id, user_id,
              remember_device, public_device, expires_at, authorized_at, consumed_at),
      INSERT (id, state_hash, poll_token_hash, tenant_code, status, remember_device, public_device, expires_at),
      UPDATE (status, tenant_id, user_id, authorized_at, consumed_at, error_code, updated_at), DELETE
  ON public.auth_wechat_login_challenge TO pg_database_owner;

-- 开发环境未开启租户连接器时，仅无作用域的数据库所有者能沿用本地流程。
-- 正式连接器总是写入明确的作用域，包括匿名登录的 unscoped。平台租户不享受特殊权限。
CREATE FUNCTION public.auth_wechat_in_scope(p_scope text)
RETURNS boolean LANGUAGE sql STABLE STRICT
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT coalesce(current_setting('edugrade.tenant_id', true), '') = p_scope
      OR (coalesce(current_setting('edugrade.tenant_id', true), '') = ''
          AND pg_has_role(session_user, 'pg_database_owner', 'MEMBER'))
$$;
ALTER FUNCTION public.auth_wechat_in_scope(text) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_wechat_in_scope(text) FROM PUBLIC, edugrade_tenant_runtime;

CREATE POLICY wechat_challenge_create ON public.auth_wechat_login_challenge FOR INSERT TO pg_database_owner
  WITH CHECK (current_user='pg_database_owner' AND public.auth_wechat_in_scope('unscoped')
              AND status='pending' AND tenant_id IS NULL AND user_id IS NULL);
CREATE POLICY wechat_challenge_read ON public.auth_wechat_login_challenge FOR SELECT TO pg_database_owner
  USING (current_user='pg_database_owner' AND (
      public.auth_wechat_in_scope('unscoped') OR public.auth_wechat_in_scope(tenant_id::text)
      OR (status='pending' AND tenant_id IS NULL AND user_id IS NULL)
      OR (public.auth_wechat_in_scope('maintenance') AND expires_at < now() - interval '1 day')));
-- 清理的 FOR UPDATE 也要能锁住保留期外的记录。只有授权、失败、消费能写回新状态。
CREATE POLICY wechat_challenge_transition ON public.auth_wechat_login_challenge FOR UPDATE TO pg_database_owner
  USING (current_user='pg_database_owner' AND (
      (status='pending' AND tenant_id IS NULL AND user_id IS NULL)
      OR (status='authorized' AND public.auth_wechat_in_scope(tenant_id::text))
      OR (public.auth_wechat_in_scope('maintenance') AND expires_at < now() - interval '1 day')))
  WITH CHECK (current_user='pg_database_owner' AND (
      (status='failed' AND tenant_id IS NULL AND user_id IS NULL AND public.auth_wechat_in_scope('unscoped'))
      OR (status IN ('authorized','consumed') AND user_id IS NOT NULL AND public.auth_wechat_in_scope(tenant_id::text))));
CREATE POLICY wechat_challenge_delete ON public.auth_wechat_login_challenge FOR DELETE TO pg_database_owner
  USING (current_user='pg_database_owner' AND public.auth_wechat_in_scope('maintenance')
         AND expires_at < now() - interval '1 day');

CREATE FUNCTION public.auth_wechat_create(p_id uuid, p_state text, p_poll text, p_code text,
    p_remember boolean, p_public boolean, p_expires timestamptz)
RETURNS boolean LANGUAGE sql VOLATILE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  WITH created AS (
    INSERT INTO public.auth_wechat_login_challenge
      (id, state_hash, poll_token_hash, tenant_code, status, remember_device, public_device, expires_at)
    SELECT p_id, p_state, p_poll, p_code, 'pending', p_remember, p_public, p_expires
    WHERE public.auth_wechat_in_scope('unscoped') AND p_state <> p_poll
      AND p_code ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$' AND p_expires > statement_timestamp()
    ON CONFLICT DO NOTHING
    RETURNING 1
  )
  SELECT EXISTS (SELECT FROM created)
$$;

CREATE FUNCTION public.auth_wechat_pending(p_state text, p_now timestamptz)
RETURNS TABLE (id uuid, tenant_code text)
LANGUAGE sql STABLE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT c.id, c.tenant_code FROM public.auth_wechat_login_challenge c
  WHERE public.auth_wechat_in_scope('unscoped') AND c.state_hash=p_state
    AND c.status='pending' AND c.tenant_id IS NULL AND c.user_id IS NULL
    AND c.consumed_at IS NULL AND c.expires_at > greatest(p_now, statement_timestamp())
$$;

-- 回调换码发生在数据库外。写入时重验 state、状态与实际有效期，不能只凭浏览器可见的 ID 改状态。
CREATE FUNCTION public.auth_wechat_fail(p_id uuid, p_state text, p_error text, p_now timestamptz)
RETURNS boolean LANGUAGE sql VOLATILE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  WITH changed AS (
    UPDATE public.auth_wechat_login_challenge c
    SET status='failed', error_code=p_error, updated_at=statement_timestamp()
    WHERE public.auth_wechat_in_scope('unscoped') AND c.id=p_id AND c.state_hash=p_state
      AND c.status='pending' AND c.consumed_at IS NULL AND c.expires_at > greatest(p_now, statement_timestamp())
      AND p_error IN ('wechat_authorization_failed','wechat_account_unbound','wechat_login_unavailable')
    RETURNING 1
  )
  SELECT EXISTS (SELECT FROM changed)
$$;

-- 身份读取与授权写入共用同一候选集。调用者仍受 000311 约束，只允许查询目标租户的绑定。
-- 在授权的同一条语句中再核对代码归属，避免先前解析后另一租户出现同码学校。
GRANT SELECT (id, code, status, deleted_at) ON public.tenant TO pg_database_owner;
GRANT SELECT (id, tenant_id, code, status, deleted_at) ON public.school TO pg_database_owner;
GRANT SELECT (id, tenant_id, school_id, status, deleted_at) ON public.app_user TO pg_database_owner;
GRANT SELECT (tenant_id, user_id, app_id, union_id, open_id, deleted_at) ON public.wechat_identity TO pg_database_owner;
GRANT EXECUTE ON FUNCTION public.edugrade_tenant_matches(uuid) TO pg_database_owner;

CREATE FUNCTION public.auth_wechat_account(p_code text, p_app text, p_union text, p_open text, p_tenant uuid)
RETURNS TABLE (id uuid) LANGUAGE sql STABLE STRICT SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
AS $$
  WITH candidates AS (
    SELECT DISTINCT u.id
    FROM public.wechat_identity wi
    JOIN public.tenant t ON t.id=wi.tenant_id AND t.status='active' AND t.deleted_at IS NULL
    JOIN public.app_user u ON u.tenant_id=wi.tenant_id AND u.id=wi.user_id AND u.status='active' AND u.deleted_at IS NULL
    LEFT JOIN public.school sc ON sc.tenant_id=u.tenant_id AND sc.id=u.school_id
    WHERE (t.code=p_code OR (sc.code=p_code AND p_code<>'platform' AND sc.status='active' AND sc.deleted_at IS NULL))
      AND wi.tenant_id=p_tenant AND wi.app_id=p_app AND wi.deleted_at IS NULL
      AND ((p_union <> '' AND wi.union_id=p_union) OR (p_open <> '' AND wi.open_id=p_open))
      AND NOT EXISTS (
        SELECT FROM public.tenant other
        WHERE other.id<>p_tenant AND other.status='active' AND other.deleted_at IS NULL
          AND (other.code=p_code OR (p_code<>'platform' AND EXISTS (
            SELECT FROM public.school sibling WHERE sibling.tenant_id=other.id
              AND sibling.code=p_code AND sibling.status='active' AND sibling.deleted_at IS NULL
          )))
      )
  )
  SELECT candidate.id FROM candidates candidate WHERE (SELECT count(*) FROM candidates)=1
$$;
REVOKE ALL ON FUNCTION public.auth_wechat_account(text,text,text,text,uuid) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.auth_wechat_account(text,text,text,text,uuid) TO pg_database_owner, edugrade_tenant_runtime;

CREATE FUNCTION public.auth_wechat_authorize(p_id uuid, p_state text, p_tenant uuid, p_user uuid,
    p_app text, p_union text, p_open text, p_now timestamptz)
RETURNS boolean LANGUAGE plpgsql VOLATILE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  previous_scope text := coalesce(current_setting('edugrade.tenant_id', true), '');
  changed boolean;
BEGIN
  IF NOT public.auth_wechat_in_scope(p_tenant::text) THEN
    RETURN false;
  END IF;
  -- 只有前面通过检查的本地数据库所有者才会缺少设置。给身份表临时绑定租户，退出前恢复。
  IF previous_scope='' THEN
    PERFORM set_config('edugrade.tenant_id', p_tenant::text, true);
  END IF;
  UPDATE public.auth_wechat_login_challenge c
  SET status='authorized', tenant_id=p_tenant, user_id=p_user,
      authorized_at=statement_timestamp(), updated_at=statement_timestamp()
  WHERE c.id=p_id AND c.state_hash=p_state AND c.status='pending'
    AND c.tenant_id IS NULL AND c.user_id IS NULL AND c.consumed_at IS NULL
    AND c.expires_at > greatest(p_now, statement_timestamp())
    AND EXISTS (SELECT FROM public.auth_wechat_account(c.tenant_code, p_app, p_union, p_open, p_tenant) u
                WHERE u.id=p_user);
  changed := FOUND;
  IF previous_scope='' THEN
    PERFORM set_config('edugrade.tenant_id', previous_scope, true);
  END IF;
  RETURN changed;
END $$;

-- 即使知道轮询凭据，其他租户也不能据此切换身份。仅待消费的授权向网关返回身份用于绑定租户。
-- 已消费的记录继续返回 consumed，不再返回账号。公开响应仍由网关按状态裁剪。
CREATE FUNCTION public.auth_wechat_poll(p_id uuid, p_poll text)
RETURNS TABLE (id uuid, status text, error_code text, tenant_id uuid, user_id uuid, expires_at timestamptz)
LANGUAGE sql STABLE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  SELECT c.id, c.status, c.error_code,
         CASE WHEN c.status='authorized' THEN c.tenant_id END,
         CASE WHEN c.status='authorized' THEN c.user_id END, c.expires_at
  FROM public.auth_wechat_login_challenge c
  WHERE c.id=p_id AND c.poll_token_hash=p_poll
    AND (public.auth_wechat_in_scope('unscoped') OR public.auth_wechat_in_scope(c.tenant_id::text))
$$;

-- 同一条 UPDATE 竞争一次性消费。有效期还要看数据库时钟，旧的应用时间不能重放过期凭据。
CREATE FUNCTION public.auth_wechat_consume(p_id uuid, p_poll text, p_tenant uuid, p_now timestamptz)
RETURNS TABLE (id uuid, tenant_id uuid, user_id uuid, remember_device boolean, public_device boolean,
               expires_at timestamptz, authorized_at timestamptz, consumed_at timestamptz)
LANGUAGE sql VOLATILE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  UPDATE public.auth_wechat_login_challenge c
  SET status='consumed', consumed_at=statement_timestamp(), updated_at=statement_timestamp()
  WHERE public.auth_wechat_in_scope(p_tenant::text) AND c.tenant_id=p_tenant AND c.user_id IS NOT NULL
    AND c.id=p_id AND c.poll_token_hash=p_poll AND c.status='authorized' AND c.consumed_at IS NULL
    AND c.expires_at > greatest(p_now, statement_timestamp())
  RETURNING c.id, c.tenant_id, c.user_id, c.remember_device, c.public_device,
            c.expires_at, c.authorized_at, c.consumed_at
$$;

-- 独立和嵌入式 Worker 均在维护池调度。保留所有状态一天，单批跳过其他事务正在操作的行。
CREATE FUNCTION public.auth_wechat_cleanup()
RETURNS bigint LANGUAGE sql VOLATILE SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
  WITH expired AS (
    SELECT id FROM public.auth_wechat_login_challenge
    WHERE public.auth_wechat_in_scope('maintenance') AND expires_at < now() - interval '1 day'
    ORDER BY expires_at, id
    LIMIT 500
    FOR UPDATE SKIP LOCKED
  ), deleted AS (
    DELETE FROM public.auth_wechat_login_challenge c USING expired WHERE c.id=expired.id
    RETURNING 1
  )
  SELECT count(*) FROM deleted
$$;

ALTER FUNCTION public.auth_wechat_create(uuid,text,text,text,boolean,boolean,timestamptz) OWNER TO pg_database_owner;
ALTER FUNCTION public.auth_wechat_pending(text,timestamptz) OWNER TO pg_database_owner;
ALTER FUNCTION public.auth_wechat_fail(uuid,text,text,timestamptz) OWNER TO pg_database_owner;
ALTER FUNCTION public.auth_wechat_authorize(uuid,text,uuid,uuid,text,text,text,timestamptz) OWNER TO pg_database_owner;
ALTER FUNCTION public.auth_wechat_poll(uuid,text) OWNER TO pg_database_owner;
ALTER FUNCTION public.auth_wechat_consume(uuid,text,uuid,timestamptz) OWNER TO pg_database_owner;
ALTER FUNCTION public.auth_wechat_cleanup() OWNER TO pg_database_owner;

REVOKE ALL ON FUNCTION
  public.auth_wechat_create(uuid,text,text,text,boolean,boolean,timestamptz),
  public.auth_wechat_pending(text,timestamptz),
  public.auth_wechat_fail(uuid,text,text,timestamptz),
  public.auth_wechat_authorize(uuid,text,uuid,uuid,text,text,text,timestamptz),
  public.auth_wechat_poll(uuid,text),
  public.auth_wechat_consume(uuid,text,uuid,timestamptz),
  public.auth_wechat_cleanup()
  FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION
  public.auth_wechat_create(uuid,text,text,text,boolean,boolean,timestamptz),
  public.auth_wechat_pending(text,timestamptz),
  public.auth_wechat_fail(uuid,text,text,timestamptz),
  public.auth_wechat_authorize(uuid,text,uuid,uuid,text,text,text,timestamptz),
  public.auth_wechat_poll(uuid,text),
  public.auth_wechat_consume(uuid,text,uuid,timestamptz),
  public.auth_wechat_cleanup()
  TO edugrade_tenant_runtime;
