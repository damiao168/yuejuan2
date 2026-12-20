"""同步解析器在每次进度回调等待 ASGI 发送完成，避免在慢连接上堆积未发送的试卷内容。"""

import json
from concurrent.futures import CancelledError

import anyio
from starlette.responses import Response

from .errors import AgentError


class PaperStream(Response):
    media_type = "application/x-ndjson; charset=utf-8"

    def __init__(self, parser, payload, request_id, log):
        self.parser = parser
        self.payload = payload
        self.request_id = request_id
        self.log = log
        self.status_code = 200
        self.init_headers({"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Connection": "close"})

    async def __call__(self, scope, receive, send):
        # HTTP 200 表示已建立流，只有最后的 result 才表示完整解析成功。
        await send({"type": "http.response.start", "status": self.status_code, "headers": self.raw_headers})

        async def watch_disconnect():
            while True:
                if (await receive())["type"] == "http.disconnect":
                    group.cancel_scope.cancel()
                    return

        async with anyio.create_task_group() as group:
            group.start_soon(watch_disconnect)
            try:
                # 断连会取消同一作用域的模型 HTTPS 请求。同步解析退出之前仍保留限流名额。
                await anyio.to_thread.run_sync(self._parse, send)
            finally:
                group.cancel_scope.cancel()

    def _parse(self, send):
        def emit(kind, value):
            anyio.from_thread.check_cancelled()
            line = json.dumps({"type": kind, kind: value}, ensure_ascii=False, separators=(",", ":"))
            anyio.from_thread.run(send, {
                "type": "http.response.body",
                "body": line.encode("utf-8") + b"\n",
                "more_body": kind == "progress",
            })

        try:
            result = self.parser.parse(self.payload, progress=lambda value: emit("progress", value))
            emit("result", result)
            return
        except (CancelledError, BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            return
        except AgentError as exc:
            self.log("grading_agent_paper_parse_rejected", self.request_id, error_code=exc.code)
            error = {"status": exc.status, **exc.payload()}
        except Exception as exc:  # noqa: BLE001 - 已发送响应头，流内只返回固定错误。
            self.log("grading_agent_paper_stream_error", self.request_id, error_type=type(exc).__name__)
            error = AgentError("internal_error", "grading-agent operation failed", status=500).payload()
        try:
            emit("error", error)
        except (CancelledError, BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            return
