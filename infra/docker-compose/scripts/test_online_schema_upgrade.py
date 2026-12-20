"""通过 Docker 命令桩验证在线扩展预检的拒绝条件。"""

import io
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest.mock import patch

with patch.object(sys, "path", [str(Path(__file__).resolve().parents[2] / "cli"), *sys.path]):
    import edugrade_ops
    import online_schema_upgrade as rollout


SOURCE = "000101"
TARGET = "000102"


class OnlineSchemaUpgradeTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.contract = Path(directory.name) / "expansions.json"
        patcher = patch.object(rollout, "EXPANSIONS", self.contract)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.entry = {
            "source": SOURCE,
            "target": TARGET,
            "migration": {"filename": f"{TARGET}_expand.sql", "sha256": "0" * 64},
            "images": {
                "migration": "registry.example.test:5000/migrate@sha256:" + "a" * 64,
                "bridge": "registry.example.test:5000/api@sha256:" + "b" * 64,
                "candidate": "registry.example.test:5000/api@sha256:" + "c" * 64,
            },
            "rehearsal": "fixtures/expand-rehearsal.log",
        }
        self.receipt = json.dumps(self.entry["migration"])
        self.approve(self.entry)

    def approve(self, *entries):
        self.contract.write_text(json.dumps({"expansions": entries}), encoding="utf-8")

    def docker(self, command, **_options):
        output = self.receipt if command[-1] == "--schema-receipt" else ""
        return subprocess.CompletedProcess(command, 0, stdout=output)

    def test_cli_probes_only_reviewed_digests_without_deployment_inputs(self):
        argv = ["edugrade_ops.py", "schema-rollout-check", "--source", SOURCE, "--target", TARGET]
        output = io.StringIO()
        with patch.object(sys, "argv", argv), redirect_stdout(output), patch.object(
                rollout.subprocess, "run", side_effect=self.docker) as docker:
            edugrade_ops.main()
        self.assertIn(f"Reviewed online expansion images accept schemas {SOURCE} and {TARGET}.", output.getvalue())
        self.assertIn(self.entry["rehearsal"], output.getvalue())
        prefix = ("docker", "run", "--rm", "--pull=never", "--network", "none", "--read-only", "--no-healthcheck",
                  "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--entrypoint")
        images = self.entry["images"]
        expected = [prefix + ("db-migrate", images["migration"], "--schema-receipt")]
        expected.extend(prefix + (binary, images[role], "--check-schema-version", version)
                        for role in ("bridge", "candidate")
                        for binary in ("api-gateway", "edugrade-worker")
                        for version in (SOURCE, TARGET))
        self.assertEqual([call.args[0] for call in docker.call_args_list], expected)
        for call in docker.call_args_list:
            self.assertEqual(call.kwargs["stdin"], subprocess.DEVNULL)
            self.assertEqual(call.kwargs["stderr"], subprocess.DEVNULL)

    def test_cli_rejects_unreviewed_transition_before_running_docker(self):
        self.approve()
        argv = ["edugrade_ops.py", "schema-rollout-check", "--source", SOURCE, "--target", TARGET]
        output = io.StringIO()
        with patch.object(sys, "argv", argv), redirect_stderr(output), patch.object(
                rollout.subprocess, "run") as docker, self.assertRaises(SystemExit) as exit_code:
            edugrade_ops.main()
        self.assertEqual(exit_code.exception.code, 1)
        self.assertIn("Use the maintenance upgrade", output.getvalue())
        docker.assert_not_called()

    def test_nonadjacent_or_malformed_request_never_reaches_docker(self):
        with patch.object(rollout.subprocess, "run") as docker:
            for source, target in (("101", TARGET), (SOURCE, "000103"), (TARGET, SOURCE), (SOURCE, SOURCE)):
                with self.subTest(source=source, target=target), self.assertRaisesRegex(rollout.OnlineUpgradeError, "adjacent"):
                    rollout.check_rollout(source, target)
            docker.assert_not_called()

    def test_malformed_contract_never_reaches_docker(self):
        with patch.object(rollout.subprocess, "run") as docker:
            for contents in ('{"expansions": [], "expansions": []}', '{"expansions": null}', "{"):
                with self.subTest(contents=contents):
                    self.contract.write_text(contents, encoding="utf-8")
                    with self.assertRaisesRegex(rollout.OnlineUpgradeError, "contract could not be read"):
                        rollout.check_rollout(SOURCE, TARGET)
            docker.assert_not_called()

    def test_ambiguous_or_incomplete_approvals_never_reach_docker(self):
        images = self.entry["images"]
        cases = (
            (self.entry, self.entry),
            ({**self.entry, "migration": {**self.entry["migration"], "filename": f"{SOURCE}_expand.sql"}},),
            ({**self.entry, "migration": {**self.entry["migration"], "sha256": "x" * 64}},),
            ({**self.entry, "images": {**images, "bridge": "edugrade/api:latest"}},),
            ({**self.entry, "images": {**images, "candidate": images["bridge"]}},),
            ({**self.entry, "images": {**images, "other": "unexpected"}},),
            ({**self.entry, "rehearsal": " \t"},),
            ({**self.entry, "rehearsal": "unexpected\nline"},),
        )
        with patch.object(rollout.subprocess, "run") as docker:
            for case in cases:
                with self.subTest(case=case):
                    self.approve(*case)
                    with self.assertRaises(rollout.OnlineUpgradeError):
                        rollout.check_rollout(SOURCE, TARGET)
            docker.assert_not_called()

    def test_bad_receipt_stops_before_gateway_or_worker_probes(self):
        migration = self.entry["migration"]
        for self.receipt in ('{}', '"unexpected"', self.receipt[:-1] + ', "sha256": "' + migration["sha256"] + '"}',
                             json.dumps({**migration, "sha256": "1" * 64}), self.receipt + "\nunexpected"):
            with self.subTest(receipt=self.receipt), patch.object(
                    rollout.subprocess, "run", side_effect=self.docker) as docker:
                with self.assertRaises(rollout.OnlineUpgradeError):
                    rollout.check_rollout(SOURCE, TARGET)
                docker.assert_called_once()

    def test_bridge_worker_must_accept_target_to_allow_rollback(self):
        def incompatible(command, **options):
            if command[-4] == "edugrade-worker" and command[-1] == TARGET:
                return subprocess.CompletedProcess(command, 1, stdout="synthetic detail")
            return self.docker(command, **options)

        with patch.object(rollout.subprocess, "run", side_effect=incompatible) as docker, self.assertRaisesRegex(
                rollout.OnlineUpgradeError, "bridge edugrade-worker image could not attest"):
            rollout.check_rollout(SOURCE, TARGET)
        self.assertEqual(docker.call_count, 5)

    def test_local_probe_failure_or_timeout_is_reported_without_process_output(self):
        for failure in (FileNotFoundError(), subprocess.TimeoutExpired("docker", 30)):
            with self.subTest(failure=failure), patch.object(rollout.subprocess, "run", side_effect=failure):
                with self.assertRaisesRegex(rollout.OnlineUpgradeError, "approved local migration image"):
                    rollout.check_rollout(SOURCE, TARGET)


if __name__ == "__main__":
    unittest.main()
