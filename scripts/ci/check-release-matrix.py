"""核对主 Compose 及生产 Dockerfile 是否全部走镜像发布流水线。"""

import json
import re
import subprocess
from pathlib import Path, PurePosixPath

import yaml

ROOT = Path(__file__).resolve().parents[2]
COMPOSE = ROOT / "infra/docker-compose/docker-compose.yml"
WORKFLOW = ROOT / ".github/workflows/release-images.yml"
RELEASE_ACTION = "./.github/actions/build-release-image"
MATRIX_INPUTS = {
    "name": "${{ matrix.name }}",
    "dockerfile": "${{ matrix.dockerfile }}",
    "target": "${{ matrix.target || '' }}",
    "locks": "${{ matrix.locks }}",
}
# 仅隔离测试栈使用这些文件。仍须检查同目录下以后新增的 Dockerfile。
TEST_DOCKERFILES = {
    "services/api-gateway/tools/story056-postgres-e2e/Dockerfile",
    "services/api-gateway/tools/story056-real-worker-e2e/Dockerfile",
    "tests/e2e/Dockerfile.story060",
}
FROM = re.compile(
    r"^[ \t]*FROM[ \t]+(?:--platform=\S+[ \t]+)?\S+(?:[ \t]+AS[ \t]+(\S+))?",
    re.IGNORECASE | re.MULTILINE,
)


def command(*args):
    return subprocess.check_output(args, cwd=ROOT, encoding="utf-8")


def dockerfiles_in_repository():
    paths = command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard").split("\0")
    return {
        path for path in paths
        if re.fullmatch(r"Dockerfile(?:\..+)?|.+\.Dockerfile", PurePosixPath(path).name)
        and (ROOT / path).is_file()
    }


def target_stage(dockerfile, target=""):
    # Compose 省略 target 时选末阶段，发布可以显式写出同一阶段。
    stages = FROM.findall((ROOT / dockerfile).read_text(encoding="utf-8"))
    if not stages or (target and target not in stages):
        raise ValueError(f"Invalid target {target!r} for {dockerfile}")
    return target or stages[-1]


def release_entries(jobs):
    matrix = jobs["build-scan-sign"]
    calls = [step for step in matrix["steps"] if step.get("uses") == RELEASE_ACTION]
    if len(calls) != 1 or calls[0]["with"] != MATRIX_INPUTS:
        raise ValueError("The release matrix must pass each row to the shared image action")

    entries = list(matrix["strategy"]["matrix"]["include"])
    # 可选派生镜像须等候基底发布，放在独立作业中，同时复用同一镜像发布 action。
    for name, job in jobs.items():
        if name != "build-scan-sign":
            entries.extend(
                step["with"] for step in job.get("steps", []) if step.get("uses") == RELEASE_ACTION
            )
    return entries


def check_release_matrix():
    compose = json.loads(command(
        "docker", "compose", "--env-file", str(COMPOSE.parent / ".env.example"), "-f", str(COMPOSE),
        "--profile", "*", "config", "--no-path-resolution", "--format", "json",
    ))
    workflow = yaml.safe_load(WORKFLOW.read_text(encoding="utf-8"))
    entries = release_entries(workflow["jobs"])
    released = {}
    for entry in entries:
        name, dockerfile = entry["name"], entry["dockerfile"]
        if name in released:
            raise ValueError(f"Duplicate release image name: {name}")
        if dockerfile in TEST_DOCKERFILES:
            raise ValueError(f"Isolated test image {dockerfile} cannot be published as a release")
        released[name] = (dockerfile, target_stage(dockerfile, entry.get("target", "")))

    errors = []
    for name, service in compose["services"].items():
        if "build" not in service:
            continue
        build = service["build"]
        context = (COMPOSE.parent / build["context"]).resolve()
        dockerfile = (context / build.get("dockerfile", "Dockerfile")).relative_to(ROOT).as_posix()
        target = target_stage(dockerfile, build.get("target", ""))
        release_name = name
        if name == "edugrade-worker":
            # 相同镜像的两个入口共用签名和 SBOM。Worker 改用不同构建或标签时必须独立纳入矩阵。
            gateway = compose["services"]["api-gateway"]
            if (service.get("image") == gateway.get("image") and build == gateway.get("build")
                    and service.get("entrypoint") == ["edugrade-worker"]):
                release_name = "api-gateway"
        if name == "document-ai-service":
            # 文档服务只更换 Python 入口。基础镜像、构建参数或标签不同时不能沿用评分镜像的发布证明。
            grading = compose["services"]["grading-agent"]
            if (service.get("image") and service["image"] == grading.get("image")
                    and build == grading.get("build") and service.get("entrypoint") is None
                    and service.get("command") == ["python", "-m", "grading_agent.document_ai_service"]):
                release_name = "grading-agent"
        if context != ROOT or released.get(release_name) != (dockerfile, target):
            errors.append(f"Compose build {name}: expected release entry {dockerfile} target={target or '(default)'}")

    production = dockerfiles_in_repository() - TEST_DOCKERFILES
    published = {dockerfile for dockerfile, _ in released.values()}
    errors.extend(f"Production Dockerfile missing from release: {path}" for path in sorted(production - published))
    errors.extend(f"Release Dockerfile absent from repository: {path}" for path in sorted(published - production))
    if errors:
        raise ValueError("\n".join(errors))
    print(f"Release check passed for {len(released)} images from {len(production)} production Dockerfiles.")


if __name__ == "__main__":
    try:
        check_release_matrix()
    except (KeyError, OSError, TypeError, ValueError, subprocess.CalledProcessError, yaml.YAMLError) as exc:
        raise SystemExit(f"Release check failed: {exc}") from None
