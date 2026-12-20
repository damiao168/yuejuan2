# 图像阅卷 v3 协议

## 学生观察

此契约覆盖 Go 网关调用 `POST /grading/observe-image-v3` 的内部图像观察路径。请求使用服务凭据，`Idempotency-Key` 必须与 `request_id` 相同。Go 网关发送原始裁片、冻结题干和模型连接配置。观察阶段只生成学生作答事实，与后续冻结量规比较和评分结算分开。

请求及成功响应的 JSON Schema 与合成样本保存在本目录。Python 测试使用真实 HTTP 路由和替身模型，对照样本检查响应和参考材料拒绝规则。Go 测试通过真实观察协调器和 HTTP 适配器，逐字段比对请求，并读取相同的合成响应。浏览器只消费网关提供的业务投影。

JSON Schema 定义消息形状。运行时还需验证 PNG 内容及 SHA-256、请求标识、冻结输入、成员证据归属、归一化边框和模型绑定。当前新观察使用 `student-observation-v3-20261022-r4`，历史观察的提示词版本兼容规则由实际读取器维护。

模型绑定使用 `contract.json` 声明顺序的字符串数组。移除基地址末尾所有斜杠，再按 Go `encoding/json.Marshal` 写为无额外空格的 UTF-8 JSON，`<`、`>`、`&`、U+2028 和 U+2029 使用小写 Unicode 转义。对所得字节计算 SHA-256，输出小写十六进制。密钥和能力探测版本不参与观察绑定计算。

## 冻结量规判分

`POST /grading/grade-image-v3` 接收已绑定的单题裁片，可以携带学生文字、已保存观察和冻结参考材料。观察由不同模型生成时，请求携带原观察的来源绑定。服务返回每个量规点的判断和学生证据，网关按冻结量规重建建议分，教师仍需确认。请求和响应 Schema 以及 Go、Python 共用的合成样本由 `contract.json` 的 `operations.grade` 列出。

观察和判分提示词按版本存放在 `ai-services/prompts/image-v3/`。服务启动时核验 `ai-services/prompts/manifest.json` 的 `image_v3_files`，自定义提示词目录也需要提供这组文件及清单。旧版判分和前缀缓存版继续使用各自的消息顺序。

## 模型探测

Go 网关通过受服务凭据认证的 `POST /grading/probe-image-v3` 查询所选模型的图像能力。`Idempotency-Key` 对应 `request_id`，响应使用 `grading-image-v3`。请求携带模型连接配置和可选的 `status_only`。省略 `status_only` 时主动探测，发送服务生成的合成色块。

`status_only=true` 只读当前配置绑定的图像能力记录，不向模型发送图片。生产评分进程通过 Redis 共享记录，开发测试单进程未配置共享回执时只查本地缓存。成功查询返回 `passed`、`failed` 或 `not_checked`，响应头 `Idempotent-Replay` 为 `true`，即使 `cache_hit` 为 `false`。主动探测成功返回模型版本、探测提示词版本和用量。Go 核对响应版本、请求标识和当前配置绑定。
