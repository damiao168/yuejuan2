import hashlib
import json
import os
import threading
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import Mock, patch

import pytest
from grading_agent.app import GradingAgentApplication
from grading_agent.errors import CIRCUIT_OPEN, AgentError
from grading_agent.grading_receipts import ReceiptConfig, SharedReceipts
from grading_agent.image_protocol import ImageGradingApplication
from helpers import FakeModel, settings, valid_raw_output, valid_request
from test_image_protocol import CONFIG, StructuredModel, member, request
from test_math_v2_production import FakeStructuredMathModel, valid_math_v2_request


class ReceiptStorage:
    """模拟原子占位和按原值发布，显式控制过期与接管的顺序。"""

    def __init__(self):
        self.data = {}
        self.ttls = {}
        self.lock = threading.Lock()
        self.waiter = threading.Event()

    def set(self, key, value, *, nx, get, ex):
        assert nx and get
        with self.lock:
            previous = self.data.get(key)
            if previous is None:
                self.data[key] = value
                self.ttls[key] = ex
            else:
                self.waiter.set()
            return previous

    def get(self, key):
        with self.lock:
            return self.data.get(key)

    def eval(self, _script, count, key, claim, value, ttl):
        assert count == 1
        with self.lock:
            if self.data.get(key) != claim:
                return 0
            if value:
                self.data[key] = value
                self.ttls[key] = ttl
            else:
                del self.data[key]
                del self.ttls[key]
            return 1


KEY = b"k" * 32
DIGEST = hashlib.sha256(b"private student request").hexdigest()


def application(storage, model):
    with patch("grading_agent.app.open_receipts", return_value=SharedReceipts(storage, KEY, 900)):
        return GradingAgentApplication(settings(), model=model, logger=lambda _: None)


def test_shared_receipts_keep_ciphertext_and_replay_after_application_restart():
    storage = ReceiptStorage()
    request_data = valid_request()
    model = FakeModel([valid_raw_output()])
    original = application(storage, model)
    suggestion, replayed = original.grade(request_data, request_data["request_id"])
    assert not replayed
    expected = suggestion["suggested_score"]
    suggestion["suggested_score"] = -1
    recovered = application(storage, FakeModel([]))
    replay, replayed = recovered.grade(request_data, request_data["request_id"])
    assert replayed and replay["suggested_score"] == expected
    assert len(storage.data) == 1 and list(storage.ttls.values()) == [900]
    key, value = next(iter(storage.data.items()))
    assert request_data["request_id"].encode() not in key + value
    assert request_data["answer_text"].encode() not in value
    assert b"suggested_score" not in value
    with pytest.raises(AgentError, match="identity changed") as mismatch:
        recovered.grade({**request_data, "answer_text": "另一份答卷"}, request_data["request_id"])
    assert mismatch.value.status == 409


@pytest.mark.parametrize("version", ["v1", "v2"])
@pytest.mark.parametrize(("bad_fields", "usage_status"), [
    ({"output_token_limit": -1}, "unavailable"),
    ({"usage_status": "reported"}, "invalid"),
    ({"usage_status": "reported", "usage": {"input_tokens": 11}}, "invalid"),
    ({"provider_request_count": 3}, None),
])
def test_invalid_service_response_is_terminal_across_replicas(version, bad_fields, usage_status):
    # 模型已完成，故障来自服务拼装的诊断。既不能要求模型重写，也不能因错误用量被过滤而丢掉终态回执。
    storage = ReceiptStorage()
    model = FakeModel([valid_raw_output()] * 4) if version == "v1" else FakeStructuredMathModel()
    model.last_execution_diagnostics = lambda: {
        "finish_outcome": "completed", "provider_request_count": 1, "usage_status": "unavailable", **bad_fields,
    }
    payload = valid_request() if version == "v1" else valid_math_v2_request()
    failures = []
    for _ in range(2):
        app = application(storage, model)
        with pytest.raises(AgentError) as failed:
            if version == "v1":
                app.grade(payload, payload["request_id"])
            else:
                app.grade_v2(payload, payload["request_id"], body_size=len(json.dumps(payload).encode()))
        assert (failed.value.status, failed.value.code, failed.value.retryable) == (502, "model_output_invalid", False)
        failures.append(failed.value.payload(f"grading-agent-{version}"))
    assert sum(call[0] in {"request", "request_structured"} for call in model.calls) == 1
    assert failures[0] == failures[1]
    if usage_status is None:
        # 次数超出整个请求的预算，不能凭空推断派发次数。仍须保留失败回执。
        assert "execution_diagnostics" not in failures[0]
        return
    facts = failures[0]["execution_diagnostics"]
    assert facts["attempts"] == facts["provider_request_count"] == 1
    assert facts["finish_outcome"] == "completed" and facts["failure_kind"] == "schema_invalid"
    assert facts["usage_status"] == usage_status and "output_token_limit" not in facts
    assert facts.get("usage") == bad_fields.get("usage")


