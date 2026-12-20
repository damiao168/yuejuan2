# AI grading protocol usage and V1 retirement

Status: inventory and measurement in place; V1 retirement is not approved.

## Runtime inventory

| Entry | Current contract path | Where selected |
| --- | --- | --- |
| `POST /api/v1/answer-segments/{id}/subjective-ai-grade` | V3 `/grading/grade-image-v3` for a bound image input version. Other inputs use V2 `/grading/grade-v2` when eligible, or V1 `/grading/grade`. | `subjective/handlers_grade.go` → `buildAdapterInput` |
| Subjective grading batch worker | Same selection as synchronous grading | `subjective/handlers_worker.go` `ExecuteWorker` → `buildAdapterInput`; exposed at `POST /api/v1/internal/subjective-grading/runs/{runId}/execute` |
| Scoring coordinator and image comparison | V3 `/grading/observe-image-v3` freezes student observations. V3 comparison uses the model roles selected by the frozen grading plan. | `server/module_grading.go`, `subjective/image_coordinator.go`, `subjective/image_panel_execution.go` |
| Examination grading-plan probe | V3 `/grading/probe-image-v3` | `POST /api/v1/exams/{examId}/grading-ai-plan/probe` → `ProbeExamImageModel` |
| Separate experimental panel library | Calls its bound adapter. Mathematics requires a V2-capable binding, verified evidence and an active crop. | `subjective/panel_orchestrator.go` and `subjective/math_grading.go`. Production V3 model roles use the image comparison path above. |
| Grading agent HTTP server | Serves V1, V2, and V3 observation, grading and probe endpoints behind service authentication. | `ai-services/grading_agent/server.py` |

The gateway builds a V1 HTTP adapter whenever real AI service is configured. It builds a V2 adapter when `EDUGRADE_MATH_GRADING_V2_ENABLED=true`. V2 requires mathematics, a verified effective math artifact and a matching active crop. Other subjects may use V1 or image V3 according to the frozen input. Both checked-in `.env.example` and the main Compose configuration default the V2 flag to `false`. `app.py` dispatches V2 through `ProductionMathV2Application` in `app_v2.py` and owns the applications used by the live grading endpoints. See the [V2 production contract](../../contracts/grading-agent/v2/contract.json) and [V3 observation contract](../../contracts/grading-agent/v3/README.md).

The standalone subjective grading worker calls the gateway's internal execute endpoint. Its completion and failure callbacks carry run results. The gateway selects and validates the contract, including image-plan execution for bound image inputs. Historical V1 and V2 result parsing requires a separate check before retiring V1 inference.

The V3 contract includes schemas and shared Go and Python fixtures for observation and grading. The grading response carries criterion decisions and student evidence. The gateway applies the frozen rubric to produce a suggestion for teacher review. V3 observation and grading prompts are versioned in the deployment prompt directory and verified on startup. Custom prompt directories require the V3 assets and the corresponding manifest entries. [V3 protocol](../../contracts/grading-agent/v3/README.md)

Go, Python and Lab use definitions generated from [grading taxonomy](../../contracts/grading-agent/taxonomy.json). The gateway translates legacy subject aliases before sending requests. Lab keeps its offline subject aliases, computer science datasets and mock-only flag. V1 and V2 each keep their own response flag set. After editing the taxonomy, regenerate with `node scripts/sync-grading-contracts.mjs` and reconcile the published JSON Schema enums. CI checks the schemas and generated files.

## Test coverage and known gaps

- Go adapter tests cover V1 `/grading/grade`, V2 `/grading/grade-v2`, contract rejection, and the opt-in real local V1 agent test in `adapter_http_real_e2e_test.go`.
- Python tests cover each HTTP route in `test_http.py` and `test_math_v2_production.py`.
- Story-060 Compose E2E starts the standalone worker and agent but does not set `EDUGRADE_MATH_GRADING_V2_ENABLED`; it exercises the V1 path. The browser `subjective-command-recovery.spec.ts` mocks batch command recovery and does not prove a live V2 inference.
- A production-like worker E2E with the V2 flag enabled, verified math evidence, and real `/grading/grade-v2` traffic is still required before retiring V1. Non-math production entry points require a V2 contract and migration plan first.

## Measurement

The gateway exports `edugrade_ai_grading_requests_total{ai_contract_version="v1|v2|v3",outcome="success|error"}` with both outcomes initialized to zero for each version. Each series counts one **logical grading HTTP call** after any retries and final response validation. For V3, this counts image grading attempts only. Probes, standalone image observation, and failures before the grading request is sent are outside the metric. Verify adapter bindings, ingress and service access logs before concluding that V1 traffic has stopped.

Example release-window queries (choose the actual release duration):

```promql
sum by (ai_contract_version) (increase(edugrade_ai_grading_requests_total[7d]))
sum by (ai_contract_version, outcome) (increase(edugrade_ai_grading_requests_total[7d]))
```

The only dynamic observation is the count. Version and outcome labels are fixed, with no tenant, student, answer, request, model, or endpoint identifiers.

## Retirement gates

1. Give every production scoring entry a validated successor with the relevant subject, material and policy coverage. Keep server-owned score settlement and teacher review behavior.
2. Run synchronous and standalone-worker E2E against each successor with real agent transport. Verify retry, failure, completion and historical result reads.
3. Confirm the gateway V1 success and error counters stay at zero **increase** across consecutive releases with reliable scraping and no monitoring gaps. Check direct agent ingress separately.
4. Confirm persisted V1 grades, runs, and worker result envelopes remain readable without the V1 inference runtime. Keep historical schema/record readers if needed.
5. Only then remove live V1 route, V1 adapter and inference code in a separate change, with a rollback plan and a release observation window.

The V2 flag defaults off, V2 covers eligible mathematics, and V3 requires a frozen image input. Keep V1 active until the retirement tests and traffic checks above pass.
