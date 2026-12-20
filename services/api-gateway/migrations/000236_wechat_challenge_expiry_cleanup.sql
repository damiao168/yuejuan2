-- 后台清理覆盖所有挑战状态；原 pending 部分索引不能支持已授权、失败和已消费记录的保留期扫描。
-- 过期时间与主键顺序与每批清理一致，避免同一过期时间下的扫描顺序漂移。
CREATE INDEX IF NOT EXISTS idx_auth_wechat_challenge_cleanup_expiry
  ON auth_wechat_login_challenge (expires_at, id);