@pytest.mark.parametrize("version", ["v1", "v2"])
def test_model_field_length_can_still_be_repaired_once(version):
    # 两个字段都来自模型，只有最终响应契约限制其长度。修复成功后应重放有效结果。
    storage = ReceiptStorage()
    if version == "v1":
        bad = valid_raw_output()
        bad["matched_points"].pop()
        bad["evidence"].pop()
        bad["missing_points"] = [{"rubric_point_id": "p2", "reason": "x" * 2001}]
        model = FakeModel([bad, valid_raw_output()])
        payload = valid_request()
    else:
        class MathModel(FakeStructuredMathModel):
            first = True

            def request_structured(self, *args):
                result = super().request_structured(*args)
                if self.first:
                    self.first = False
                    result["criterion_candidates"][0]["reason_code"] = "x" * 257
                return result

        model = MathModel()
        payload = valid_math_v2_request()
    for expected_replay in (False, True):
        app = application(storage, model)
        if version == "v1":
            result, replayed = app.grade(payload, payload["request_id"])
        else:
            result, replayed = app.grade_v2(payload, payload["request_id"], body_size=len(json.dumps(payload).encode()))
        assert replayed is expected_replay
        assert result["telemetry"]["prior_error_codes"] == ["model_output_invalid"]
        assert result["telemetry"]["execution_diagnostics"]["provider_request_count"] == 2
    assert sum(call[0] in {"request", "request_structured"} for call in model.calls) == 2


def test_math_v2_and_image_requests_use_their_own_shared_receipts():
    storage = ReceiptStorage()
    math = valid_math_v2_request()
    size = len(json.dumps(math).encode())
    first = application(storage, FakeStructuredMathModel())
    second = application(storage, FakeModel([]))
    math_result, replayed = first.grade_v2(math, math["request_id"], body_size=size)
    assert not replayed and "suggested_score" not in math_result
    assert second.grade_v2(math, math["request_id"], body_size=size) == (math_result, True)

    # 第二个进程没有图像能力缓存。它读取既有回执时不应重发探测或作答图片。
    image = request()
    image["request_id"] = math["request_id"]
    model = StructuredModel([{"members": [member()]}])
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        result, replayed = first.image_v3.execute(image, image["request_id"], "observe")
        assert not replayed
        assert second.image_v3.execute(image, image["request_id"], "observe") == (result, True)
    assert [entry[0] for entry in model.calls] == ["image_transport_probe_v3", "student_observation_v3"]
    assert sorted(key.split(b":")[3] for key in storage.data) == [b"v2", b"v3", b"v3-capability"]
    for value in storage.data.values():
        assert image["managed_model"]["api_key"].encode() not in value
        assert image["student_image"]["data"].encode() not in value


def image_replica(storage):
    return ImageGradingApplication(settings(), object(), receipts=SharedReceipts(storage, KEY, 60))


def probe(app, key, config=CONFIG, *, status_only=False):
    return app.probe({"request_id": key, "managed_model": config, "status_only": status_only}, key)


