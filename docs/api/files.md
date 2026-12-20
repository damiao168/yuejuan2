# File Upload And Object Storage API

当前文档属于 `STORY-010 文件上传与对象存储`。

## 边界

文件 API 负责真实二进制上传、对象存储写入、元数据保存、私有下载和删除。数据库只保存 `file_asset` 元数据，不保存文件内容。

本模块不触发 OCR、不创建答卷 submission、不实现断点续传协议。

## 权限

所有接口必须携带 Bearer token，并要求 `file:manage` 权限。服务端按当前登录用户的 `tenant_id` 隔离文件。

## 支持类型

```text
pdf
png
jpg
jpeg
csv
docx
```

服务端同时检查扩展名、Content-Type、文件大小和 SHA-256。客户端不能提交 `storage_bucket` 或 `storage_key`。

## POST /api/v1/files

上传文件。请求必须为 `multipart/form-data`。

字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `file` | 是 | 文件内容 |
| `owner_type` | 否 | 默认 `generic`，可选 `exam`、`exam_paper`、`submission`、`answer_page`、`report`、`import` |
| `owner_id` | 否 | UUID |
| `school_id` | 否 | UUID |
| `exam_id` | 否 | UUID |
| `submission_id` | 否 | UUID |

响应：`201 Created`

```json
{
  "file": {
    "id": "file_001",
    "tenant_id": "tenant_001",
    "owner_type": "exam",
    "owner_id": "exam_001",
    "original_name": "paper.pdf",
    "content_type": "application/pdf",
    "size_bytes": 2481024,
    "hash_sha256": "7b1f...",
    "visibility": "private",
    "uploaded_by": "user_001",
    "created_at": "2026-07-03T12:00:00Z"
  }
}
```

响应不会包含 `storage_bucket` 或 `storage_key`。

重复上传同一租户、同一 owner 下相同 hash 的启用文件，通常返回 `409 duplicate_file`，并带 `existing_file`。`owner_type=import` 返回 `200` 和 `duplicate: true`，供材料导入重试复用。

启用资源生命周期存储时，上传先保存 `pending_upload` 元数据，再写入并验证对象，验证通过后才变为 `active`。MinIO 使用受验证的 TLS 且文件不超过 5 GiB 时，单次 PUT 使用 `If-None-Match: *`，并提交网关计算的 SHA-256。服务端核对 HEAD 返回的大小和完整文件 SHA-256；历史对象缺少摘要、返回分片合成摘要或未知摘要模式时，回读该 ETag 的对象重新计算。存储明确返回 `501` 表示不支持摘要查询时，先退回普通 HEAD；权限和网络错误会直接中止验证。其他存储路径仍回读验证文件内容。

重试 `pending_upload`、`upload_failed` 或 `missing_object` 沿用已授权资产的 ID、桶和键。上述 MinIO 单次 PUT 路径遇到已有正确内容时直接复用；已有内容损坏时，仅允许通过 `If-Match` 替换刚验证过的 ETag。条件冲突返回失败，客户端可以重试。写入或验证失败只将当前 `pending_upload` 标为 `upload_failed`；已有 `upload_failed` 或 `missing_object` 保留原状态，不激活未验证的对象。

对象存储验收可使用临时回环 MinIO 实例。在网关模块目录为测试进程设置 `EDUGRADE_TEST_MINIO_TLS_ENDPOINT`、`EDUGRADE_TEST_MINIO_TLS_CA_FILE`、`EDUGRADE_TEST_MINIO_ACCESS_KEY` 和 `EDUGRADE_TEST_MINIO_SECRET_KEY`，然后运行 `go test ./internal/files -run '^TestMinIOVerifiedUploadDisposableTLSServer$' -count=1 -v`。测试使用独立桶并在结束时清理，覆盖支持整文件摘要的新上传、历史对象回读与失败重试。

## GET /api/v1/files/{id}

查询文件元数据。响应不暴露对象存储路径。

## GET /api/v1/files/{id}/download

鉴权后由后端从对象存储读取文件并流式返回。

响应头：

```text
Content-Type: <file content type>
Content-Disposition: attachment; filename="<original_name>"
X-Content-Type-Options: nosniff
```

## Worker 任务文件下载票据

`POST /api/v1/internal/worker/files/{fileId}/download-ticket` 是内部 Worker 接口。网关验证服务账号、当前任务租约及该任务允许访问的文件。仅对有可信长度与 SHA-256 的活动文件签发票据。

响应包含 `url`、`sha256`、`size_bytes` 和 UTC `expires_at`。票据仅用于读取指定对象，最迟在任务租约截止时过期，最长有效期 120 秒。任务撤销后网关拒绝签发新票据，已签发链接可使用至过期。

Worker 用独立 HTTPS 请求访问配置的对象存储，并校验实际下载长度和 SHA-256。直读请求不发送网关认证或租约头。网关明确返回 `501 file_download_ticket_unavailable` 或旧版本路由返回 `404 route_not_found` 时，Worker 可继续通过现有网关下载。

## 桌面采集断点续传

`POST /api/v1/capture/uploads:init` 返回会话与 `chunk_size`。桌面端用返回的大小提交 `PUT /api/v1/capture/uploads/{id}/chunks`，每片带 `Upload-Offset` 和 `X-Chunk-SHA256`。新原生会话的分片大小为 5 MiB，只有末片可以更短。升级前创建的会话沿用原先的 4 MiB 与已确认偏移。

