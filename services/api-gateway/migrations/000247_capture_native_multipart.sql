-- 历史续传仍从原分块表读取。只有带对象登记的新会话使用 MinIO 原生分片。
-- 分片确认与会话偏移同事务推进，登记上传 ID 和回收状态不会触发考试收卷投影。
CREATE TABLE capture_upload_multipart (
  tenant_id UUID NOT NULL,
  capture_upload_session_id UUID NOT NULL,
  storage_bucket TEXT NOT NULL,
  storage_key TEXT NOT NULL,
  storage_upload_id TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  cleanup_retry_after TIMESTAMPTZ,
  retired_at TIMESTAMPTZ,
  PRIMARY KEY (tenant_id, capture_upload_session_id),
  UNIQUE (storage_bucket, storage_key),
  FOREIGN KEY (tenant_id, capture_upload_session_id)
    REFERENCES capture_upload_session(tenant_id, id) ON DELETE CASCADE,
  CHECK (length(storage_bucket) BETWEEN 1 AND 63),
  CHECK (storage_key LIKE 'tenant/' || tenant_id::text || '/files/%' AND length(storage_key) <= 1024),
  CHECK (length(storage_upload_id) BETWEEN 1 AND 1024)
);

CREATE TABLE capture_upload_part (
  tenant_id UUID NOT NULL,
  capture_upload_session_id UUID NOT NULL,
  part_number INTEGER NOT NULL,
  offset_bytes BIGINT NOT NULL,
  size_bytes BIGINT NOT NULL,
  chunk_sha256 TEXT NOT NULL,
  etag TEXT,
  PRIMARY KEY (tenant_id, capture_upload_session_id, part_number),
  FOREIGN KEY (tenant_id, capture_upload_session_id)
    REFERENCES capture_upload_multipart(tenant_id, capture_upload_session_id) ON DELETE CASCADE,
  CHECK (part_number BETWEEN 1 AND 10000),
  CHECK (offset_bytes >= 0 AND size_bytes BETWEEN 1 AND 5242880),
  CHECK (chunk_sha256 ~ '^[0-9a-f]{64}$'),
  CHECK (length(btrim(etag)) BETWEEN 1 AND 256)
);

CREATE INDEX idx_capture_multipart_cleanup ON capture_upload_multipart (created_at, capture_upload_session_id)
  WHERE retired_at IS NULL;
CREATE INDEX idx_capture_upload_idle_cleanup ON capture_upload_session (updated_at, id)
  WHERE status IN ('uploading','finalizing');

ALTER TABLE capture_upload_multipart ENABLE ROW LEVEL SECURITY;
ALTER TABLE capture_upload_multipart FORCE ROW LEVEL SECURITY;
CREATE POLICY capture_upload_multipart_tenant ON capture_upload_multipart
  FOR ALL USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));
GRANT SELECT, INSERT ON capture_upload_multipart TO edugrade_tenant_runtime;
GRANT UPDATE (storage_upload_id, cleanup_retry_after, retired_at) ON capture_upload_multipart TO edugrade_tenant_runtime;

ALTER TABLE capture_upload_part ENABLE ROW LEVEL SECURITY;
ALTER TABLE capture_upload_part FORCE ROW LEVEL SECURITY;
CREATE POLICY capture_upload_part_tenant ON capture_upload_part
  FOR ALL USING (edugrade_tenant_matches(tenant_id)) WITH CHECK (edugrade_tenant_matches(tenant_id));
GRANT SELECT, INSERT, DELETE ON capture_upload_part TO edugrade_tenant_runtime;
GRANT UPDATE (etag) ON capture_upload_part TO edugrade_tenant_runtime;
