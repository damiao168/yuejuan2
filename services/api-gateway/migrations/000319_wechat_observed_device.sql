-- 微信扫码与密码登录共用设备记录。扫码只能提供一级观察证据，不能因此把设备标记为可信。
-- 保留既有来源、认证等级、有效期和撤销约束，不改写已存设备。
ALTER TABLE public.auth_trusted_device
  DROP CONSTRAINT auth_trusted_device_trust_basis_check,
  ADD CONSTRAINT auth_trusted_device_trust_basis_check CHECK (
    trust_basis IN ('password_observed', 'mfa', 'passkey', 'enterprise_idp')
    OR (trust_basis='wechat_observed' AND assurance_level=1 AND trusted_at IS NULL)
  );
