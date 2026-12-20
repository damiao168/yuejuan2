from __future__ import annotations

import base64
import hashlib
import io
import json
from contextlib import nullcontext
from datetime import UTC, datetime, timedelta
from types import SimpleNamespace
from unittest.mock import Mock
from urllib import error
from urllib.parse import urlsplit

import pytest
from edugrade_worker_runtime import TaskLeaseContext
from page_processing import api
from page_processing import runner as runner_module
from page_processing.config import Config, load_config

GATEWAY = "https://gateway.example"
OBJECTS = "https://objects.example"
CAPTURE_ID = "8ade90a8-3080-47fa-a0d0-8d2573eac074"
INTENT_ID = "7f5fe735-00ff-4462-ab3d-b7e30fc23a7e"
OTHER_INTENT_ID = "c19983f1-b227-4ec8-97dd-4affecdac42d"
LEASE = TaskLeaseContext("task", "lease", "page-processing", "instance", trace_id="c" * 32)
INTENT_PATH = f"/api/v1/internal/capture/files/{CAPTURE_ID}/upload-intents"
COMMIT_PATH = f"{INTENT_PATH}/{INTENT_ID}/commit"
RESULT_PATH = f"/api/v1/internal/capture/files/{CAPTURE_ID}/result"
PNG = b"synthetic capture page"
DIGEST = hashlib.sha256(PNG).hexdigest()


def response(payload: dict, status: int) -> io.BytesIO:
    reply = io.BytesIO(json.dumps(payload).encode())
    reply.status = status
    reply.headers = {"Content-Type": "application/json"}
    return reply


def http_error(status: int, code: str) -> error.HTTPError:
    reply = response({"error": {"code": code}}, status)
    return error.HTTPError(GATEWAY, status, "fixture", reply.headers, reply)


def intent(*, verified: bool = False) -> dict:
    payload = {"intent_id": INTENT_ID, "expected_sha256": DIGEST, "verified": verified}
    if not verified:
        payload.update({
            "upload_url": OBJECTS + "/fixtures/page.png?X-Amz-Signature=synthetic",
            "upload_method": "PUT",
            "upload_headers": {"Content-Length": str(len(PNG)), "Content-Type": "image/png", "If-None-Match": "*",
                               "X-Amz-Checksum-SHA256": base64.b64encode(bytes.fromhex(DIGEST)).decode()},
            "expires_at": (datetime.now(UTC) + timedelta(seconds=80)).isoformat(),
        })
    return payload


def client(monkeypatch: pytest.MonkeyPatch) -> api.Client:
    monkeypatch.setenv("EDUGRADE_WORKER_OBJECT_ORIGIN", OBJECTS)
    monkeypatch.delenv("EDUGRADE_WORKER_OBJECT_CA_FILE", raising=False)
    return api.Client(GATEWAY, "platform", "worker", "fixture", token="gateway-token")


def upload(worker: api.Client, *, allow_legacy: bool = False) -> tuple[str, str] | None:
    return worker.upload_capture_pdf_page(CAPTURE_ID, 7, PNG, width=100, height=200, lease=LEASE, allow_legacy=allow_legacy)


@pytest.mark.parametrize("put_outcome", ["stored", "already_stored", "lost_response"])
def test_direct_upload_confirms_the_same_intent_without_gateway_headers(
    monkeypatch: pytest.MonkeyPatch, put_outcome: str,
) -> None:
    worker = client(monkeypatch)
    gateway_calls = []

    def gateway(req, *, timeout):
        assert req.method == "POST" and req.host == "gateway.example"
        headers = {name.lower(): value for name, value in req.header_items()}
        assert headers["authorization"] == "Bearer gateway-token"
        assert all(headers[name.lower()] == value for name, value in LEASE.capability_headers().items())
        path = urlsplit(req.full_url).path
        gateway_calls.append(path)
        if path == INTENT_PATH:
            assert json.loads(req.data) == {
                "lease_token": LEASE.lease_token, "source_index": 7, "content_type": "image/png",
                "byte_size": len(PNG), "sha256": DIGEST, "pixel_width": 100, "pixel_height": 200,
            }
            return response(intent(), 201)
        assert path == COMMIT_PATH and json.loads(req.data) == {"lease_token": LEASE.lease_token}
        if put_outcome == "lost_response" and gateway_calls.count(COMMIT_PATH) == 1:
            raise ConnectionError("commit response lost")
        return response(intent(verified=True), 200)

    def object_storage(req, *, timeout):
        assert req.host == "objects.example" and req.method == "PUT" and req.data is PNG
        assert 0 < timeout <= 120
        assert {name.lower(): value for name, value in req.header_items()} == {
            name.lower(): value for name, value in intent()["upload_headers"].items()
        }
        if put_outcome == "already_stored":
            raise http_error(412, "PreconditionFailed")
        if put_outcome == "lost_response":
            raise ConnectionError("PUT response lost")
        return response({}, 200)

    monkeypatch.setattr(api, "_open_request", gateway)
    monkeypatch.setattr(worker._file_downloads, "_object_open", object_storage)
    assert upload(worker) == (INTENT_ID, DIGEST)
    expected = [INTENT_PATH, COMMIT_PATH]
    if put_outcome == "lost_response":
        expected.append(COMMIT_PATH)
    assert gateway_calls == expected