def test_probes_share_a_single_connection_measurement_across_requests_and_replicas():
    storage = ReceiptStorage()
    first, other = image_replica(storage), image_replica(storage)
    entered, release = threading.Event(), threading.Event()
    config = dict(CONFIG, capability_revision="connection")
    changed = dict(config, config_revision="other-exam")

    class PausedModel(StructuredModel):
        def request_structured(self, *args):
            entered.set()
            assert release.wait(5)
            return super().request_structured(*args)

    model = PausedModel()
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model), ThreadPoolExecutor(2) as pool:
        owner = pool.submit(probe, first, "probe-one", config)
        try:
            assert entered.wait(5)
            waiting = pool.submit(probe, other, "probe-two", changed)
            assert storage.waiter.wait(5)
            # 状态查询不得等待计费调用、抢占身份或把占位当作已通过。
            before = storage.data.copy()
            status, _ = probe(other, "status-1", config, status_only=True)
            assert status["vision_probe_status"] == "not_checked" and not status["cache_hit"]
            assert storage.data == before
        finally:
            release.set()
        fresh, replayed = owner.result()
        assert not replayed and fresh["vision_probe_reason"] == ""
        result, replayed = waiting.result()
        assert replayed and result["cache_hit"] and result["request_id"] == "probe-two"
        assert "vision_probe_reason" not in result
        assert result["capability"]["config_revision"] == "other-exam"
        assert result["capability"]["model_binding"] == other._model_binding(changed)
        assert probe(other, "probe-one", config)[0]["cache_hit"]
        assert probe(other, "status-2", config, status_only=True)[0]["vision_probe_status"] == "passed"
        for revised in (changed, dict(config, capability_revision="updated-connection")):
            with pytest.raises(AgentError) as conflict:
                probe(other, "probe-one", revised)
            assert conflict.value.status == 409
    assert len(model.calls) == 1
    assert set(storage.ttls.values()) == {60}
    for key, data in storage.data.items():
        for private in (CONFIG["api_key"], CONFIG["base_url"], "probe-one", "probe-two", "other-exam"):
            assert private.encode() not in key + data


@pytest.mark.parametrize("failure", [
    AgentError("model_timeout", "timeout", 504),
    AgentError("model_request_rejected", "provider busy", 502, upstream_http_status=529),
])
def test_transient_probe_replays_only_its_identity_and_verified_recovery_supersedes_auto_failure(failure):
    storage = ReceiptStorage()
    first, other = image_replica(storage), image_replica(storage)
    model = StructuredModel([{"members": [member()]}])
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        with patch.object(model, "request_structured", side_effect=failure) as send:
            for app in (first, other):
                with pytest.raises(AgentError, match="visual capability"):
                    probe(app, "manual-failure")
                with pytest.raises(AgentError, match="visual capability"):
                    app._ensure_visual_capability(CONFIG, "automatic-request")
            assert send.call_count == 2
        assert probe(first, "status-1", status_only=True)[0]["vision_probe_status"] == "not_checked"
        assert not probe(first, "manual-recovery")[1]
        with pytest.raises(AgentError, match="visual capability"):
            probe(other, "manual-failure")
        image = request()
        other.execute(image, image["request_id"], "observe")
    assert [entry[0] for entry in model.calls] == ["image_transport_probe_v3", "student_observation_v3"]


def test_definitive_probe_failure_is_shared_and_tampering_never_allows_a_new_dispatch():
    storage = ReceiptStorage()
    first, other = image_replica(storage), image_replica(storage)
    model = StructuredModel()
    with (patch("grading_agent.image_protocol.create_managed_model", return_value=model),
          patch.object(model, "request_structured", return_value={"colors": []}) as send):
        for app, key in ((first, "probe-one"), (other, "probe-two")):
            with pytest.raises(AgentError) as failed:
                probe(app, key)
            assert failed.value.request_id == key and failed.value.code == "visual_model_unavailable"
        assert probe(other, "status-1", status_only=True)[0]["vision_probe_status"] == "failed"
        key = next(key for key in storage.data if b":v3-capability:" in key)
        storage.data[key] = storage.data[key][:-1] + bytes([storage.data[key][-1] ^ 1])
        for readonly in (False, True):
            with pytest.raises(AgentError) as denied:
                probe(other, "probe-three", status_only=readonly)
            assert denied.value.status == 503
        send.assert_called_once()


