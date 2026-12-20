"""EduGrade Compose 跨平台运维入口。"""

import argparse
import runpy
from pathlib import Path

import backup_verification
import compose_preflight
import deployment_backup
import deployment_init
import deployment_restore
import deployment_restore_primary
import deployment_smoke
import online_schema_upgrade


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    # Windows 包装和 Linux CLI 复用 Compose 的 TLS 实现，轮换工具也依赖该实现。
    tls_source = Path(__file__).resolve().parent.parent / "docker-compose/scripts/ensure-internal-tls.py"
    tls = runpy.run_path(str(tls_source))
    tls_parser = commands.add_parser("tls", help="检查内部 TLS，可按需生成本地开发证书")
    tls["add_cli_arguments"](tls_parser)
    preflight_parser = commands.add_parser("preflight", help="检查部署配置、Docker 和应用基础镜像缓存")
    compose_preflight.add_cli_arguments(preflight_parser)
    init_parser = commands.add_parser("init", help="初始化或升级 Compose 部署")
    deployment_init.add_cli_arguments(init_parser)
    rollout_parser = commands.add_parser("schema-rollout-check", help="核对已演练的数据库在线扩展镜像")
    online_schema_upgrade.add_cli_arguments(rollout_parser)
    smoke_parser = commands.add_parser("smoke", help="检查健康入口和可选的认证会话")
    deployment_smoke.add_cli_arguments(smoke_parser)
    backup_verify_parser = commands.add_parser("verify-backup", help="离线核对 v3 备份清单和对象引用")
    backup_verification.add_cli_arguments(backup_verify_parser)
    backup_parser = commands.add_parser("backup", help="导出 Compose 部署的数据库与对象")
    deployment_backup.add_cli_arguments(backup_parser)
    drill_parser = commands.add_parser("restore-drill", help="在新建库和桶验证备份恢复")
    deployment_restore.add_cli_arguments(drill_parser)
    restore_parser = commands.add_parser("restore", help="将备份恢复到指定的新库和新桶并保留数据")
    deployment_restore.add_manual_cli_arguments(restore_parser)
    primary_parser = commands.add_parser("restore-primary", help="主库与主桶共用恢复候选入口，待实际联测")
    deployment_restore_primary.add_cli_arguments(primary_parser)
    arguments = parser.parse_args()
    if arguments.command == "preflight":
        compose_preflight.run_cli(preflight_parser, arguments)
    elif arguments.command == "init":
        deployment_init.run_cli(init_parser, arguments, tls)
    elif arguments.command == "schema-rollout-check":
        online_schema_upgrade.run_cli(rollout_parser, arguments)
    elif arguments.command == "smoke":
        deployment_smoke.run_cli(smoke_parser, arguments)
    elif arguments.command == "verify-backup":
        backup_verification.run_cli(backup_verify_parser, arguments)
    elif arguments.command == "backup":
        deployment_backup.run_cli(backup_parser, arguments)
    elif arguments.command == "restore-drill":
        deployment_restore.run_cli(drill_parser, arguments)
    elif arguments.command == "restore":
        deployment_restore.run_cli(restore_parser, arguments, manual=True)
    elif arguments.command == "restore-primary":
        deployment_restore_primary.run_cli(primary_parser, arguments)
    else:
        tls["run_cli"](tls_parser, arguments)


if __name__ == "__main__":
    main()
