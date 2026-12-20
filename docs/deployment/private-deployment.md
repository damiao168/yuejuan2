# 私有化部署说明

本文说明私有化部署的默认拓扑和可选组件。启动、升级及恢复步骤见[预生产部署手册](preproduction-runbook.md)。

## 默认 Compose 拓扑

```text
浏览器 / 桌面客户端 -> nginx -> web-admin / api-gateway
api-gateway -> PostgreSQL / Redis / MinIO
edugrade-worker -> PostgreSQL / MinIO / 内网 grading-agent
```

## 服务职责

- PostgreSQL 保存核心业务数据、登录会话、后台任务及其租约。
- Redis 为登录尝试、微信入口和公开学校名称查询提供跨实例限流，网关就绪检查报告 Redis 可用性。
- MinIO 保存答卷图片、PDF 和附件。
- Qdrant 通过 `vector-search` profile 显式启用。网关仅在配置 URL 后检查其健康，向量业务读写仍待接入。配置见 [Compose 可选向量服务](../../infra/docker-compose/README.md#可选向量服务)。

## 企业要求

- 支持内网部署、离线许可和本地模型。
- 支持 Docker Compose 起步，Kubernetes/Helm 企业化。
- 支持备份恢复、灰度更新、版本回滚和健康检查。
- EXE 更新包必须签名并校验。

## 首个管理员初始化

迁移完成后，生产环境不再启用固定密码默认账号。运维需要在受控终端设置强密码并执行一次 bootstrap：

```powershell
$env:EDUGRADE_BOOTSTRAP_USERNAME="platform_admin"
$env:EDUGRADE_BOOTSTRAP_DISPLAY_NAME="Platform Admin"
$env:EDUGRADE_BOOTSTRAP_PASSWORD="<set-a-strong-secret>"
go run ./cmd/api-gateway bootstrap-admin
```

Docker Compose 环境可使用同一组变量：

```powershell
docker compose --env-file infra/docker-compose/.env.example -f infra/docker-compose/docker-compose.yml run --rm api-gateway bootstrap-admin
```

bootstrap 默认目标是 `platform` 租户和 `platform_admin` 角色；如果已经存在 active 平台管理员，命令会拒绝覆盖。