def test_circuit_rejection_does_not_mark_shared_vision_probe_as_sent():
    storage = ReceiptStorage()
    model = StructuredModel()
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        with patch.object(model, "request_structured", side_effect=AgentError(CIRCUIT_OPEN, "busy", 503)):
            with pytest.raises(AgentError) as blocked:
                probe(image_replica(storage), "probe-circuit")
            assert blocked.value.code == CIRCUIT_OPEN
            assert not storage.data
        assert not probe(image_replica(storage), "probe-circuit")[1]
    assert len(model.calls) == 1


def test_automatic_probe_requires_real_verification_after_shared_ttl_expires():
    storage = ReceiptStorage()
    model = StructuredModel()
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        for index in range(2):
            image_replica(storage)._ensure_visual_capability(CONFIG, "image-one")
            image_replica(storage)._ensure_visual_capability(CONFIG, "image-two")
            assert len(model.calls) == index + 1
            assert set(storage.ttls.values()) == {60}
            # 只让能力证据过期。稍后写入的其它回执仍可能存在，不能凭它们跳过新探测。
            key = next(key for key in storage.data if b":v3-capability:" in key)
            del storage.data[key]
            del storage.ttls[key]
            assert probe(image_replica(storage), "status-1", status_only=True)[0]["vision_probe_status"] == "not_checked"


def test_explicit_replay_does_not_extend_shared_capability_or_release_a_student_image():
    storage = ReceiptStorage()
    first, other = image_replica(storage), image_replica(storage)
    model = StructuredModel()
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        first._ensure_visual_capability(CONFIG, "first-image")
        assert probe(other, "manual-cached")[1]
        key = next(key for key in storage.data if b":v3-capability:" in key)
        del storage.data[key]
        del storage.ttls[key]
        assert probe(first, "manual-cached")[1]
        assert probe(first, "status-1", status_only=True)[0]["vision_probe_status"] == "not_checked"
        with patch.object(model, "request_structured", return_value={"colors": []}) as send:
            image = request()
            with pytest.raises(AgentError, match="visual capability"):
                other.execute(image, image["request_id"], "observe")
            send.assert_called_once()
            assert send.call_args.args[-1] == "image_transport_probe_v3"
        assert probe(first, "status-2", status_only=True)[0]["vision_probe_status"] == "failed"


def test_capability_lookup_failure_does_not_freeze_an_unsent_student_request():
    storage = ReceiptStorage()
    image = request()
    first, other = image_replica(storage), image_replica(storage)
    model = StructuredModel([{"members": [member()]}])
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        with patch.object(storage, "get", side_effect=OSError("private storage error")):
            for action in (lambda: probe(first, "status-1", status_only=True),
                           lambda: first.execute(image, image["request_id"], "observe")):
                with pytest.raises(AgentError) as failed:
                    action()
                assert failed.value.status == 503 and failed.value.retryable
                assert "private" not in str(failed.value)
        assert not model.calls and not storage.data
        result, replayed = other.execute(image, image["request_id"], "observe")
        assert not replayed
        assert first.execute(image, image["request_id"], "observe") == (result, True)
    assert [name for name, _ in model.calls] == ["image_transport_probe_v3", "student_observation_v3"]


def test_automatic_probe_failure_does_not_block_same_student_after_manual_verification():
    storage = ReceiptStorage()
    image = request()
    first, other = image_replica(storage), image_replica(storage)
    model = StructuredModel([{"members": [member()]}])
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        with patch.object(model, "request_structured", side_effect=AgentError("model_timeout", "timeout", 504)) as send:
            for app in (first, other):
                with pytest.raises(AgentError) as failure:
                    app.execute(image, image["request_id"], "observe")
                assert failure.value.request_id == image["request_id"]
            send.assert_called_once()
        assert not probe(other, "verified-manual")[1]
        assert not first.execute(image, image["request_id"], "observe")[1]
    assert [name for name, _ in model.calls] == ["image_transport_probe_v3", "student_observation_v3"]


