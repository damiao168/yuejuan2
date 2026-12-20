# Answer Segmentation API

当前文档属于 `STORY-013 答题区域切分模块`。

## 边界

本模块读取和人工更正既有题块元数据。新题块通过考试采集批次配准流程生成。

该接口本身仍只管理元数据。OCR worker 现可复用原始页面像素坐标的 segment，在内存中裁剪后
识别，并将 bbox 平移回原始页面。配准/模板区域、待复核或被拒绝区域使对应页回退为整页 OCR；
它们不能与原始页面坐标混用。详见 [OCR API](ocr.md)。OCR 文本自动归题不属于本轮性能改动。

## 权限

所有接口必须携带 Bearer token，并要求 `segment:manage` 权限。服务端按当前登录用户的 `tenant_id` 隔离数据。

## POST /api/v1/submissions/{id}/segment-answers

旧写入口已退役。授权用户请求当前学校范围内的答卷时，会收到 `410 Gone`、错误码 `legacy_segment_generation_retired` 和 `Deprecation: true`。响应不写入题块，也不重放历史写入收据。

`Link` 指向答卷所属考试的 `/api/v1/exams/{examId}/capture-batches`，关系为 `successor-version`。调用方应从对应考试的采集批次发起采集，经配准和裁切生成题块。

部署方应覆盖现场采集时段检查网关请求计数。可按路由模板查询 `edugrade_http_requests_total`，上线前核对旧客户端的成功请求，上线后跟踪 `410` 以识别尚未迁移的调用方。

## GET /api/v1/submissions/{id}/answer-segments

列出 submission 下的 answer segments。

## PATCH /api/v1/answer-segments/{id}

人工修正 bbox、状态和备注。

请求：

```json
{
  "bbox": [11, 21, 101, 41],
  "status": "accepted",
  "review_notes": "aligned manually"
}
```

状态：

```text
generated
accepted
needs_manual_review
rejected
```

人工修正 bbox 后，`source` 会变为 `manual`，并记录 reviewer 和 reviewed_at。

## 审计

以下动作写入 `audit_log`：

- `segment.updated`

历史审计记录中的 `segment.generated` 来自旧写入口。
