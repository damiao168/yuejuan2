from __future__ import annotations

import base64
import hashlib
import io
import json
from datetime import UTC, datetime, timedelta
from unittest.mock import Mock
from urllib import error
from urllib.parse import urlsplit
from uuid import UUID

import cv2
import numpy as np
import pytest
from edugrade_worker_runtime import TaskLeaseContext
from page_processing import api
from page_processing import runner as runner_module
from page_processing.config import Config
from page_processing.registration import RegistrationEvidence, RegistrationOutput

GATEWAY = "https://gateway.example"
OBJECTS = "https://objects.example"
RUN_ID = "8ade90a8-3080-47fa-a0d0-8d2573eac074"
QUESTION = "d8769dfa-cdca-4590-bc80-a7d81e952061"
GROUP_CHILD = "120dacc4-06a0-4246-955c-734492b0737d"
GROUP_ONLY = "1f5106c7-a877-439e-95eb-92005d1ffc93"
GROUP_ID = "shared: exact name"
LEASE = TaskLeaseContext("task", "lease", "page-processing", "instance", trace_id="c" * 32)
INTENT_PATH = f"/api/v1/internal/page-registration-runs/{RUN_ID}/upload-intents"
RESULT_PATH = f"/api/v1/internal/page-registration-runs/{RUN_ID}/result"


def register_task() -> dict:
    return {"payload": {
        "registration_run_id": RUN_ID, "exam_id": "exam", "source_download_url": "/source", "template_download_url": "/template",
        "question_regions": [
            {"question_id": QUESTION, "x": .1, "y": .1, "width": .2, "height": .2},
            {"question_id": GROUP_CHILD, "x": .2, "y": .5, "width": .2, "height": .2},
        ],
        "grading_groups": [{"group_id": GROUP_ID, "question_ids": [GROUP_CHILD, GROUP_ONLY],
                            "bbox": {"x": .1, "y": .4, "width": .8, "height": .5}}],
    }}


def register_runner(monkeypatch: pytest.MonkeyPatch, worker: api.Client) -> tuple[runner_module.Runner, bytes]:
    monkeypatch.setattr(worker, "download", Mock(side_effect=[b"synthetic source", b"synthetic template"]))
    image = np.arange(10000, dtype=np.uint16).astype(np.uint8).reshape((100, 100))
    ok, encoded = cv2.imencode(".png", image)
    assert ok
    png = encoded.tobytes()
    evidence = RegistrationEvidence("fixture", .99, [[1.0]], [[1.0]], 10, 9, 8, .8, .2, .95)
    monkeypatch.setattr(runner_module, "register_page", Mock(return_value=RegistrationOutput(png, 100, 100, evidence)))
    return runner_module.Runner(worker, Config(GATEWAY, "demo", "worker", "fixture", "instance")), png


def new_client(monkeypatch: pytest.MonkeyPatch, direct: bool = True) -> api.Client:
    monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_CA_FILE", raising=False)
    if direct:
        monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_ORIGIN", OBJECTS)
    else:
        monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_ORIGIN", raising=False)
    return api.Client(GATEWAY, "demo", "worker", "fixture", token="fixture-token")


def reply(payload: dict, status: int = 200) -> io.BytesIO:
    response = io.BytesIO(json.dumps(payload).encode())
    response.status = status
    response.headers = {"Content-Type": "application/json"}
    return response


def failed(status: int, code: str) -> error.HTTPError:
    response = reply({"error": {"code": code}}, status)
    return error.HTTPError(GATEWAY, status, "fixture", response.headers, response)