def test_sent_student_timeout_is_replayed_even_if_capability_has_expired():
    storage = ReceiptStorage()
    image = request()
    model = StructuredModel([AgentError("model_timeout", "student timeout", status=504, retryable=True)])
    with patch("grading_agent.image_protocol.create_managed_model", return_value=model):
        for index in range(2):
            if index:
                key = next(key for key in storage.data if b":v3-capability:" in key)
                del storage.data[key]
                del storage.ttls[key]
            with pytest.raises(AgentError) as failed:
                image_replica(storage).execute(image, image["request_id"], "observe")
            assert failed.value.code == "model_timeout" and failed.value.request_id == image["request_id"]
    assert [name for name, _ in model.calls] == ["image_transport_probe_v3", "student_observation_v3"]


def test_late_automatic_probe_cannot_override_new_failure_or_another_school():
    storage = ReceiptStorage()
    first, other = image_replica(storage), image_replica(storage)
    school = dict(CONFIG, capability_revision="school-one-connection")
    separate = dict(CONFIG, capability_revision="school-two-connection", config_revision="school-two-plan")
    image = dict(request(), managed_model=school)
    model = StructuredModel()
    measure = first._measure_probe

    def late_result(*args):
        result = measure(*args)
        # 旧探测迟到时，另一副本已接管同校连接并确认图片校验失败。学生图仍不能派发。
        for key in list(storage.data):
            if b":v3:" not in key:
                del storage.data[key]
                del storage.ttls[key]
        with (
            patch.object(model, "request_structured", return_value={"colors": []}),
            pytest.raises(AgentError, match="visual capability"),
        ):
            probe(other, "probe-replacement", school)
        return result

    with (patch("grading_agent.image_protocol.create_managed_model", return_value=model),
          patch.object(first, "_measure_probe", side_effect=late_result)):
        with pytest.raises(AgentError) as stale:
            first.execute(image, image["request_id"], "observe")
        assert stale.value.status == 503
        assert probe(other, "status-1", school, status_only=True)[0]["vision_probe_status"] == "failed"
        assert probe(other, "status-2", separate, status_only=True)[0]["vision_probe_status"] == "not_checked"
        assert not probe(other, "probe-other", separate)[1]
        with pytest.raises(AgentError, match="visual capability"):
            other.execute(image, image["request_id"], "observe")
    assert [name for name, _ in model.calls] == ["image_transport_probe_v3", "image_transport_probe_v3"]


def test_two_replicas_wait_for_one_owner_and_do_not_confuse_another_payload():
    storage = ReceiptStorage()
    first, other = (SharedReceipts(storage, KEY, 60) for _ in range(2))
    started = threading.Event()
    release = threading.Event()

    def infer():
        started.set()
        assert release.wait(5)
        return {"score": 0}

    never = Mock(side_effect=AssertionError("duplicate dispatch"))
    with ThreadPoolExecutor(max_workers=2) as pool:
        owner = pool.submit(first.run, "v1", "request", DIGEST, 5, infer)
        try:
            assert started.wait(5)
            waiter = pool.submit(other.run, "v1", "request", DIGEST, 5, never)
            assert storage.waiter.wait(5)
            with pytest.raises(AgentError) as changed:
                other.run("v1", "request", "00" * 32, 5, never)
            assert changed.value.code == "idempotency_conflict"
            with pytest.raises(AgentError) as timeout:
                other.run("v1", "request", DIGEST, 0, never)
            assert timeout.value.code == "model_timeout"
        finally:
            release.set()
        assert owner.result() == ({"score": 0}, False)
        assert waiter.result() == ({"score": 0}, True)
    never.assert_not_called()


