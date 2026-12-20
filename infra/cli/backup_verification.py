"""校验本地 v3 备份清单、文件和对象引用，供备份收尾与恢复前检查共用。"""

import hashlib
import json
import re
import stat
from dataclasses import dataclass
from fnmatch import fnmatchcase
from pathlib import Path


class BackupVerificationError(ValueError):
    """备份证据缺失、格式错误或与本地文件不一致。"""


@dataclass
class VerifiedBackup:
    manifest_path: Path
    postgres_path: Path
    minio_path: Path
    references_path: Path
    manifest: dict
    references: list[dict]
    file_evidence: dict[Path, tuple[int, str]]

    @property
    def file_count(self) -> int:
        return len(self.file_evidence)

    def report(self) -> dict:
        return {
            "valid": True,
            "manifest": str(self.manifest_path),
            "postgres_path": str(self.postgres_path),
            "minio_path": str(self.minio_path),
            "references_path": str(self.references_path),
            "format_version": 3,
            "source_environment": str(self.manifest.get("source_environment") or ""),
            "schema_version": str(self.manifest.get("schema_version") or ""),
            "file_count": self.file_count,
            "reference_count": len(self.references),
        }


def _inspect(path: Path):
    status = path.lstat()
    # Windows junction 等重解析点也可能指向备份目录之外。
    if stat.S_ISLNK(status.st_mode) or getattr(status, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT:
        raise BackupVerificationError("Backup paths must not contain symbolic links or reparse points.")
    return status


def _resolve_child(root: Path, relative: str, *, directory: bool = False) -> Path:
    # Windows 导出的清单使用反斜杠。本地路径统一检查两种分隔符下的绝对路径和父目录跳转。
    if not isinstance(relative, str) or not relative.strip() or relative.startswith(("/", "\\")):
        raise BackupVerificationError("Backup contains an unsafe path.")
    parts = relative.replace("\\", "/").split("/")
    if any(part == ".." or ":" in part or "\0" in part for part in parts):
        raise BackupVerificationError("Backup contains an unsafe path.")
    parts = [part for part in parts if part not in ("", ".")]
    if not parts:
        raise BackupVerificationError("Backup path escapes its root.")

    candidate = root
    expected_type = stat.S_ISDIR if directory else stat.S_ISREG
    try:
        for part in parts:
            candidate = candidate / part
            status = _inspect(candidate)
        candidate = candidate.resolve(strict=True)
    except (FileNotFoundError, NotADirectoryError):
        raise BackupVerificationError(f"Backup path is missing: {relative}") from None
    if not expected_type(status.st_mode):
        raise BackupVerificationError(f"Backup path is missing: {relative}")
    if candidate == root or not candidate.is_relative_to(root):
        raise BackupVerificationError("Backup path escapes its root.")
    return candidate


def _unique_fields(pairs):
    parsed = {}
    names = set()
    for field, value in pairs:
        # PowerShell 恢复入口仍会读取同一文件，避免大小写别名造成两种解析结果。
        name = field.casefold()
        if name in names:
            raise ValueError("duplicate JSON field")
        names.add(name)
        parsed[field] = value
    return parsed


def _read_document(path: Path, label: str) -> dict:
    try:
        document = json.loads(path.read_text(encoding="utf-8-sig"), object_pairs_hook=_unique_fields)
        if not isinstance(document, dict):
            raise TypeError("expected a JSON object")
    except (TypeError, ValueError, RecursionError):
        raise BackupVerificationError(f"{label} is invalid JSON: {path.name}") from None
    return document


def _matches(value, expected: str) -> bool:
    return isinstance(value, str) and value.casefold() == expected.casefold()


def _check_manifest(manifest: dict, expected_environment: str, expected_compose_project: str) -> None:
    if manifest.get("format_version") not in (3, "3"):
        raise BackupVerificationError(
            "Backup manifest version is unsupported: create a version 3 backup with maintenance and file-reference evidence."
        )
    required = ("created_at", "postgres_file", "minio_directory", "references_file")
    boundary = manifest.get("maintenance_boundary")
    if not all(manifest.get(field) for field in required) or not _matches(boundary, "compose-writers-stopped"):
        raise BackupVerificationError("Backup manifest is incomplete.")
    count = str(manifest.get("applied_migration_count", "")).strip()
    if not re.fullmatch(r"[+]?[0-9]{1,10}", count) or not 0 < int(count) <= 2**31 - 1:
        raise BackupVerificationError("Backup manifest must specify a positive applied migration count.")
    minio = manifest["minio_directory"]
    if not isinstance(minio, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]*", minio):
        raise BackupVerificationError("Backup object directory must be a safe single directory name.")
    bucket = manifest.get("source_bucket")
    if not isinstance(bucket, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.-]{1,61}[A-Za-z0-9]", bucket):
        raise BackupVerificationError("Backup source bucket is invalid.")
    if expected_environment and not _matches(manifest.get("source_environment"), expected_environment):
        raise BackupVerificationError("Backup source environment does not match ExpectedEnvironment.")
    if expected_compose_project and not _matches(manifest.get("compose_project"), expected_compose_project):
        raise BackupVerificationError("Backup Compose project does not match ExpectedComposeProject.")


def _file_evidence(root: Path, entries) -> dict[Path, tuple[int, str]]:
    if not isinstance(entries, list):
        raise BackupVerificationError("Backup manifest files must be an array.")
    listed = {}
    for entry in entries:
        if not isinstance(entry, dict):
            raise BackupVerificationError("Backup manifest file entry is invalid.")
        relative = entry.get("path")
        path = _resolve_child(root, relative)
        if path in listed:
            raise BackupVerificationError("Backup manifest contains duplicate files.")
        size = path.stat().st_size
        expected_size = entry.get("bytes")
        if type(expected_size) is not int or expected_size != size:
            raise BackupVerificationError(f"Backup file size mismatch: {relative}")
        expected_sha = entry.get("sha256")
        if not isinstance(expected_sha, str) or not re.fullmatch(r"[0-9A-Fa-f]{64}", expected_sha):
            raise BackupVerificationError(f"Backup file hash mismatch: {relative}")
        with path.open("rb") as file:
            sha = hashlib.file_digest(file, "sha256").hexdigest()
        if sha != expected_sha.lower():
            raise BackupVerificationError(f"Backup file hash mismatch: {relative}")
        listed[path] = (size, sha)
    return listed


def backup_files(root: Path):
    """遍历备份本地文件；镜像生成与离线核验都拒绝链接和特殊文件。"""
    pending = [root]
    while pending:
        for path in pending.pop().iterdir():
            mode = _inspect(path).st_mode
            if stat.S_ISDIR(mode):
                pending.append(path)
            elif stat.S_ISREG(mode):
                yield path
            else:
                raise BackupVerificationError("Backup contains files not covered by the manifest.")


def _check_file_coverage(root: Path, manifest_path: Path, listed: dict) -> None:
    for path in backup_files(root):
        if path != manifest_path and path not in listed:
            raise BackupVerificationError("Backup contains files not covered by the manifest.")


def _check_references(path: Path, minio: Path, bucket: str, listed: dict) -> list[dict]:
    document = _read_document(path, "Backup object references")
    if not _matches(document.get("scope"), "active-and-orphan-recovered"):
        raise BackupVerificationError("Backup object reference scope is invalid.")
    objects = document.get("objects")
    if not isinstance(objects, list):
        raise BackupVerificationError("Backup object references must be an array.")
    ids = set()
    for reference in objects:
        if not isinstance(reference, dict):
            raise BackupVerificationError("Backup object reference is invalid.")
        reference_id = reference.get("id")
        if not isinstance(reference_id, str) or not reference_id.strip():
            raise BackupVerificationError("Backup object reference must have an ID.")
        if reference_id.casefold() in ids:
            raise BackupVerificationError("Backup object references contain duplicate IDs.")
        ids.add(reference_id.casefold())
        if reference.get("storage_bucket") != bucket:
            raise BackupVerificationError("A database file reference points outside the backed-up bucket.")
        key = reference.get("storage_key")
        object_path = _resolve_child(minio, key)
        # S3 区分对象键大小写。即使 Windows 能打开别名，镜像恢复后也不会保留该别名。
        if object_path.relative_to(minio).as_posix() != key:
            raise BackupVerificationError(f"Backup path is missing: {key}")
        if object_path not in listed:
            raise BackupVerificationError("Backup contains files not covered by the manifest.")
        size, sha = listed[object_path]
        reference_size = reference.get("size_bytes")
        if type(reference_size) is not int or reference_size != size:
            raise BackupVerificationError(f"Referenced object size mismatch: {reference_id}")
        reference_sha = reference.get("hash_sha256")
        if not isinstance(reference_sha, str) or reference_sha.lower() != sha:
            raise BackupVerificationError(f"Referenced object hash mismatch: {reference_id}")
    return objects


def verify_backup(
    backup_directory: str | Path,
    *,
    expected_environment: str = "",
    expected_compose_project: str = "",
) -> VerifiedBackup:
    """读取稳定的本地备份目录并核对证据，供后续写入操作在变更前调用。"""
    root = Path(backup_directory).absolute()
    if not stat.S_ISDIR(_inspect(root).st_mode):
        raise BackupVerificationError("Backup directory is not a directory.")
    root = root.resolve(strict=True)
    manifests = [
        path for path in root.iterdir()
        if fnmatchcase(path.name.lower(), "manifest-*.json") and stat.S_ISREG(_inspect(path).st_mode)
    ]
    if len(manifests) != 1:
        raise BackupVerificationError("Backup must contain exactly one manifest-*.json file.")
    manifest_path = manifests[0]
    manifest = _read_document(manifest_path, "Backup manifest")
    _check_manifest(manifest, expected_environment, expected_compose_project)
    dump = _resolve_child(root, manifest["postgres_file"])
    minio = _resolve_child(root, manifest["minio_directory"], directory=True)
    references_path = _resolve_child(root, manifest["references_file"])
    # 恢复会镜像整个 MinIO 目录，数据库转储和引用文档必须留在目录之外。
    if dump == references_path or dump.is_relative_to(minio) or references_path.is_relative_to(minio):
        raise BackupVerificationError("PostgreSQL dump and references must be distinct files outside the MinIO directory.")

    listed = _file_evidence(root, manifest.get("files"))
    if dump not in listed or references_path not in listed:
        raise BackupVerificationError("PostgreSQL dump and references must be covered by the manifest.")
    _check_file_coverage(root, manifest_path, listed)
    references = _check_references(references_path, minio, manifest["source_bucket"], listed)
    return VerifiedBackup(manifest_path, dump, minio, references_path, manifest, references, listed)


def add_cli_arguments(parser) -> None:
    parser.add_argument("--backup-directory", required=True, type=Path)
    parser.add_argument("--expected-environment", default="")
    parser.add_argument("--expected-compose-project", default="")


def run_cli(parser, args) -> None:
    try:
        verified = verify_backup(
            args.backup_directory,
            expected_environment=args.expected_environment,
            expected_compose_project=args.expected_compose_project,
        )
    except (BackupVerificationError, OSError) as error:
        parser.exit(1, f"{error}\n")
    print(json.dumps(verified.report(), indent=2))