@pytest.mark.parametrize("page_verified", [False, True])
def test_registration_uploads_frozen_slots_and_replays_result_without_proxy(
    monkeypatch: pytest.MonkeyPatch, page_verified: bool,
) -> None:
    worker = new_client(monkeypatch)
    runner, png = register_runner(monkeypatch, worker)
    legacy = Mock()
    monkeypatch.setattr(worker, "upload_asset", legacy)
    prepared, uploaded, committed, results = {}, {}, [], []

    def gateway(req, *, timeout):
        assert req.method == "POST" and req.host == "gateway.example"
        headers = {key.lower(): value for key, value in req.header_items()}
        assert headers["authorization"] == "Bearer fixture-token"
        assert all(headers[key.lower()] == value for key, value in LEASE.capability_headers().items())
        path, body = urlsplit(req.full_url).path, json.loads(req.data)
        if path == INTENT_PATH:
            assert set(body) == {"lease_token", "slot_kind", "slot_key", "content_type", "byte_size", "sha256"}
            assert body["lease_token"] == LEASE.lease_token and body["content_type"] == "image/png"
            intent_id = str(UUID(int=len(prepared) + 1))
            prepared[intent_id] = body
            digest = body["sha256"]
            if body["slot_kind"] == "registered_page":
                # 同一尝试已确认的整页没有 URL，仍然决定后续裁图都使用直传。
                assert digest == hashlib.sha256(png).hexdigest()
                if page_verified:
                    return reply({"intent_id": intent_id, "expected_sha256": digest, "verified": True}, 201)
            return reply({
                "intent_id": intent_id, "expected_sha256": digest, "verified": False, "upload_method": "PUT",
                "upload_url": f"{OBJECTS}/fixtures/{intent_id}?X-Amz-Signature=synthetic",
                "expires_at": (datetime.now(UTC) + timedelta(seconds=60)).isoformat(),
                "upload_headers": {"Content-Type": "image/png", "Content-Length": str(body["byte_size"]), "If-None-Match": "*",
                                   "X-Amz-Checksum-SHA256": base64.b64encode(bytes.fromhex(digest)).decode()},
            }, 201)
        if path.endswith("/commit"):
            intent_id = path[len(INTENT_PATH) + 1:].removesuffix("/commit")
            assert body == {"lease_token": LEASE.lease_token} and intent_id in uploaded
            committed.append(intent_id)
            return reply({"intent_id": intent_id, "expected_sha256": prepared[intent_id]["sha256"], "verified": True})
        assert path == RESULT_PATH
        results.append(req.data)
        if len(results) == 1:
            raise ConnectionError("lost result response")
        return reply({})

    def object_storage(req, *, timeout):
        intent_id = urlsplit(req.full_url).path.rsplit("/", 1)[-1]
        data = prepared[intent_id]
        assert req.method == "PUT" and req.host == "objects.example" and 0 < timeout <= 120
        assert {key.lower() for key, _ in req.header_items()} == {
            "content-type", "content-length", "if-none-match", "x-amz-checksum-sha256",
        }
        assert hashlib.sha256(req.data).hexdigest() == data["sha256"] and len(req.data) == data["byte_size"]
        uploaded[intent_id] = req.data
        return reply({})

    monkeypatch.setattr(api, "_open_request", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", object_storage)
    runner._process_registration(register_task(), LEASE)
    legacy.assert_not_called()
    keys = {(entry["slot_kind"], entry["slot_key"]): intent_id for intent_id, entry in prepared.items()}
    assert list(keys) == [("registered_page", "page"), ("grading_group_crop", GROUP_ID), ("question_crop", QUESTION), ("question_crop", GROUP_CHILD)]
    assert list(uploaded) == committed == list(prepared)[int(page_verified):]
    assert len(results) == 2 and results[0] == results[1]
    result = json.loads(results[0])
    assert result["registered_upload_intent_id"] == keys["registered_page", "page"]
    assert "registered_file_asset_id" not in result
    ordinary, child, missing = result["segments"]
    assert all("file_asset_id" not in row for row in result["segments"])
    assert ordinary["upload_intent_id"] == keys["question_crop", QUESTION]
    assert child["upload_intent_id"] == keys["question_crop", GROUP_CHILD]
    shared = child["normalized_bbox"]["grading_group"]
    assert shared == missing["normalized_bbox"]["grading_group"]
    assert shared["id"] == GROUP_ID and shared["question_ids"] == [GROUP_CHILD, GROUP_ONLY]
    assert shared["upload_intent_id"] == missing["upload_intent_id"] == keys["grading_group_crop", GROUP_ID]
    assert "file_asset_id" not in shared and missing["normalized_bbox"]["answer_scope"] == "grading_group"


@pytest.mark.parametrize(("status", "code"), [(501, "registration_upload_unavailable"), (404, "route_not_found"), (None, None)])
def test_registration_legacy_result_keeps_original_fields_and_fingerprint(
    monkeypatch: pytest.MonkeyPatch, status: int | None, code: str | None,
) -> None:
    worker = new_client(monkeypatch, direct=status is not None)
    runner, _ = register_runner(monkeypatch, worker)
    legacy = Mock(side_effect=lambda _task, _owner, _id, name, png, **_kwargs: {"id": name, "hash_sha256": hashlib.sha256(png).hexdigest()})
    monkeypatch.setattr(worker, "upload_asset", legacy)
    signed, results = [], []

    def gateway(req, *, timeout):
        path, body = urlsplit(req.full_url).path, json.loads(req.data)
        if path == INTENT_PATH:
            signed.append((body["slot_kind"], body["slot_key"]))
            raise failed(status, code)
        assert path == RESULT_PATH
        results.append(body)
        return reply({})

    monkeypatch.setattr(api, "_open_request", gateway)
    runner._process_registration(register_task(), LEASE)
    assert signed == ([('registered_page', 'page')] if status is not None else [])
    assert [call.args[3] for call in legacy.call_args_list] == ["registered.png", "grading-group-0001.png", "segment-0001.png", "segment-0002.png"]
    (result,) = results
    ordinary, child, missing = result["segments"]
    assert "registered_upload_intent_id" not in result and result["registered_file_asset_id"] == "registered.png"
    assert [row["file_asset_id"] for row in (ordinary, child, missing)] == ["segment-0001.png", "segment-0002.png", "grading-group-0001.png"]
    assert all("upload_intent_id" not in row for row in result["segments"])
    assert child["normalized_bbox"]["grading_group"]["file_asset_id"] == "grading-group-0001.png"
    assert "upload_intent_id" not in child["normalized_bbox"]["grading_group"]
    stable_bytes = json.dumps({"registered": result["registered_sha256"], "segments": result["segments"]}, sort_keys=True).encode()
    assert result["result_version"] == "sha256:" + hashlib.sha256(stable_bytes).hexdigest()


@pytest.mark.parametrize(("status", "code", "allow_first"), [
    (403, "registration_upload_unavailable", False), (501, "capture_decode_upload_unavailable", False),
    (404, "registration_run_not_found", False), (501, "registration_upload_unavailable", True),
])
def test_registration_never_changes_to_proxy_after_permission_or_later_slot_failure(
    monkeypatch: pytest.MonkeyPatch, status: int, code: str, allow_first: bool,
) -> None:
    worker = new_client(monkeypatch)
    runner, _ = register_runner(monkeypatch, worker)
    legacy = Mock()
    monkeypatch.setattr(worker, "upload_asset", legacy)
    requests = []

    def gateway(req, *, timeout):
        assert urlsplit(req.full_url).path == INTENT_PATH
        body = json.loads(req.data)
        requests.append(body["slot_kind"])
        if allow_first and len(requests) == 1:
            return reply({"intent_id": str(UUID(int=1)), "expected_sha256": body["sha256"], "verified": True}, 201)
        raise failed(status, code)

    monkeypatch.setattr(api, "_open_request", gateway)
    with pytest.raises(api.APIError, match=f"api_request_failed:{status}"):
        runner._process_registration(register_task(), LEASE)
    assert requests == (["registered_page", "grading_group_crop"] if allow_first else ["registered_page"])
    legacy.assert_not_called()
