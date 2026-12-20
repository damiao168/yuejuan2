"""通过文档专用 ASGI 入口核对学校模型的调用边界，合成响应不代表实际识别精度。"""

import asyncio
import json
from unittest.mock import AsyncMock, patch

import pytest
from grading_agent.model_runtime import ModelRuntime
from grading_agent.server import DocumentHTTPServer
from helpers import FakeModel, settings
from provider_stream import provider_stream, request_body
from test_template_analysis_v7_flow import request as template_request
from test_template_analysis_v7_flow import response as template_response
from test_template_analysis_v7_flow import with_observations

SCHOOL_KEY = "synthetic-school-vision-key"


@pytest.fixture
def school_page(monkeypatch):
    for name in ("PROMPT_VARIANT", "DIAGNOSTICS_DIR", "CAPTURE_CONTENT"):
        monkeypatch.delenv(f"EDUGRADE_TEMPLATE_ANALYSIS_{name}", raising=False)

    # 这些旧入口即使只返回空结果，也不能在学校模型成功、失败或缺席时重新启用。
    def reject_local_ocr(*_args, **_kwargs):
        pytest.fail("document template analysis attempted local OCR")

    monkeypatch.setattr("grading_agent.template_analysis_semantics.read_static_ocr", reject_local_ocr)
    monkeypatch.setattr("grading_agent.template_analysis.discover_fill_regions", reject_local_ocr)
    monkeypatch.setattr("grading_agent.template_analysis.review_forbidden_regions", reject_local_ocr)
    return {
        **template_request(),
        "managed_model": {
            "adapter_type": "openai_compatible", "base_url": "https://school-vision.example.test/v1",
            "api_key": SCHOOL_KEY, "provider_key": "school-vision",
            "model_name": "synthetic-vision", "model_version": "synthetic-vision-v1",
        },
    }


def analyze(page, *, authenticated=True, status=200):
    runtime = ModelRuntime(settings(), FakeModel())
    app = DocumentHTTPServer.build_app(runtime)
    body = json.dumps(page).encode()
    headers = [(b"content-type", b"application/json"), (b"content-length", str(len(body)).encode())]
    if authenticated:
        headers.append((b"authorization", f"Bearer {runtime.settings.service_token}".encode()))
    scope = {"type": "http", "method": "POST", "path": "/answer-sheet/analyze", "headers": headers}
    receive = AsyncMock(return_value={"type": "http.request", "body": body})
    send = AsyncMock()
    asyncio.run(app(scope, receive, send))
    start, end = (call.args[0] for call in send.await_args_list)
    assert start["status"] == status
    if not authenticated:
        receive.assert_not_awaited()
    assert runtime.model.calls == []
    assert SCHOOL_KEY.encode() not in end["body"]
    return json.loads(end["body"])


def analyze_with_provider(school_page, supplied, *, provider_status=200):
    if provider_status == 200:
        reply = {"choices": [{"finish_reason": "stop", "message": {"role": "assistant", "content": json.dumps(supplied)}}]}
    else:
        # 上游错误可能回显凭据，文档响应只能保留受控诊断。
        reply = {"error": {"message": SCHOOL_KEY}}
    # 默认 v7 只发一次带图请求。核对实际 HTTP 报文，避免仅凭服务自报的用量漏掉重发。
    with provider_stream(status=provider_status, body=json.dumps(reply).encode()) as stream:
        result = analyze(school_page)
    wire = b"".join(call.args[0] for call in stream.write.await_args_list)
    assert wire.startswith(b"POST /v1/chat/completions HTTP/1.1")
    assert b"Host: school-vision.example.test\r\n" in wire
    assert f"Authorization: Bearer {SCHOOL_KEY}\r\n".encode() in wire
    body = json.loads(request_body(stream))
    config = school_page["managed_model"]
    assert body["model"] == config["model_name"]
    image = body["messages"][1]["content"][1]
    assert image["type"] == "image_url"
    assert image["image_url"]["url"] == "data:image/png;base64," + school_page["page"]["data_base64"]
    assert SCHOOL_KEY not in json.dumps(body)
    assert result["versions"]["prompt"] == "answer-sheet-full-page-layout-v7-evidence-auto-map"
    assert result["status"] == "review_required"
    assert result["model_usage"]["request_count"] == 1
    assert result["model_identity"] == {key: config[key] for key in ("provider_key", "model_name", "model_version")}
    return result


@pytest.mark.parametrize("observed", ["15", "16"])
def test_default_template_analysis_checks_school_vision_observations_once(school_page, observed):
    supplied = with_observations(template_response("answer", "15"), labels=[observed], static="解答题", options="none")
    result = analyze_with_provider(school_page, supplied)
    assert result["semantic_status"] == "completed"
    row, = result["candidates"]
    assert row["origin"] == "model"
    assert not any(ref.startswith("local-semantic:") for ref in row["evidence_refs"])
    if observed == "15":
        assert row["printed_question_label"] == "15"
        assert row["semantic_check"] == "supported" and row["association_status"] == "associated"
        assert "MULTIMODAL_CONTENT_CONSISTENT" in row["reason_codes"]
    else:
        assert row["semantic_check"] == "needs_review" and row["association_status"] == "unassociated"
        assert "MODEL_OBS_ANSWER_LABEL_CONFLICT" in row["reason_codes"]
        assert "MULTIMODAL_CONTENT_CONSISTENT" not in row["reason_codes"]


def assert_geometry_only(result, school_page):
    row, = result["candidates"]
    assert row["proposed_bbox"] == school_page["candidates"][0]["bbox"]
    assert row["semantic_check"] == "not_evaluated"
    assert row["association_status"] == "unassociated" and row["printed_question_label"] is None


def test_template_provider_failure_retains_geometry_without_retry(school_page):
    result = analyze_with_provider(school_page, None, provider_status=503)
    assert result["semantic_status"] == "failed"
    assert result["semantic_error"]["upstream_http_status"] == 503
    assert_geometry_only(result, school_page)


def test_template_cannot_infer_missing_vision_evidence_from_a_proposed_label(school_page):
    # 旧格式已有题号和关联建议，但缺少 v7 观察字段。不能用本地识别或第二次调用补证。
    result = analyze_with_provider(school_page, template_response("answer", "15"))
    assert result["semantic_status"] == "failed"
    assert result["semantic_error"]["code"] == "model_output_invalid"
    assert_geometry_only(result, school_page)


def test_template_requires_auth_and_rejects_non_api_adapter(school_page):
    with patch("grading_agent.managed_model.public_json_transport") as transport:
        analyze(school_page, authenticated=False, status=401)
        school_page["managed_model"]["adapter_type"] = "local"
        analyze(school_page, status=400)
    transport.assert_not_called()


@pytest.mark.parametrize("model_field", ["omitted", "null"])
def test_template_without_school_model_never_borrows_a_global_model(school_page, model_field):
    # 内部几何诊断允许省略模型或显式传 null，两者都不能借用进程的全局模型推断题号。
    if model_field == "omitted":
        del school_page["managed_model"]
    else:
        school_page["managed_model"] = None
    with patch("grading_agent.managed_model.public_json_transport") as transport:
        result = analyze(school_page)
    transport.assert_not_called()
    assert result["semantic_status"] == "not_configured"
    assert result["model_usage"]["request_count"] == 0
    assert not any(result["model_identity"].values())
    assert_geometry_only(result, school_page)
