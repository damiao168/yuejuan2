-- 旧授权没有保存回调时的账号版本与绑定。保留原记录但不以今天的状态补签，尚未领取的旧二维码需重新扫码。
-- 升级需配套网关。原有已登录会话仍按账号安全版本管理。
ALTER TABLE public.auth_wechat_login_challenge
  ADD COLUMN authorized_epoch bigint,
  ADD COLUMN authorized_binding uuid;
ALTER TABLE public.wechat_identity ADD COLUMN binding_revision uuid;

-- 存量绑定首次变更前使用自身主键，避免重写存量数据。即使解绑后原行恢复，也不能复用解绑前的授权。
CREATE FUNCTION public.rotate_wechat_binding_revision()
RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
  IF TG_OP = 'INSERT' OR
     (NEW.id, NEW.tenant_id, NEW.user_id, NEW.app_id, NEW.union_id, NEW.open_id, NEW.deleted_at)
       IS DISTINCT FROM
     (OLD.id, OLD.tenant_id, OLD.user_id, OLD.app_id, OLD.union_id, OLD.open_id, OLD.deleted_at) THEN
    NEW.binding_revision := gen_random_uuid();
  ELSE
    NEW.binding_revision := OLD.binding_revision;
  END IF;
  RETURN NEW;
END $$;
REVOKE ALL ON FUNCTION public.rotate_wechat_binding_revision() FROM PUBLIC, edugrade_tenant_runtime;
CREATE TRIGGER wechat_identity_version BEFORE INSERT OR UPDATE ON public.wechat_identity
  FOR EACH ROW EXECUTE FUNCTION public.rotate_wechat_binding_revision();

GRANT SELECT (id, binding_revision) ON public.wechat_identity TO pg_database_owner;
GRANT SELECT (security_epoch) ON public.app_user TO pg_database_owner;
GRANT SELECT (authorized_epoch, authorized_binding), UPDATE (authorized_epoch, authorized_binding)
  ON public.auth_wechat_login_challenge TO pg_database_owner;

-- 保存凭据版本与回调写入共用一个语句快照。仍通过 000313 的唯一账号解析，拒绝跨校同码和相互矛盾的标识。
CREATE OR REPLACE FUNCTION public.auth_wechat_authorize(p_id uuid, p_state text, p_tenant uuid, p_user uuid,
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
  IF previous_scope='' THEN
    PERFORM set_config('edugrade.tenant_id', p_tenant::text, true);
  END IF;
  UPDATE public.auth_wechat_login_challenge c
  SET status='authorized', tenant_id=p_tenant, user_id=p_user,
      authorized_at=statement_timestamp(), updated_at=statement_timestamp(),
      authorized_epoch=u.security_epoch, authorized_binding=coalesce(wi.binding_revision,wi.id)
  FROM public.wechat_identity wi
  JOIN public.app_user u ON u.tenant_id=wi.tenant_id AND u.id=wi.user_id
  WHERE c.id=p_id AND c.state_hash=p_state AND c.status='pending'
    AND c.tenant_id IS NULL AND c.user_id IS NULL AND c.consumed_at IS NULL
    AND c.expires_at > greatest(p_now, statement_timestamp())
    AND wi.tenant_id=p_tenant AND wi.user_id=p_user AND wi.app_id=p_app AND wi.deleted_at IS NULL
    AND EXISTS (SELECT FROM public.auth_wechat_account(c.tenant_code,p_app,p_union,p_open,p_tenant) matched
                WHERE matched.id=p_user);
  changed := FOUND;
  IF previous_scope='' THEN
    PERFORM set_config('edugrade.tenant_id', previous_scope, true);
  END IF;
  RETURN changed;
END $$;

-- 领取后再检查授权版本，失效也消费一次。版本为空表示须重新扫码，不能把当前账号状态补给旧二维码。
-- 增加两个内部返回列需要重建函数，仍只允许同租户凭完整轮询凭据执行。
DROP FUNCTION public.auth_wechat_consume(uuid,text,uuid,timestamptz);
CREATE FUNCTION public.auth_wechat_consume(p_id uuid, p_poll text, p_tenant uuid, p_now timestamptz)
RETURNS TABLE (id uuid, tenant_id uuid, user_id uuid, remember_device boolean, public_device boolean,
               expires_at timestamptz, authorized_at timestamptz, consumed_at timestamptz,
               authorized_epoch bigint, authorized_binding uuid)
LANGUAGE plpgsql VOLATILE STRICT SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  previous_scope text := coalesce(current_setting('edugrade.tenant_id', true), '');
BEGIN
  IF NOT public.auth_wechat_in_scope(p_tenant::text) THEN
    RETURN;
  END IF;
  -- 只有未启用连接器的本地数据库所有者可缺省作用域。复核绑定时仍按目标租户执行 RLS。
  IF previous_scope='' THEN
    PERFORM set_config('edugrade.tenant_id',p_tenant::text,true);
  END IF;
  RETURN QUERY
  WITH claimed AS (
    UPDATE public.auth_wechat_login_challenge c
    SET status='consumed', consumed_at=statement_timestamp(), updated_at=statement_timestamp()
    WHERE c.tenant_id=p_tenant AND c.user_id IS NOT NULL
      AND c.id=p_id AND c.poll_token_hash=p_poll AND c.status='authorized' AND c.consumed_at IS NULL
      AND c.expires_at > greatest(p_now, statement_timestamp())
    RETURNING c.id, c.tenant_id, c.user_id, c.remember_device, c.public_device, c.expires_at,
              c.authorized_at, c.consumed_at, c.authorized_epoch, c.authorized_binding
  )
  SELECT c.id, c.tenant_id, c.user_id, c.remember_device, c.public_device, c.expires_at, c.authorized_at, c.consumed_at,
         c.authorized_epoch,
         CASE WHEN EXISTS (
           SELECT FROM public.wechat_identity wi
           JOIN public.app_user u ON u.tenant_id=wi.tenant_id AND u.id=wi.user_id
           WHERE wi.tenant_id=c.tenant_id AND wi.user_id=c.user_id AND wi.deleted_at IS NULL
             AND coalesce(wi.binding_revision,wi.id)=c.authorized_binding
             AND u.security_epoch=c.authorized_epoch AND u.status='active' AND u.deleted_at IS NULL
         ) THEN c.authorized_binding END
  FROM claimed c;
  IF previous_scope='' THEN
    PERFORM set_config('edugrade.tenant_id',previous_scope,true);
  END IF;
END $$;
ALTER FUNCTION public.auth_wechat_consume(uuid,text,uuid,timestamptz) OWNER TO pg_database_owner;
REVOKE ALL ON FUNCTION public.auth_wechat_consume(uuid,text,uuid,timestamptz) FROM PUBLIC, edugrade_tenant_runtime;
GRANT EXECUTE ON FUNCTION public.auth_wechat_consume(uuid,text,uuid,timestamptz) TO edugrade_tenant_runtime;
