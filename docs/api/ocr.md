# OCR Task API

## 边界

OCR Worker 通过网关调用学校授权的多模态 API。答卷 OCR 与数学识别使用学校分配的答题卡视觉模型。升级前已排队的试卷 OCR 和公式任务使用学校的试卷识别模型。

## 权限

管理接口要求 `ocr:manage` 权限。内部识别、任务启动和结果回写要求 Worker 服务身份及当前任务租约。服务端从认证身份或持久租约推导租户。

## 状态

```text
queued -> processing -> completed
queued -> failed
processing -> failed
```

提交结果前必须先启动任务。低置信度结果不会阻止保存，但会把任务标记为 `requires_human_review=true`。

## POST /api/v1/submissions/{id}/ocr-tasks

为已准备好的 submission 创建 OCR 任务。submission 必须处于 `ready_for_ocr`。

请求：

```json
{
  "engine": "multimodal-api",
  "engine_version": "vision-v1",
  "min_confidence": 0.8
}
```

响应：`201 Created`

```json
{
  "task": {
    "id": "ocr_task_001",
    "submission_id": "submission_001",
    "status": "queued",
    "engine": "multimodal-api",
    "engine_version": "vision-v1",
    "min_confidence": 0.8,
    "result_count": 0,
    "requires_human_review": false
  }
}
```

未 ready 的 submission 返回 `409 submission_not_ready_for_ocr`。

## GET /api/v1/submissions/{id}/ocr-tasks

列出 submission 下的 OCR 任务。

## GET /api/v1/ocr-tasks/{id}

查询 OCR 任务详情，完成后包含 `results`。

## POST /api/v1/ocr-tasks/{id}/start

worker 或调度器启动任务。仅 `queued` 任务可启动。

## POST /api/v1/ocr-tasks/{id}/results

worker 回写结构化 OCR 结果。仅 `processing` 任务可提交结果。

请求：

```json
{
  "results": [
    {
      "submission_page_id": "page_001",
      "text": "F = ma",
      "bbox": [120, 340, 680, 410],
      "confidence": 0.87,
      "source_image_file_id": "file_001"
    }
  ]
}
```

规则：

- `submission_page_id` 必须属于当前 task 的 submission。
- `bbox` 必须是 4 个数字。
- `confidence` 范围为 0 到 1。
- 结果保存时补写任务的 `ocr_engine` 和 `ocr_version`。
- 任一结果低于任务 `min_confidence` 时，任务标记 `requires_human_review=true`。

## POST /api/v1/ocr-tasks/{id}/fail

标记 OCR 任务失败。

请求：

```json
{
  "error_message": "worker timeout"
}
```

## 内部视觉识别

`POST /api/v1/internal/worker/tasks/{taskId}/ocr-vision` 接受文字、公式或公式区域识别请求。提交一张 PNG、JPEG 或 WebP 图像，原始文件上限为 12 MiB。调用者提交任务租约和图像，网关从租约确认学校和允许的操作。服务返回结果、模型版本和配置版本。任务执行期间配置变更时，应中止本次尝试并重新领取。

## 审计

以下动作写入 `audit_log`：

- `ocr.task_created`
- `ocr.task_started`
- `ocr.task_completed`
- `ocr.task_failed`

## STORY-049 Real OCR Worker Updates

`STORY-049` adds a real worker-facing OCR loop. The API Gateway still owns authentication, authorization, tenant isolation, audit logging, task state, and result persistence. The Python worker only uses controlled HTTP APIs and does not write the database directly.

### GET /api/v1/ocr-tasks/pending?limit=5

Returns queued OCR tasks for the current tenant, ordered by creation time. The endpoint requires `ocr:manage`.

Response:

```json
{
  "tasks": [
    {
      "id": "ocr_task_001",
      "submission_id": "submission_001",
      "status": "queued",
      "engine": "multimodal-api",
      "engine_version": "vision-v1",
      "min_confidence": 0.8,
      "attempt_count": 0
    }
  ]
}
```

### GET /api/v1/ocr-tasks/{id}/input

Returns the minimum input needed by an OCR worker. The response intentionally excludes student identity fields such as candidate number and student name.

Response:

```json
{
  "task": {
    "id": "ocr_task_001",
    "submission_id": "submission_001",
    "status": "processing"
  },
  "pages": [
    {
      "id": "page_001",
      "file_asset_id": "file_001",
      "page_no": 1,
      "status": "uploaded",
      "download_url": "/api/v1/files/file_001/download"
      ,"regions": [
        {"answer_segment_id":"segment_001","question_id":"question_001","question_no":"Q1","question_type":"text","bbox":[120,340,680,410],"submission_page_id":"page_001"}
      ]
    }
  ]
}
```

`regions` 是可选的、按 `answer_segment` 生成的答题区域。存在合法区域时，worker
下载、解码页面各一次并逐区域 OCR，再把 crop-local bbox 平移回 page-global 坐标；旧任务、
`paper_import_job` 或没有区域的页面继续整页 OCR。区域越界、空区域或非法数字会使
任务 fail-closed，不会静默产生错误证据。响应不包含学生姓名、准考证号或答案全文。

ROI 仅适用于原始页面像素坐标。只要一页有配准/模板坐标区域或待复核、被拒绝区域，
该页整体回退到整页 OCR，防止混合坐标空间或遗漏部分答案。配准后的 `pixel_bbox`
属于 `registered_file_asset_id`，不能直接用于裁剪本接口返回的原始 `file_asset_id`。
小数 bbox 向外取整裁剪，结果平移使用实际整数裁剪起点，保持证据像素一致。

## Multimodal OCR provider

答卷 OCR 由平台为学校分配的多模态模型执行。Worker 使用任务租约请求识别，由网关确定学校和模型。任务中的旧引擎标记继续兼容，完成记录包含实际模型版本。模型不可用时按任务原有错误路径处理，教师仍可核对原图。

[Paddle OCR 实测记录](../evaluation/local-ocr-performance-2026-09-01.md)对应退役前的本地模型和测试集。当前模型的质量和容量需要独立测量。

### POST /api/v1/ocr-tasks/{id}/results metadata

`bbox` is fixed as `[x, y, width, height]`. `x` and `y` must be non-negative; `width` and `height` must be positive.

Worker result requests may include:

```json
{
  "worker_id": "ocr-worker-1",
  "model_version": "school-vision-model-v1",
  "config_hash": "sha256:...",
  "input_hash": "sha256:...",
  "duration_ms": 1532,
  "preprocess_profile": "default",
  "results": [
    {
      "submission_page_id": "page_001",
      "text": "F = ma",
      "bbox": [120, 340, 680, 410],
      "confidence": 0.87
    }
  ]
}
```

Low-confidence results are persisted and marked for human review by the existing OCR quality gate. Empty OCR output should be reported through `POST /api/v1/ocr-tasks/{id}/fail` with a stable error message such as `empty_ocr_result`.
