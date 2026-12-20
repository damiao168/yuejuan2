# Architecture Overview

本文描述仓库当前实现，不作为未来服务拆分清单。

## 运行拓扑

```text
Web Admin / Student Portal / Desktop Client
  -> services/api-gateway (Go modular monolith)
       -> internal domain modules
       -> PostgreSQL / Redis / MinIO / Observability
       -> Qdrant health check (optional, when configured)
       -> asynchronous worker tasks
            -> OCR Worker
            -> Page Processing Worker
            -> Image Quality Worker
            -> edugrade-worker -> grading-agent
            -> Math Verification Worker
            -> controlled AI runtimes
```

## 业务后端

`services/api-gateway` 是统一 HTTP 入口，也是当前核心业务应用运行时。认证、组织、考试、试卷、答卷、阅卷、复核、质量、成绩发布、申诉、报告、审计、AI 治理和数学理解等能力在 `services/api-gateway/internal/*` 内按领域模块化。

这些模块共享进程和基础设施，通过明确的 Store、Service、Handler 与路由边界协作；它们不是一组已经独立部署的网络微服务。

## 独立 Worker

`services/api-gateway/cmd/edugrade-worker` 与网关使用同一镜像，通过独立入口直接领取主观题任务。它将当前租约与冻结评分输入交给领域服务，在同一事务中提交建议分、完成回执与审计。阅卷 Agent 提供模型输出。

`services/ocr-worker`、`services/page-processing-worker`、`services/image-quality-worker` 和 `services/math-verification-worker` 承担其他异步或计算任务。独立进程便于隔离资源和按队列负载扩缩容。

## 数据与基础设施

- PostgreSQL 保存核心业务数据、登录会话、审计及 Worker 任务和租约。
- Redis 为登录尝试、微信入口和公开学校名称查询提供跨实例限流。学校助手的模型对话和托管聊天各按租户账号在网关副本间共享五路并发名额。可选的会话授权投影仍由 PostgreSQL 验证有效期、撤权和当前用户状态，默认关闭。网关探针报告 Redis 可用性。
- MinIO/S3 保存试卷、答卷图像、报告与附件。
- Qdrant 通过可选 `vector-search` profile 部署。显式配置 URL 后网关检查其健康状态。当前业务检索由 PostgreSQL 提供。[私有化部署说明](../../infra/docker-compose/README.md)
- Prometheus 和 Grafana 提供指标与运行监控。
- Docker Compose 用于私有化部署与本地集成。

## Web Admin 目录约定

- `apps/web-admin/src/pages/` 保留路由入口和页面装配。路由入口延续现有导出名称，领域逻辑和状态交给对应功能目录。
- `apps/web-admin/src/features/<domain>/` 保存领域页面、组件、状态和测试。跨领域需要复用的类型与原语放在共享层，避免两个领域互相导入。
- `apps/web-admin/src/components/common/` 用于可跨业务使用的展示组件。架构门禁沿用 TypeScript 路径解析，报告文件间的静态环路，并阻止整改过的五组领域重新出现双向值引用。

## 拆分原则

新增网络服务必须由独立扩缩容、故障域、安全边界、资源需求或发布生命周期等真实运行约束驱动。业务领域划分本身不是拆成微服务的充分理由。
