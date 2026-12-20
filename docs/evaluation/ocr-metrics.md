# OCR Metrics

## Required Report

Each OCR evaluation run must produce `output/ocr-evaluation/<run-id>/summary.json` and a human-readable markdown summary. The report must include engine name, engine version, model version, config hash, input bundle hash, preprocessing profile, hardware profile, average duration, P95 duration, failure rate, and review-trigger rate.

Collect measurements through the submitted OCR task path. Record the school-assigned multimodal model version, recognition time, and task completion time. Queueing, image download, provider latency, and result submission can be measured independently.

The [September 2026 local Paddle OCR report](local-ocr-performance-2026-09-01.md) records historical CPU inference measurements. Its ROI hit metric counted regions with non-empty recognized text. Current evaluations should use annotated spatial matching for region hit rate and mark missing labels as N/A. Synthetic pages cover the known test set. Assess handwriting and abnormal orientation using approved evaluation samples.

The worker claims one OCR task at a time so the heartbeat can renew its lease during recognition.

## Core Metrics

| Metric | Definition | Gate Type |
| --- | --- | --- |
| CER | Character error rate against ground truth text. | Lower is better; set by subject/category. |
| WER | Word or token error rate for English, numbers, and mixed text. | Lower is better. |
| Region hit rate | Percentage of expected regions with a matching OCR block. | Higher is better. |
| BBox IoU | Intersection over Union for matched regions. | Higher is better. |
| Page success rate | Pages with usable OCR output or correct review/failure routing. | Higher is better. |
| Blank-page false positive rate | Blank pages that produce normal OCR results. | Must be near zero. |
| Low-confidence recall | Risky samples routed to human review. | Prefer high recall over silent errors. |
| Failure rate | Worker/API/download/engine failures per processed task. | Must be explainable and bounded. |
| Average duration | Mean processing time per page and per submission. | Capacity planning input. |
| P95 duration | 95th percentile processing time. | Pilot throughput gate. |

## First Pilot Gates

These are initial guardrail gates, not marketing claims:

- Blank or unreadable pages must be failed or routed to review, not completed as normal text.
- Any category with unreliable OCR must remain behind human review.
- Low-confidence recall is more important than low review volume during the first pilot.
- The worker must record `model_version`, `config_hash`, `input_hash`, `duration_ms`, `worker_id`, and `preprocess_profile` for every completed task.
- No evaluation output may contain student identity fields unless the environment is explicitly authorized for identifiable data.

## Summary Schema

```json
{
  "run_id": "ocr-vision-sample",
  "engine": "multimodal-api",
  "engine_version": "vision-v1",
  "model_version": "school-vision-model-v1",
  "config_hash": "sha256:...",
  "input_bundle_hash": "sha256:...",
  "preprocess_profile": "default",
  "hardware": {"device": "cpu", "cpu": "example", "gpu": null},
  "metrics": {
    "cer": 0.0,
    "wer": 0.0,
    "region_hit_rate": 0.0,
    "bbox_iou": 0.0,
    "page_success_rate": 0.0,
    "blank_false_positive_rate": 0.0,
    "low_confidence_recall": 0.0,
    "failure_rate": 0.0,
    "average_duration_ms": 0,
    "p95_duration_ms": 0
  },
  "category_results": [],
  "review_required_categories": []
}
```