def test_already_verified_intent_does_not_use_another_put_or_commit(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    sender = Mock(return_value=response(intent(verified=True), 201))
    put = Mock()
    monkeypatch.setattr(api, "_open_request", sender)
    monkeypatch.setattr(worker._file_downloads, "_object_open", put)
    assert upload(worker) == (INTENT_ID, DIGEST)
    assert sender.call_count == 1
    put.assert_not_called()


@pytest.mark.parametrize(("status", "code", "allow_legacy", "falls_back"), [
    (501, "capture_decode_upload_unavailable", True, True),
    (404, "route_not_found", True, True),
    (501, "capture_decode_upload_unavailable", False, False),
    (501, "other_unavailable", True, False),
    (404, "capture_file_not_found", True, False),
    (403, "capture_decode_upload_unavailable", True, False),
])
def test_capture_pdf_fallback_requires_first_sign_and_matching_error(
    monkeypatch: pytest.MonkeyPatch, status: int, code: str, allow_legacy: bool, falls_back: bool,
) -> None:
    worker = client(monkeypatch)
    monkeypatch.setattr(api, "_open_request", Mock(side_effect=http_error(status, code)))
    put = Mock()
    monkeypatch.setattr(worker._file_downloads, "_object_open", put)
    if falls_back:
        assert upload(worker, allow_legacy=allow_legacy) is None
    else:
        with pytest.raises(api.APIError) as caught:
            upload(worker, allow_legacy=allow_legacy)
        assert caught.value.status_code == status
    put.assert_not_called()


@pytest.mark.parametrize(("override", "status"), [
    ({"intent_id": "../other-file"}, 201),
    ({"expected_sha256": "wrong"}, 201),
    ({"verified": "true"}, 201),
    ({"upload_method": "POST"}, 201),
    ({}, 200),
])
def test_malformed_intent_cannot_start_object_upload(monkeypatch: pytest.MonkeyPatch, override: dict, status: int) -> None:
    worker = client(monkeypatch)
    sender = Mock(return_value=response({**intent(), **override}, status))
    put = Mock()
    monkeypatch.setattr(api, "_open_request", sender)
    monkeypatch.setattr(worker._file_downloads, "_object_open", put)
    with pytest.raises(api.APIError, match="capture_decode_upload_invalid_response"):
        upload(worker, allow_legacy=True)
    assert sender.call_count == 1
    put.assert_not_called()


@pytest.mark.parametrize("override", [{"intent_id": OTHER_INTENT_ID}, {"verified": False}, {"expected_sha256": "wrong"}])
def test_commit_must_verify_the_original_intent(monkeypatch: pytest.MonkeyPatch, override: dict) -> None:
    worker = client(monkeypatch)
    sender = Mock(side_effect=[response(intent(), 201), response({**intent(verified=True), **override}, 200)])
    monkeypatch.setattr(api, "_open_request", sender)
    monkeypatch.setattr(worker._file_downloads, "_object_open", Mock(return_value=response({}, 200)))
    with pytest.raises(api.APIError, match="capture_decode_upload_invalid_response"):
        upload(worker)
    assert sender.call_count == 2


def test_rejected_object_ticket_never_confirms_or_falls_back(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    wrong_origin = {**intent(), "upload_url": "https://untrusted.example/file?X-Amz-Signature=synthetic"}
    sender = Mock(return_value=response(wrong_origin, 201))
    put = Mock()
    monkeypatch.setattr(api, "_open_request", sender)
    monkeypatch.setattr(worker._file_downloads, "_object_open", put)
    with pytest.raises(api.APIError, match="capture_decode_object_upload_rejected"):
        upload(worker, allow_legacy=True)
    assert sender.call_count == 1
    put.assert_not_called()


def test_lost_result_response_reuses_the_original_result_and_lease(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    sender = Mock(side_effect=[ConnectionError("result response lost"), response({}, 200)])
    monkeypatch.setattr(api, "_open_request", sender)
    payload = {"task_id": LEASE.task_id, "lease_token": LEASE.lease_token, "result_version": "frozen",
               "pages": [{"upload_intent_id": INTENT_ID, "source_index": 1, "sha256": DIGEST}]}
    worker.complete(CAPTURE_ID, payload, lease=LEASE)
    initial, retry = (call.args[0] for call in sender.call_args_list)
    assert initial.full_url == retry.full_url == GATEWAY + RESULT_PATH
    assert initial.data == retry.data and json.loads(retry.data) == payload
    assert retry.get_header("X-edugrade-worker-lease-token") == LEASE.lease_token


@pytest.mark.parametrize(("content_type", "mode", "origin", "direct_result", "modern_calls"), [
    ("application/pdf", "auto", True, INTENT_ID, 2),
    ("application/pdf", "auto", True, None, 1),
    ("application/pdf", "auto", False, None, 0),
    ("application/pdf", "legacy", True, None, 0),
    ("image/tiff", "auto", True, None, 0),
])
def test_capture_uses_one_transport_per_task_and_preserves_legacy_receipt_hash(
    monkeypatch: pytest.MonkeyPatch, content_type: str, mode: str, origin: bool, direct_result: str | None, modern_calls: int,
) -> None:
    worker = Mock(spec=api.Client)
    worker.direct_output_configured = origin
    worker.download_to_tempfile.return_value = nullcontext(b"source")
    worker.upload_page.return_value = {"id": "legacy-file", "hash_sha256": DIGEST}
    worker.upload_capture_pdf_page.side_effect = lambda _id, index, *_args, **_kwargs: (
        ((INTENT_ID if index == 1 else OTHER_INTENT_ID), DIGEST) if direct_result else None
    )
    pages = [SimpleNamespace(index=index, png=PNG, width=100, height=200) for index in (1, 2)]
    decoded = SimpleNamespace(pages=iter(pages), page_count=len(pages), content_type=content_type)
    monkeypatch.setattr(runner_module, "open_decoded_document", lambda *_args, **_kwargs: nullcontext(decoded))
    monkeypatch.setattr(runner_module, "detect_barcodes", lambda _png, *, max_pixels: [])
    task = {"payload": {"capture_file_id": CAPTURE_ID, "download_url": "/source", "content_type": "application/pdf"}}
    config = Config(GATEWAY, "platform", "worker", "fixture", "instance", capture_pdf_output_mode=mode)
    runner_module.Runner(worker, config)._process_capture(task, LEASE)
    assert worker.upload_capture_pdf_page.call_count == modern_calls
    assert worker.upload_page.call_count == (0 if direct_result else 2)
    assert [call.kwargs["allow_legacy"] for call in worker.upload_capture_pdf_page.call_args_list] == [True, False][:modern_calls]
    result = worker.complete.call_args.args[1]
    references = ([{"upload_intent_id": INTENT_ID}, {"upload_intent_id": OTHER_INTENT_ID}]
                  if direct_result else [{"file_asset_id": "legacy-file"}] * 2)
    expected = [{"source_index": index, "sha256": DIGEST, "width": 100, "height": 200, "barcodes": [], **reference}
                for index, reference in enumerate(references, start=1)]
    assert result["pages"] == expected
    assert result["result_version"] == "sha256:" + hashlib.sha256(json.dumps(expected, sort_keys=True).encode()).hexdigest()


def test_unavailability_after_first_intent_aborts_the_task_without_proxy_upload(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    sender = Mock(side_effect=[response(intent(verified=True), 201), http_error(501, "capture_decode_upload_unavailable")])
    monkeypatch.setattr(api, "_open_request", sender)
    monkeypatch.setattr(worker, "download_to_tempfile", Mock(return_value=nullcontext(b"source")))
    legacy, complete = Mock(), Mock()
    monkeypatch.setattr(worker, "upload_page", legacy)
    monkeypatch.setattr(worker, "complete", complete)
    pages = [SimpleNamespace(index=index, png=PNG, width=100, height=200) for index in (1, 2)]
    decoded = SimpleNamespace(pages=iter(pages), page_count=2, content_type="application/pdf")
    monkeypatch.setattr(runner_module, "open_decoded_document", lambda *_args, **_kwargs: nullcontext(decoded))
    monkeypatch.setattr(runner_module, "detect_barcodes", lambda _png, *, max_pixels: [])
    task = {"payload": {"capture_file_id": CAPTURE_ID, "download_url": "/source"}}
    config = Config(GATEWAY, "platform", "worker", "fixture", "instance")
    # 本次尝试已选直传。第二页签发失败时，旧传输不能代替剩余页。
    with pytest.raises(api.APIError, match="api_request_failed:501"):
        runner_module.Runner(worker, config)._process_capture(task, LEASE)
    legacy.assert_not_called()
    complete.assert_not_called()
    assert [json.loads(call.args[0].data)["source_index"] for call in sender.call_args_list] == [1, 2]


def test_legacy_output_selector_can_be_configured_without_disabling_storage_origin(monkeypatch: pytest.MonkeyPatch) -> None:
    worker = client(monkeypatch)
    monkeypatch.setenv("EDUGRADE_PAGE_PROCESSING_CAPTURE_PDF_OUTPUT_MODE", "legacy")
    assert load_config().capture_pdf_output_mode == "legacy"
    assert worker.direct_output_configured is True
    monkeypatch.setenv("EDUGRADE_PAGE_PROCESSING_CAPTURE_PDF_OUTPUT_MODE", "unknown")
    with pytest.raises(ValueError, match="capture_pdf_output_mode"):
        load_config()
