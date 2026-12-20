# Nginx 上游 Host 边界

三份配置的 `proxy_pass` 都使用固定 upstream。API 通过认证身份和业务作用域区分租户，静态 Web 服务不依赖公网域名选择内容，因此代理发送 `Host $proxy_host`，不把客户端的 Host 交给上游。`$proxy_host` 来自 `proxy_pass`，实际分别是 `edugrade_api`/`edugrade_web`、`story056_api`/`story056_web`、`story060_api`/`story060_web`。

每个代理 location 同时清空 `X-Forwarded-Host` 和 `Forwarded`，防止通过另一种头把外部 authority 送到上游。`proxy_set_header` 在当前层有任何声明时就停止继承，不能只在 server 层清空后让 location 另加其他头。前端仍通过同源 `/api/` 请求，Nginx 默认 `proxy_redirect` 处理 upstream authority 的绝对重定向。主代理的读超时及兼容接口见 [API 代理超时](../README.md#api-代理超时)。

`server_name _` 仍接收未知域名，测试网关也继续支持随机宿主端口。这项约束保护上游收到的 authority，不代表公网入口已经实施域名 allowlist 或 TLS；真实公网域名应由部署入口配置决定。

回环合成验收使用已安装的 Nginx（Windows 可使用官方便携版）：

```powershell
python .\infra\docker-compose\nginx\tests\check_proxy_authority.py --nginx C:\tools\nginx\nginx.exe
```

测试把 listener 和 upstream 地址替换为回环端点，验证 API、前端、健康路由、安全头、未知 Host、伪造转发头及绝对重定向。另一轮把读超时映射成毫秒级值，用延迟响应区分路由，并确认 SSE 在上游完成前收到首条事件。Docker DNS、Linux 镜像和真实浏览器仍需 Compose 端到端验证。

## API 容量保护

同一边缘代理实例的普通 API 共用 128 个在途请求额度。入站速率为每秒 120，允许 240 个请求的短时突发。超限立即返回 HTTP 429 和 `edge_overloaded`。登录、令牌登录和微信登录继续由网关执行各自的限流。静态资源及健康检查使用各自的公开路由。

额度按实例计算，客户端 IP、Host 和转发头均不参与计数。上线时用学校的上传、查分和阅卷混合负载核对拒绝比例及代理、网关的承载量。配置变更放行前先执行 `nginx -t`。回环测试缩小同一份配置的数值，验证超限、恢复、登录可达和应用自身的 429 保留。
