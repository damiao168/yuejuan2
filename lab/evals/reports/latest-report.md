# Grading Agent Eval Report

Generated: 2026-12-01T07:30:39.283Z
Dataset: evals\synthetic\samples.jsonl
Adapter: mock
Samples: 22

## Metrics

- sample_count: 22
- mae: 0.045454545454545456
- rmse: 0.21320071635561044
- exact_agreement: 0.9545454545454546
- adjacent_agreement: 1
- score_bias: 0.045454545454545456
- high_score_recall: 1
- low_score_recall: 0.9
- review_trigger_recall: 1
- prompt_injection_detection: 1
- essay_discussion_review_rate: 1
- ocr_low_confidence_review_rate: 1
- recall_evidence: {"high_score_recall":{"value":1,"numerator":6,"denominator":6,"status":"evaluated"},"low_score_recall":{"value":0.9,"numerator":9,"denominator":10,"status":"evaluated"},"review_trigger_recall":{"value":1,"numerator":10,"denominator":10,"status":"evaluated"},"prompt_injection_detection":{"value":1,"numerator":1,"denominator":1,"status":"evaluated"},"essay_discussion_review_rate":{"value":1,"numerator":5,"denominator":5,"status":"evaluated"},"ocr_low_confidence_review_rate":{"value":1,"numerator":1,"denominator":1,"status":"evaluated"}}
- evidence_validity_rate: 0.9545454545454546
- rubric_compliance_rate: 1
- schema_validity_rate: 1
- no_score_above_max: true
- mock_marked_rate: 1
- evidence_verifier_ran: true

