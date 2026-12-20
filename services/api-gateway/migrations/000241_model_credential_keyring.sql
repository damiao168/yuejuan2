-- 存量密文继续使用原来的密钥和认证数据；升级期间旧进程写入的行也沿用此默认值。
ALTER TABLE managed_model_api_config
  ADD COLUMN encryption_key_id TEXT NOT NULL DEFAULT 'legacy-v1',
  ADD CONSTRAINT chk_managed_model_api_encryption_key_id
    CHECK (encryption_key_id ~ '^[a-z0-9][a-z0-9_-]{0,31}$');
