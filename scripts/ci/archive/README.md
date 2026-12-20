# 历史 CI 检查脚本

| 历史检查 | 当前验收入口 |
| --- | --- |
| [STORY-049 OCR Worker](check-story049-ocr-worker.mjs) | Compose 配置作业检查 [OCR 启用范围](../../check-ocr-worker-capability.mjs)。Go 测试核对系统能力响应，Python Worker 测试核对答卷内容到识别结果的传递。 |
| [STORY-052 生产部署](check-story052-production-deployment.mjs) | `compose-config` 验证[实际部署配置](../../check-production-deployment.mjs)并运行预检和恢复行为回归。`go-postgres` 验证嵌入迁移、摘要、基线和锁。 |
| [STORY-053 管理端工作台](check-story053-product-shell.mjs) | `go-unit` 和 `go-postgres` 验证人员管理与学校边界。`web-unit` 和 `web-e2e-mocked` 验证角色工作台、首次初始化及考试导航。 |
| [STORY-057 AI 阅卷契约](check-story057-grading-contract.mjs) | 工作流静态检查验证 [v1/v2/v3 阅卷协议](../../check-grading-agent-contract.mjs)、版本化样例和提示词摘要。 |
| [STORY-061 模型评测](check-story061-model-evaluation-ui.mjs) | `web-unit` 验证请求与界面，`go-unit` 验证路由权限、跨校隔离和冻结行为，`web-static` 核对 OpenAPI 路由例外清单。 |
| [STORY-063 主观题编排](check-story063-subjective-grading.mjs) | `go-unit`、`go-postgres` 和 Web 回归验证批次、租约与回执。Compose 校验 [Go Worker 接线](../../check-subjective-worker-capability.mjs) 并验证独立入口，`real-system-e2e` 验证 Go 消费者和 PostgreSQL 落库，`workflow-static` 运行[冒烟行为回归](../../../infra/docker-compose/scripts/tests/subjective-smoke.tests.ps1)。 |

归档脚本保留迁移前的历史断言。旧 `npm run check:story...` 入口调用当前能力检查或定向 Web 测试。完整门禁仍由上表所列 CI 作业执行。
