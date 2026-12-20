package main

import "testing"

func TestMigratePostgresWechatObservedDevice(t *testing.T) {
	const seed = `
CREATE TEMP TABLE device_owner ON COMMIT PRESERVE ROWS AS
SELECT gen_random_uuid() AS tenant_id, gen_random_uuid() AS actor;
INSERT INTO public.tenant(id,tenant_id,code,name,status)
SELECT tenant_id,tenant_id,tenant_id::text,'Synthetic device school','active' FROM device_owner;
INSERT INTO public.app_user(tenant_id,id,username,display_name,password_hash,status)
SELECT tenant_id,actor,'observer','Synthetic device user','unused','active' FROM device_owner;
INSERT INTO public.auth_trusted_device(tenant_id,user_id,token_hash,assurance_level,trust_basis,trusted_at,expires_at)
SELECT tenant_id,actor,repeat('a',64),2,'mfa',now(),now()+interval '1 day' FROM device_owner;
CREATE TEMP TABLE old_devices ON COMMIT PRESERVE ROWS AS
SELECT d.id,to_jsonb(d) AS payload FROM public.auth_trusted_device d JOIN device_owner USING (tenant_id);
-- 升级前的真实失败必须来自来源约束，而不是令牌、账号或有效期错误。
DO $$
DECLARE failed_constraint text;
BEGIN
  BEGIN
    INSERT INTO public.auth_trusted_device(tenant_id,user_id,token_hash,trust_basis,expires_at)
    SELECT tenant_id,actor,repeat('b',64),'wechat_observed',now()+interval '1 day' FROM device_owner;
    RAISE EXCEPTION 'Historical schema already accepts observed WeChat devices';
  EXCEPTION WHEN check_violation THEN
    GET STACKED DIAGNOSTICS failed_constraint = CONSTRAINT_NAME;
    IF failed_constraint <> 'auth_trusted_device_trust_basis_check' THEN RAISE; END IF;
  END;
END $$;`
	const verify = `
DO $$
BEGIN
  IF (SELECT count(*) FROM old_devices) <> 1 OR EXISTS(
    SELECT FROM old_devices h LEFT JOIN public.auth_trusted_device d ON d.id=h.id
    WHERE h.payload IS DISTINCT FROM to_jsonb(d)
  ) THEN RAISE EXCEPTION 'Existing MFA binding changed'; END IF;
  INSERT INTO public.auth_trusted_device(tenant_id,user_id,token_hash,trust_basis,expires_at)
  SELECT tenant_id,actor,repeat('b',64),'wechat_observed',now()+interval '1 day' FROM device_owner;
  BEGIN
    UPDATE public.auth_trusted_device SET assurance_level=2,trusted_at=now() WHERE token_hash=repeat('b',64);
    RAISE EXCEPTION 'Observation alone made device trusted';
  EXCEPTION WHEN check_violation THEN NULL;
  END;
  BEGIN
    UPDATE public.auth_trusted_device SET trust_basis='unknown_source' WHERE token_hash=repeat('b',64);
    RAISE EXCEPTION 'Unknown trust basis accepted';
  EXCEPTION WHEN check_violation THEN NULL;
  END;
  IF NOT EXISTS (SELECT FROM public.auth_trusted_device WHERE token_hash=repeat('b',64)
                 AND trust_basis='wechat_observed' AND assurance_level=1 AND trusted_at IS NULL) THEN
    RAISE EXCEPTION 'Observed device was lost or incorrectly trusted';
  END IF;
END $$;`
	testPostgresTenantRLSUpgrade(t, "000318_audit_log_tenant_rls.sql", "000319_wechat_observed_device.sql", seed, verify)
}
