from __future__ import annotations

import unittest
from copy import deepcopy
from types import SimpleNamespace
from unittest.mock import Mock, call, patch

from ocr_worker import symbolic_runner as symbolic
from ocr_worker.api import AuthenticationError


def equation(value: int, symbols: tuple[str, ...] = ("x",)) -> dict:
    return {
        "kind": "equation",
        "children": [{"kind": "symbol", "value": symbol} for symbol in symbols]
        + [{"kind": "number", "value": str(value)}],
    }


def symbolic_contract() -> dict:
    return {
        "formulas": [{"id": "f1", "ast": equation(2)}, {"id": "f2", "ast": equation(3)}],
        "solution_graph": {
            "steps": [{"id": "s1", "formula_ids": ["f1"]}, {"id": "s2", "formula_ids": ["f2"]}],
            "edges": [{"from_step_id": "s1", "to_step_id": "s2", "kind": "derives"}],
        },
    }


def symbolic_verifier() -> SimpleNamespace:
    return SimpleNamespace(
        normalize=Mock(return_value={"ast": equation(2)}),
        verify_transition=Mock(return_value={"status": "contradicted", "relation": "different_solution_set"}),
        solve=Mock(return_value={"status": "verified", "solution_set": "{3}"}),
    )


class OCRWorkflowsBatch37Tests(unittest.TestCase):
    def test_symbolic_active_formulas_preserve_fallback_and_normalize_order(self):
        source = {"formulas": [{"id": "f1", "canonical_latex": "canonical", "raw_latex": "raw"},
                               {"id": "unused", "raw_latex": "inactive"}, {"id": "f2", "canonical_latex": "", "raw_latex": "fallback"}],
                  "solution_graph": {"steps": [{"id": "s1", "formula_ids": ["f1", "f2"]}], "edges": []}}
        original = deepcopy(source)
        verifier = symbolic_verifier()
        verifier.normalize.return_value = {"ast": {}}
        checks = symbolic.build_symbolic_verifications(source, verifier)
        self.assertEqual(verifier.normalize.call_args_list, [call("canonical"), call("fallback")])
        self.assertEqual(checks[0]["reason_code"], "no_supported_symbolic_checks")
        self.assertEqual(source, original)

    def test_symbolic_parse_checks_precede_transitions_and_terminal_solutions(self):
        source = symbolic_contract()
        source["formulas"].insert(0, {"id": "bad", "raw_latex": "unsupported"})
        source["solution_graph"]["steps"][0]["formula_ids"].insert(0, "bad")
        verifier = symbolic_verifier()
        verifier.normalize.return_value = {"status": "uncertain"}
        checks = symbolic.build_symbolic_verifications(source, verifier)
        self.assertEqual([check["id"] for check in checks], ["sympy-parse-bad", "sympy-transition-f1-f2", "sympy-solve-f2"])
        self.assertEqual(checks[1]["details"], {"relation": "different_solution_set", "from_step_id": "s1", "from_formula_id": "f1"})
        self.assertEqual(checks[2]["reason_code"], "solution_set_computed")

    def test_symbolic_uses_last_source_and_first_target_formula(self):
        source = symbolic_contract()
        source["formulas"] += [{"id": "first", "ast": equation(1)}, {"id": "last", "ast": equation(4, ("x", "y"))}]
        source["solution_graph"]["steps"][0]["formula_ids"].insert(0, "first")
        source["solution_graph"]["steps"][1]["formula_ids"].append("last")
        verifier = symbolic_verifier()
        symbolic.build_symbolic_verifications(source, verifier)
        verifier.verify_transition.assert_called_once_with(equation(2), equation(3))
        verifier.solve.assert_called_once_with(equation(3), "x")

    def test_symbolic_duplicate_transition_skips_heartbeat_and_verifier(self):
        source = symbolic_contract()
        source["solution_graph"]["edges"] *= 2
        verifier = symbolic_verifier()
        heartbeat = SimpleNamespace(raise_if_failed=Mock())
        checks = symbolic.build_symbolic_verifications(source, verifier, heartbeat)
        self.assertEqual(len(checks), 2)
        self.assertEqual(heartbeat.raise_if_failed.call_count, 4)
        verifier.verify_transition.assert_called_once()
        verifier.solve.assert_called_once()

    def test_symbolic_reading_order_edges_still_exclude_nonterminal_solutions(self):
        source = symbolic_contract()
        source["solution_graph"]["edges"][0]["kind"] = "next"
        verifier = symbolic_verifier()
        checks = symbolic.build_symbolic_verifications(source, verifier)
        verifier.verify_transition.assert_not_called()
        verifier.solve.assert_called_once_with(equation(3), "x")
        self.assertEqual([check["id"] for check in checks], ["sympy-solve-f2"])

    def test_symbolic_missing_ast_keeps_uncertain_transition(self):
        source = symbolic_contract()
        del source["formulas"][0]["ast"]
        verifier = symbolic_verifier()
        verifier.normalize.return_value = {"status": "uncertain"}
        checks = symbolic.build_symbolic_verifications(source, verifier)
        self.assertEqual([check["reason_code"] for check in checks],
                         ["unsupported_expression", "missing_formula_ast", "solution_set_computed"])
        self.assertEqual(checks[1]["confidence"], 0)
        verifier.verify_transition.assert_not_called()

    def test_symbolic_empty_dict_ast_is_not_renormalized(self):
        source = {"formulas": [{"id": "f", "ast": {}, "raw_latex": "x"}],
                  "solution_graph": {"steps": [{"id": "s", "formula_ids": ["f"]}], "edges": []}}
        verifier = symbolic_verifier()
        checks = symbolic.build_symbolic_verifications(source, verifier)
        verifier.normalize.assert_not_called()
        verifier.solve.assert_not_called()
        self.assertEqual(checks[0]["reason_code"], "no_supported_symbolic_checks")

    def test_symbolic_same_formula_in_two_terminal_steps_is_not_deduplicated(self):
        source = {"formulas": [{"id": "f", "ast": equation(3)}], "solution_graph": {
            "steps": [{"id": "s1", "formula_ids": ["f"]}, {"id": "s2", "formula_ids": ["f"]}], "edges": []}}
        verifier = symbolic_verifier()
        checks = symbolic.build_symbolic_verifications(source, verifier)
        self.assertEqual([check["step_id"] for check in checks], ["s1", "s2"])
        self.assertEqual(verifier.solve.call_count, 2)

    def test_symbolic_heartbeat_failure_stops_each_stage_before_remote_call(self):
        # 两次活跃公式心跳之后才进入推导，第三次推导心跳之后才进入终端求解。
        for failed_call, transitions in ((1, 0), (3, 0), (4, 1)):
            source = symbolic_contract()
            if failed_call == 1:
                del source["formulas"][0]["ast"]
            verifier = symbolic_verifier()
            heartbeat = SimpleNamespace(raise_if_failed=Mock(side_effect=[None] * (failed_call - 1) + [RuntimeError("lease")]))
            with self.subTest(failed_call=failed_call), self.assertRaisesRegex(RuntimeError, "lease"):
                symbolic.build_symbolic_verifications(source, verifier, heartbeat)
            verifier.normalize.assert_not_called()
            self.assertEqual(verifier.verify_transition.call_count, transitions)
            verifier.solve.assert_not_called()

    def test_symbolic_authentication_error_propagates_without_failure_writeback(self):
        runtime = {"id": "task", "lease_token": "lease", "tenant_id": "tenant",
                   "source_type": "math_understanding_artifact", "source_id": "artifact", "payload": {}}
        api = SimpleNamespace(get_math_verification_input=Mock(side_effect=AuthenticationError("expired")),
                              fail_math_verification_task=Mock(), complete_math_verification_task=Mock())
        heartbeat = Mock()
        context = Mock()
        context.__enter__ = Mock(return_value=heartbeat)
        context.__exit__ = Mock(return_value=False)
        config = SimpleNamespace(worker_id="worker", heartbeat_interval=10, lease_seconds=300, heartbeat_timeout=3)
        runner = symbolic.SymbolicVerificationRunner(api=api, verifier=symbolic_verifier(), config=config)
        with patch.object(symbolic, "_LeaseHeartbeat", return_value=context), self.assertRaises(AuthenticationError):
            runner._process(runtime)
        api.fail_math_verification_task.assert_not_called()
        api.complete_math_verification_task.assert_not_called()


if __name__ == "__main__":
    unittest.main()
