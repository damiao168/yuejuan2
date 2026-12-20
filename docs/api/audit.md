# Audit Log API

当前文档随 `STORY-028 Web 双评仲裁页面` 增补，并在 `STORY-032 Web 审计日志页面` 扩展筛选与导出能力，用于支持页面按真实后端 `audit_log` 显示关键操作记录。

## 边界

本接口提供只读审计查询能力：

- 按当前登录用户的 `tenant_id` 隔离数据。
- 支持按 action、actor、target_type、target_id、exam_id、ip_address、created_from、created_to 查询。
- 用于业务页面展示相关审计记录，也可作为后续 Web 审计日志页面的基础。

本接口不实现审计日志删除、修改、归档、不可篡改链或跨租户监管。`before_value` 与 `after_value` 只返回业务写入审计事件时真实提供的 JSON；既有事件未提供时为空。

## 权限

- `GET /api/v1/audit-logs` 要求 `audit:read`。
- 异步导出及兼容同步导出要求 `audit:export`，按当前租户或管理学校范围访问。

## 常规看图访问日志

`EDUGRADE_ROUTINE_IMAGE_ACCESS_LOG` 默认 `false`。开启后，网关对普通阅卷账号本人获派任务的单题切图、学生本人已发布答题切图和卷页的完整 `GET` 传输输出 `binary_resource_access` 结构化事件。字段包含 `tenant_id`、`actor_id`、`action`、`target_type`、`target_id`、`request_id` 和网关写入响应的 `bytes_sent`。该事件通过网关日志采集查询。

普通阅卷员本人获派任务上的冻结标准参考图也可写结构化访问日志。系统只在核验冻结材料、用途和来源后分流。参考图的审计归属使用当前阅卷任务和所属考试，题库复用时不会归入源考试。强审计额外记录具体冻结图片条目。

管理员调阅切图或原始整页、共区、盲投、匿名高分卷、通用文件下载和合规导出使用同步强审计。传输中断或访问日志写入失败时，网关也会尝试写强审计。`HEAD` 或命中条件缓存的 `304` 沿用原先的无正文处理。

对象正文传输不完整时，审计的 `after_value` 包含 `transfer_status: incomplete`、`bytes_written` 和 `expected_bytes`。对象读取错误、长度不符和响应写入故障按资源类别计入 `edugrade_binary_stream_errors_total`。已识别的客户端断开仍记录传输结果，但不计入故障指标。

应用只验证本地日志写入结果。部署方开启前需核验日志采集、访问权限和留存期，确认可按请求和操作者追溯。设回 `false` 并重启网关可恢复常规看图的强审计。

## GET /api/v1/audit-logs

查询审计日志。支持查询参数：

- `action`
- `actor_id`
- `target_type`
- `target_id`
- `exam_id`，匹配当前审计模型中 `target_id=exam_id` 的考试级事件
- `ip_address`
- `created_from`，RFC3339 或 `YYYY-MM-DD`
- `created_to`，RFC3339 或 `YYYY-MM-DD`
- `limit`，默认 50，最大 200

响应：

```json
{
  "audit_logs": [
    {
      "id": "audit-id",
      "tenant_id": "tenant-id",
      "actor_id": "user-id",
      "action": "arbitration.submitted",
      "target_type": "arbitration_task",
      "target_id": "task-id",
      "before_value": {},
      "after_value": {},
      "reason": "submit arbitration final score",
      "ip_address": "127.0.0.1",
      "user_agent": "browser",
      "request_id": "request-id",
      "created_at": "2026-07-06T08:00:00Z"
    }
  ]
}
```

## 异步 CSV 导出

管理端默认使用持久导出作业。三个入口均使用当前登录账号。

| 入口 | 响应 |
| --- | --- |
| `POST /api/v1/audit-log-exports` | 使用列表筛选参数及必填的 `Idempotency-Key`。返回 `202` 和作业元数据。相同范围、筛选条件及键复用首次创建的作业，首次下单时间作为导出截止上限。 |
| `GET /api/v1/audit-log-exports/{exportId}` | 返回 `export_id` 和 `status`。成功时提供 `file_id`、`download_url`、`sha256` 和 `row_count`。状态包括 `queued`、`running`、`succeeded`、`failed` 和 `expired`。 |
| `GET /api/v1/audit-log-exports/{exportId}/download` | 验证作业归属和当前范围后流式返回 CSV 和 `Content-Digest`。文件准备中返回 `409`，已过期返回 `410`。 |

每次作业最多扫描 100,000 条审计记录，文件上限为 256 MiB。文件发布后可在 24 小时内下载，超时后由后台分批清理。对象存储桶由部署程序准备。下载记录到 `audit.exported`，CSV 中保留水印、敏感字段脱敏和公式防护。

## POST /api/v1/audit-logs/export

导出审计日志 CSV。支持与列表接口相同的查询参数。响应头：

- `Content-Type: text/csv; charset=utf-8`
- `Content-Disposition: attachment; filename="audit-logs.csv"`
- `X-EduGrade-Watermark`

导出操作会写入一条 `audit.exported` 审计记录，目标类型为 `audit_log`。

兼容接口按筛选条件逐页读取，超过 10,000 条时返回 `413 audit_export_too_large`。管理端在旧网关缺少异步提交路由时使用该接口。每次成功的无键请求单独记一条导出审计；显式传入 `Idempotency-Key` 的客户端沿用收据重放，重放响应上限为 2 MiB。
