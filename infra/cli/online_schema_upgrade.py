"""核对已演练的数据库在线扩展及其本地镜像。"""

import json
from pathlib import Path
import re
import subprocess


EXPANSIONS = Path(__file__).resolve().parents[2] / "contracts/architecture/postgres-online-expansions.json"
SCHEMA = re.compile(r"[0-9]{6}")
IMAGE = re.compile(r"[a-z0-9][a-z0-9._:/-]*@(sha256:[0-9a-f]{64})")
IMAGE_ROLES = ("migration", "bridge", "candidate")


class OnlineUpgradeError(Exception):
    pass


def unique_object(pairs):
    # 遇到重复键直接拒绝，避免解析器悄悄用后一个值覆盖已审核的摘要。
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError("Duplicate JSON key")
    return fields


def adjacent_versions(source, target):
    return (isinstance(source, str) and isinstance(target, str)
            and SCHEMA.fullmatch(source) and SCHEMA.fullmatch(target) and int(target) == int(source) + 1)


def validate_expansion(entry):
    try:
        if not isinstance(entry, dict) or set(entry) != {"source", "target", "migration", "images", "rehearsal"}:
            raise ValueError
        source, target = entry["source"], entry["target"]
        if not adjacent_versions(source, target):
            raise ValueError
        migration = entry["migration"]
        images = entry["images"]
        rehearsal = entry["rehearsal"]
        if not isinstance(migration, dict) or set(migration) != {"filename", "sha256"}:
            raise ValueError
        if not re.fullmatch(fr"{target}_[a-zA-Z0-9_]+\.sql", migration["filename"]):
            raise ValueError
        if not re.fullmatch(r"[0-9a-f]{64}", migration["sha256"]):
            raise ValueError
        if not isinstance(rehearsal, str) or not rehearsal.strip() or not rehearsal.isprintable():
            raise ValueError
        if not isinstance(images, dict) or set(images) != set(IMAGE_ROLES):
            raise ValueError
        references = [IMAGE.fullmatch(images[role]) for role in IMAGE_ROLES]
        if not all(references) or len({reference.group(1) for reference in references}) != len(references):
            raise ValueError
    except (TypeError, ValueError):
        raise OnlineUpgradeError("An online expansion approval requires adjacent versions, an exact SQL hash, "
                                 "three distinct immutable image digests and rehearsal evidence.") from None
    return source, target


def approved_expansion(source, target):
    if not adjacent_versions(source, target):
        raise OnlineUpgradeError("An online expansion must move between two adjacent schema versions.")
    try:
        contract = json.loads(EXPANSIONS.read_text(encoding="utf-8"), object_pairs_hook=unique_object)
        if not isinstance(contract, dict) or set(contract) != {"expansions"} or not isinstance(contract["expansions"], list):
            raise ValueError
    except (OSError, ValueError):
        raise OnlineUpgradeError("The reviewed online expansion contract could not be read.") from None

    approvals = {}
    for entry in contract["expansions"]:
        transition = validate_expansion(entry)
        if transition in approvals:
            raise OnlineUpgradeError("The online expansion contract contains conflicting approvals for a transition.")
        approvals[transition] = entry
    if (source, target) not in approvals:
        # 启动门禁只检查版本。没有旧版本读写和回退演练的迁移必须走停机升级。
        raise OnlineUpgradeError(f"Schema {source} to {target} has no reviewed online expansion. Use the maintenance upgrade.")
    return approvals[source, target]


def run_image_probe(image, binary, arguments, failure):
    # 镜像入口只用于读取内嵌清单或验证版本，不接入部署网络、挂载或数据库。
    command = ("docker", "run", "--rm", "--pull=never", "--network", "none", "--read-only", "--no-healthcheck",
               "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--entrypoint", binary,
               image, *arguments)
    try:
        result = subprocess.run(command, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                encoding="utf-8", timeout=30, check=False)
    except (OSError, UnicodeError, subprocess.TimeoutExpired):
        raise OnlineUpgradeError(failure) from None
    if result.returncode:
        raise OnlineUpgradeError(failure)
    return result.stdout


def check_rollout(source, target):
    entry = approved_expansion(source, target)
    images = entry["images"]
    output = run_image_probe(images["migration"], "db-migrate", ("--schema-receipt",),
                             "The approved local migration image could not report its embedded SQL identity.")
    try:
        receipt = json.loads(output, object_pairs_hook=unique_object)
    except ValueError:
        raise OnlineUpgradeError("The migration image did not return a valid SQL identity.") from None
    if receipt != entry["migration"]:
        raise OnlineUpgradeError("The embedded migration filename or SHA-256 differs from the reviewed online expansion.")

    # 桥接必须能在扩展后重启才能回退。候选也覆盖源版本，避免迁移前启动和探活失败。
    for role in ("bridge", "candidate"):
        for binary in ("api-gateway", "edugrade-worker"):
            for version in (source, target):
                run_image_probe(images[role], binary, ("--check-schema-version", version),
                                f"The approved local {role} {binary} image could not attest schema {version}.")
    return entry


def add_cli_arguments(parser):
    parser.add_argument("--source", required=True, help="当前数据库迁移版本")
    parser.add_argument("--target", required=True, help="目标数据库迁移版本")


def run_cli(parser, arguments):
    try:
        entry = check_rollout(arguments.source, arguments.target)
    except OnlineUpgradeError as error:
        parser.exit(1, f"{error}\n")
    print(f"Reviewed online expansion images accept schemas {arguments.source} and {arguments.target}.")
    for role in IMAGE_ROLES:
        print(f"{role} image {entry['images'][role]}")
    print(f"Reviewed rehearsal {entry['rehearsal']}")
