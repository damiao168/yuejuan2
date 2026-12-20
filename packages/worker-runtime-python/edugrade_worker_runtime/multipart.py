from collections.abc import Mapping
from urllib.request import Request
from uuid import uuid4


def set_multipart_file(
    req: Request,
    fields: Mapping[str, str],
    filename: str,
    content_type: str,
    data: bytes,
) -> None:
    """为上传请求设置表单，直接使用已有的文件字节。"""
    boundary = "----edugrade-" + uuid4().hex
    prefix = [
        f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n{value}\r\n'
        for name, value in fields.items()
    ]
    prefix.append(
        f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{filename}"\r\n'
        f"Content-Type: {content_type}\r\n\r\n"
    )
    # 元组保留原图片 bytes，也可在会话刷新后从头发送。显式长度让 urllib 不改用分块传输。
    body = ("".join(prefix).encode(), data, f"\r\n--{boundary}--\r\n".encode())
    req.data = body
    req.add_header("Content-Type", f"multipart/form-data; boundary={boundary}")
    req.add_header("Content-Length", str(sum(map(len, body))))