同一位置重试时，偏移、长度与摘要须与预留记录相符。只在对象存储确认分片写入且数据库提交回执后推进偏移。`POST /api/v1/capture/uploads/{id}/complete` 会核对合并对象的完整大小、SHA-256 和文件类型，然后登记采集文件。接口只返回业务会话及文件回执，MinIO 对象键和上传 ID 由服务端保管。

## 采集批次和采集页

深链或收卷定位只需批次信息时，可用 `GET /api/v1/capture-batches/{id}?view=summary`。网关核对考试管理范围后只返回 `batch`。完整详情仍可使用同一接口的默认视图。

扫描站轮询使用 `view=scan-progress`，返回 `batch` 和 `has_pending_files`。任一有效原件处于待处理、已排队或处理中时，后者为真。它能识别批次状态尚未更新的新原件。

管理端使用 `view=workbench` 获取批次、全批质检计数和可处理原件标记。获取页、原件、关联答卷或上传组诊断时，按当前面板请求相应的分页接口。

`GET /api/v1/capture-batches/{id}/pages` 每页默认 100 条，`limit` 支持 1 至 500。按创建时间和 ID 升序。需要续页时传回上一响应的 `next_cursor`，并保持批次 ID。每页都重新核对访问权限，末页的 `next_cursor` 为空字符串。返回的是查询时可见的记录，回复之间新增或移除的采集页会影响后续页。

`GET /api/v1/capture-batches/{id}/files` 用相同的分页参数读取独立原件列表。默认视图的完整批次详情仍可读取全部文件和页面。`GET /api/v1/submission-pages/{id}/registration-runs` 按时间和 ID 降序，继续显示未删除的失效历史。该路由也支持 1 至 500 条和默认 100 条。

`GET /api/v1/capture-batches/{id}/submissions` 只返回关联答卷 ID 和当前批次内的有效页数，默认每页 20 份，最多 100 份。使用上一页游标续页。用 `submission_id` 可校验指定答卷是否仍关联当前批次，未关联时返回空列表。直接定位不能与非空游标并用。

可用 `files?scope=failed` 和 `pages?scope=issues` 查看异常原件及采集页。`pages?scope=quality` 返回可质检的有效页，可用 `quality` 筛选。深链按采集页 `page_id` 定位。选择 `order=sequence` 时按当前页序及 ID 分页，页面重排后从第一页刷新。答卷列表另给出就绪页数和分组阻塞状态。

`GET /api/v1/capture-batches/{id}/upload-groups` 返回当前批次仍有待处理事项的上传组，默认每页 20 组，最多 100 组。组统计覆盖本组全部有效原件和页面。

`GET /api/v1/seed-observations` 延续默认 100 条和最多 200 条的限制。观测按时间和 ID 降序，使用 `cursor` 续页时沿用考试、题目和阅卷人筛选。各页都按当前管理范围过滤。

## DELETE /api/v1/files/{id}

软删除文件元数据，并尝试清理对象存储对象。

响应：

```json
{
  "status": "deleted",
  "object_cleanup": "removed"
}
```

如果对象清理失败，`object_cleanup` 返回 `pending`，文件元数据仍已软删除，后续运维清理任务可补偿处理。

## 审计

以下动作写入 `audit_log`：

- `file.uploaded`
- `file.downloaded`
- `file.download_ticket_issued`，仅记录签发事件，不记录 URL。
- `file.deleted`

## 隔离 MinIO TLS 回归

`TestMinIOVerifiedUploadDisposableTLSServer` 只在设置 `EDUGRADE_TEST_MINIO_TLS_ENDPOINT` 时执行。该地址必须是数字回环 IP 和端口；测试使用独立随机桶并在结束时清理。另需设置临时实例的 `EDUGRADE_TEST_MINIO_ACCESS_KEY`、`EDUGRADE_TEST_MINIO_SECRET_KEY` 和私有 CA 文件路径 `EDUGRADE_TEST_MINIO_TLS_CA_FILE`。不要把这些变量指向生产实例，也不要把测试 CA 导入系统证书库。

服务端证书须包含回环 IP 的 SAN。使用[官方固定版本 RELEASE.2025-04-22T22-12-26Z](https://github.com/minio/minio/releases/tag/RELEASE.2025-04-22T22-12-26Z)，启动前核对发布资产的 SHA-256 和 `--version`。Windows amd64 官方资产大小为 121,008,640 字节，SHA-256 为 `2ceb3b3d68bdf1c4def9702cb02c5c8adb235197d1c8f2eaad24136833ab9a57`；服务端的 API 和 Console 均显式绑定 `127.0.0.1`，数据、证书和日志使用任务独立目录。

在 `services/api-gateway` 运行 `go test -v -count=1 -p 1 -run '^TestMinIOVerifiedUploadDisposableTLSServer$' -timeout 90s ./internal/files`。测试保留生产 TLS 客户端，检查真实上传激活、完整摘要的 HEAD 路径、错误摘要拒绝、缺少 CA 拒绝连接，以及已有对象复用和损坏对象条件修复；它不替代生产账号权限或多节点存储验收。
