# Infra

私有化部署与运维目录。

当前已提供 Docker Compose 本地私有化演示配置，见：

- `infra/docker-compose/docker-compose.yml`
- `infra/docker-compose/.env.example`
- `infra/docker-compose/README.md`
- `infra/docker-compose/scripts/init.ps1`
- `infra/docker-compose/scripts/init.sh`
- `infra/docker-compose/scripts/backup.ps1`
- `infra/docker-compose/scripts/restore.ps1`

Windows 和 Linux 初始化包装调用同一个 [Python 运维入口](cli/edugrade_ops.py)。首次安装和升级见[部署手册](../docs/deployment/preproduction-runbook.md#5-首次初始化)。

Kubernetes、Helm 和更完整监控仍作为企业化部署预留，后续按 Story 推进。
