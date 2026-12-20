"""确认共用签名的前提是实际发布同一镜像，且只切换到指定入口。"""

import copy
import importlib.util
import json
import unittest
from pathlib import Path
from unittest.mock import patch

FILE = Path(__file__).resolve().parents[2] / "scripts/ci/check-release-matrix.py"
SPEC = importlib.util.spec_from_file_location("release_matrix", FILE)
matrix = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(matrix)


class ReleaseMatrixTests(unittest.TestCase):
    def check(self, **changes):
        build = {"context": "../..", "dockerfile": "ai-services/Dockerfile",
                 "args": {"AI_PYTHON_IMAGE": "fixture:base"}}
        grade = {"image": "fixture:grading", "build": build}
        doc = {**copy.deepcopy(grade), "command": ["python", "-m", "grading_agent.document_ai_service"], **changes}
        services = {"grading-agent": grade, "document-ai-service": doc}
        entries = [{"name": "grading-agent", "dockerfile": build["dockerfile"]}]
        with (
            patch.object(matrix, "command", return_value=json.dumps({"services": services})),
            patch.object(matrix, "release_entries", return_value=entries),
            patch.object(matrix, "dockerfiles_in_repository", return_value={build["dockerfile"]}),
        ):
            matrix.check_release_matrix()

    def test_document_service_shares_the_grading_release(self):
        self.check()

    def test_different_build_or_entrypoint_cannot_reuse_the_grading_release(self):
        for changes in (
            {"image": "fixture:unverified"},
            {"build": {"context": "../..", "dockerfile": "ai-services/Dockerfile",
                       "args": {"AI_PYTHON_IMAGE": "fixture:other"}}},
            {"command": ["python", "-m", "grading_agent"]},
            {"entrypoint": ["unexpected"]},
        ):
            with self.subTest(changes=changes), self.assertRaisesRegex(ValueError, "Compose build document-ai-service"):
                self.check(**changes)