def test_failed_owner_cannot_erase_successor_and_tampered_receipt_is_not_a_miss():
    storage = ReceiptStorage()
    cache = SharedReceipts(storage, KEY, 60)

    def takeover():
        storage.data.clear()
        assert cache.run("v1", "request", DIGEST, 10, lambda: {"score": 7}) == ({"score": 7}, False)
        return {"score": 1}

    with pytest.raises(AgentError) as stale:
        cache.run("v1", "request", DIGEST, 10, takeover)
    assert stale.value.status == 503
    never = Mock()
    assert cache.run("v1", "request", DIGEST, 10, never) == ({"score": 7}, True)
    key = next(iter(storage.data))
    storage.data[key] = storage.data[key][:-1] + bytes([storage.data[key][-1] ^ 1])
    with pytest.raises(AgentError) as damaged:
        cache.run("v1", "request", DIGEST, 10, never)
    assert damaged.value.status == 503
    never.assert_not_called()


def test_terminal_error_is_replayed_but_rejection_releases_the_claim():
    storage = ReceiptStorage()
    cache = SharedReceipts(storage, KEY, 60)
    limits = Mock(side_effect=AgentError("model_unavailable", "busy", status=503, retryable=True, upstream_http_status=429))
    with pytest.raises(AgentError) as denied:
        cache.run("v3", "request", DIGEST, 10, limits)
    assert denied.value.retryable and not storage.data
    failed = Mock(side_effect=AgentError("model_output_invalid", "invalid response", status=502, request_id="request"))
    for _ in range(2):
        with pytest.raises(AgentError) as terminal:
            cache.run("v3", "request", DIGEST, 10, failed, lambda error: not error.retryable)
        assert terminal.value.code == "model_output_invalid" and terminal.value.request_id == "request"
    failed.assert_called_once()


def test_storage_failure_stops_dispatch_and_fails_readiness():
    broken = Mock()
    broken.ping.return_value = True
    broken.eval.side_effect = OSError("receipt writes denied")
    broken.set.side_effect = OSError("private connection error")
    model = FakeModel([valid_raw_output()])
    app = application(broken, model)
    assert not app.refresh_readiness() and not app.readiness()
    assert broken.eval.call_args.args[2].startswith("edugrade:grading:receipt:probe:")
    assert not broken.set.called
    payload = valid_request()
    with pytest.raises(AgentError) as failure:
        app.grade(payload, payload["request_id"])
    assert failure.value.status == 503 and failure.value.retryable
    assert "private connection" not in str(failure.value)
    assert not model.calls


def test_result_write_failure_preserves_claim_and_does_not_dispatch_again():
    store = ReceiptStorage()
    app = SharedReceipts(store, KEY, 60)
    infer = Mock(return_value={"score": 0})
    with patch.object(store, "eval", side_effect=OSError("secret detail")), pytest.raises(AgentError) as failed:
        app.run("v1", "lost", DIGEST, 2, infer)
    assert failed.value.status == 503 and "secret detail" not in str(failed.value)
    assert len(store.data) == 1 and list(store.ttls.values()) == [62]
    with pytest.raises(AgentError) as waiting:
        app.run("v1", "lost", DIGEST, 0, infer)
    assert waiting.value.status == 504
    infer.assert_called_once()


def test_partial_configuration_is_rejected_and_file_secrets_stay_out_of_repr(tmp_path):
    password = tmp_path / "password"
    password.write_text("a" * 64 + "\n", encoding="utf-8")
    key = tmp_path / "key"
    key.write_text("b" * 64, encoding="utf-8")
    ca = tmp_path / "ca.crt"
    ca.touch()
    with patch.dict(os.environ, {}, clear=True):
        assert ReceiptConfig.from_env() is None
        os.environ["EDUGRADE_GRADING_RECEIPT_REDIS_HOST"] = "redis"
        with pytest.raises(ValueError):
            ReceiptConfig.from_env()
        os.environ.update(EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD_FILE=str(password),
                          EDUGRADE_GRADING_RECEIPT_REDIS_CA_FILE=str(ca), EDUGRADE_GRADING_RECEIPT_KEY_FILE=str(key))
        config = ReceiptConfig.from_env()
        assert config.key == bytes.fromhex("b" * 64)
        assert config.password not in repr(config) and repr(config.key) not in repr(config)
        os.environ["EDUGRADE_GRADING_RECEIPT_KEY_FILE"] = str(password)
        with pytest.raises(ValueError):
            ReceiptConfig.from_env()
