# EduGrade Docker Compose 私有化部署

本目录提供本地私有化与预生产验收环境。完整升级、备份和恢复门禁见 [`docs/deployment/preproduction-runbook.md`](../../docs/deployment/preproduction-runbook.md)。

默认长期服务：

- `api-gateway`、`edugrade-worker`、`web-admin`、`nginx`
- `postgres`、`redis`、`minio`
- 内网 `grading-agent`

工具和可选服务：`db-migrate`、`minio-init`、OCR/图像质量/页面处理 Worker、Prometheus、Grafana，以及 `vector-search` profile 中的 Qdrant。

## 智能阅卷边界

`grading-agent` 只监听 Compose 内网 `8100`，使用 TLS，不映射宿主机端口，也不经过 Nginx 暴露。浏览器只能调用 API 网关。服务端通过已配置的 HTTPS API 调用获准的模型。`/health` 用于检查服务存活，`/ready` 用于检查模型连接就绪状态。

当前模型仍为影子建议：教师必须复核，作文和论述题仅保存影子结果，不允许自动发布最终成绩。

## 准备配置

```powershell
Set-Location infra\docker-compose
Copy-Item .env.example .env
```

至少替换：PostgreSQL、Redis、MinIO Root 与应用账号、Grafana 密码，以及长度不少于 32 字符且彼此不同的 `EDUGRADE_GRADING_AGENT_TOKEN`、`EDUGRADE_MATH_VERIFY_TOKEN`。启用外部阅卷时，配置供应商的 `EDUGRADE_GRADING_MODEL_API_KEY` 或使用文件型凭据。令牌只放在未提交的 `.env`，每个内部服务边界使用独立令牌。Qdrant 凭据仅在启用下文的向量服务时配置。

### 可选向量服务

Qdrant 当前没有生产业务向量读写链路，默认不启动、不占用宿主端口；示例中的 `EDUGRADE_QDRANT_URL` 与 `EDUGRADE_QDRANT_API_KEY` 留空。核心启动不等待 Qdrant，也不把它作为就绪依赖。网关仅在 URL 非空时发送 Qdrant 健康探测；配置 URL 本身不会启用向量检索业务。

确需启用本地容器时，在未提交的 `.env` 设置 `EDUGRADE_QDRANT_URL=http://qdrant:6333`、独立随机的 `EDUGRADE_QDRANT_API_KEY`（至少 32 字符），并加入 `COMPOSE_PROFILES=vector-search`；已有其他 profile 时用逗号追加。随后运行正常启动入口，或显式运行：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\init.ps1 -EnableVectorSearch
```

只启动向量容器的手工命令是 `docker compose --env-file .env -f docker-compose.yml --profile vector-search up -d qdrant`。预检会在 profile 启用或 URL 非空时校验密钥；直接启动容器也会拒绝空密钥或不足 32 字符的密钥。接入外部 Qdrant 时只填 URL 与密钥，不启用本地 profile。

既有部署不会自动改写 `.env`、停止原 Qdrant 容器或删除 `qdrant_data` 卷。继续使用的部署应显式加入 profile；暂不使用时清空 URL、移除该 profile，再按维护窗口手工停止旧容器。不要用 `down -v` 清理；卷内历史数据保留供后续恢复使用。

### 本地内部 TLS

`launch-local.ps1` 与 `scripts/init.ps1` 在镜像构建和启动部署服务前执行 `scripts/prepare-internal-tls.ps1`。从本目录可用同一个 Python 命令在 Linux 和 Windows 上校验证书。需要 Python 3.11+ 和 OpenSSL。OpenSSL 不在 PATH 时，可用 `--openssl` 或环境变量 `EDUGRADE_TEST_OPENSSL` 提供可执行文件的绝对路径。

```sh
python3 ../cli/edugrade_ops.py tls --env-file .env --compose-directory .
```

在 Windows PowerShell 中将 `python3` 改为 `python`。加 `--generate-local-if-missing` 可在符合下述条件时准备开发证书，与 Windows 初始化的首次生成条件一致。

在 local/development/dev/test 环境，默认 `certs` 目录完全不存在且五个挂载文件路径均为默认值时，初始化会为 Grading Agent 和数学验证服务生成两天有效的测试证书。每次预检均校验文件存在、私钥配对、有效期、内部 CA 信任链以及服务和健康 URL 的 DNS/IP SAN。宿主机 `EDUGRADE_*` 覆盖值优先于文件中的同名设置。自定义路径或非本地环境需要预先准备证书。目录不完整或证书无效时，预检停止并保留现场。

启用 API 网关内部 TLS 时，须同时配置监听端口、挂载在 `/run/secrets/api-tls` 下的证书和未加密私钥。Worker HTTPS URL 的 DNS 名或 IP 必须匹配相应类型的 SAN。本地 Worker 继续走 HTTP 时，预检对启用的 TLS 监听验证 `api-gateway` DNS SAN。组织 PKI 有中间 CA 时，将叶证书放在服务 PEM 首位，随后放入中间证书，并将受信任 CA 放在 `EDUGRADE_INTERNAL_CA_FILE` 指向的挂载文件中。API HTTPS 证书需事先签发。

所有跨容器的 Grading Agent 和数学验证连接都使用 HTTPS，包括 `local`/`development`/`test`。容器仍监听 `0.0.0.0`；不要打开仅限同一主机网络命名空间内 IPv4 回环地址的明文开发例外。

本地隔离开发可用已安装的 OpenSSL 生成两天有效的测试证书，在本目录执行：

```powershell
python .\scripts\generate-internal-test-certificates.py --environment local --output-dir .\certs --openssl D:\Anaconda3\Library\bin\openssl.exe
```

本地首次生成和轮换共用两天有效期。长期使用的本地开发环境可显式指定 `--days 365`，在新目录生成一年期 CA 和服务证书。工具允许 1–3650 天。

```powershell
python .\scripts\generate-internal-test-certificates.py --environment local --days 365 --output-dir .\certs\local-development-365d --openssl D:\Anaconda3\Library\bin\openssl.exe
```

上述 OpenSSL 路径只是当前 Windows 开发机示例，其他主机使用自己的安装路径；Ubuntu CI 自动寻找已安装的 `openssl`。输出目录必须不存在，脚本拒绝覆盖现有证书。已有 `certs` 的部署应在另一个新目录生成，并在未提交的 `.env` 中同步三个 `*_DIR` 路径，不要删除或覆盖正在使用的密钥。

已运行的默认本地开发环境可以从仓库根目录执行 `.\start-edugrade.cmd -RotateLocalCertificate -LocalCertificateDays 365`。轮换工具在 `certs/rotations/` 的新目录生成证书，验证证书、私钥、主机名和 Compose 配置，再切换各服务的证书目录。独立文档服务启用时也要切换它的证书。工具按原副本数重建正在运行的 CA 使用者并等待健康检查，失败后尝试恢复旧目录并重新检查。旧证书及私钥保留，切换期间可能短暂中断内部调用。

工具只允许 local/dev/development/test。自定义 API HTTPS、外置文档服务、组织 PKI 和正式环境须按原有组织证书流程协调轮换。不得跳过 TLS 验证。

使用覆盖文件或自定义项目名的本地环境，从本目录直接调用轮换脚本。按启动顺序为每个覆盖文件传入一次 `--compose-overlay`，路径相对于调用目录。若启动时用了 `-p`，通过 `--project-name` 传入相同项目名。以下命令仅适用于按该顺序启用两个覆盖文件的项目。

```sh
python ./scripts/rotate-local-tls.py --env-file .env --compose-directory . \
  --compose-overlay compose.grading-secrets.yml --compose-overlay compose.grading-receipts.yml --apply
```

不加 `--apply` 仅说明步骤。若旧服务恢复失败，保留 `.env.tls-rotation.json`，在原命令上加 `--recover` 重试。恢复时须使用相同的项目、文件顺序和环境覆盖。运行配置有差异或旧日志缺少项目与文件身份时，先人工核对原配置，避免按缺失密钥的配置重建。

只把 `internal-ca/ca.crt` 和各服务的 `server.crt` / `server.key` 挂载给对应服务；`private-ca` 包含签发私钥，绝不能挂载或作为 CI artifact。测试服务私钥在 POSIX 上是只读、可供不同非 root UID 读取，Windows 还需按本机 ACL 与 Docker 文件共享权限核实可读性。生产使用组织 PKI、受限密钥权限和轮换流程，不使用此脚本生成的测试 CA。

`.env.example` 已配置容器内证书路径、HTTPS URL 与 CA。健康探针使用证书 SAN 中的 Docker DNS 名 `grading-agent` / `math-verification-worker`，并验证 CA 和主机名；不使用跳过校验选项。

本地入口首次选择答卷处理模式后保存选择。`start-edugrade.cmd -ProcessingMode Enabled` 启用 OCR、图像质量和页面处理。`-ProcessingMode Disabled` 停用既有答卷处理 Worker。`-EnableOcr` 启动普通 OCR、数学识别、试卷公式识别和数学验证，`-EnableQuality` 与 `-EnableProcessing` 分别启动各自服务。可单独使用 `-EnableMathVerification`，也可通过 `COMPOSE_PROFILES` 选择相应服务。主观题队列由 `EDUGRADE_AI_GRADING_ENABLED` 随智能阅卷一同启用。

本地初始化为各处理能力分别建立或复用 platform 租户的受限服务账号，并验证 service 登录和注销。OCR 及公式、数学理解和验证使用 `ocr_worker`，图像质量使用 `image_quality_worker`，页面处理使用 `page_processing_worker`。每个账号只能持有对应角色，三个处理角色只授予 `worker:execute`。配置需使用不同用户名、platform 租户及至少 15 字符的独立密码。既有账号还须提供匹配的密码。自动建立账号只用于本地开发，正式环境由管理员配置。

升级到迁移 `000234` 时，默认用户名 `ocr_worker` 和 `image_quality_worker` 的合格平台服务账号会迁移至对应角色，并在下一次请求时重新登录。若 OCR 或图像质量使用自定义用户名或其他租户，部署管理员应在恢复 Worker 前核对配置，移除旧角色并分配唯一的对应服务角色。多个能力此前共用同一凭据的部署，应分别配置独立服务账号。通过外部 Secret 管理 Worker 凭据的部署同样需要核对凭据指向的账号和角色。服务登录通过后，仍需验收首份业务任务。

### 从既有部署升级

首次安装和升级均使用 `init.ps1`。升级前先验证数据库与部署配置备份。脚本会先构建包括 `db-migrate` 在内的本次镜像，再停止旧网关、内部评分服务和所有 Worker，随后执行迁移。应用就绪后按配置恢复之前运行的副本。使用 `-SkipBuild` 时先构建或载入与应用版本匹配的迁移镜像。构建或停止失败不会执行迁移。迁移失败时修正同一版本后重跑，或恢复已验证的旧备份再启动旧版本。日常 `docker compose up` 用于已完成迁移和对象存储初始化的部署。

升级时沿用原 Compose 项目名，才能继续使用原项目的数据库和对象存储卷。容器名由 Compose 生成，运维命令按服务查找，例如 `docker compose ps -q postgres` 或 `docker compose exec postgres pg_isready`。旧容器名仍可在本项目默认网络内作为 DNS 别名。

`edugrade-worker` 与网关使用同一个发布镜像，通过独立入口运行评分协调、试卷解析、Rubric 草拟、处理状态投影、事务 Outbox、文件巡检和后台清理。每个副本使用独立 PostgreSQL 连接池，内网 `9091` 提供存活检查与指标。`EDUGRADE_WORKER_POSTGRES_MAX_OPEN_CONNS` 和 `EDUGRADE_WORKER_POSTGRES_MAX_IDLE_CONNS` 默认分别为 5 与 2，连接预算按网关和各个 Worker 副本合计。Compose 默认启动一个副本。

`page-processing-worker` 默认内存上限为 `1g`（1 GiB），采集和试卷导入在校验文档页数和像素预算后逐页解码并上传。已有部署在 `.env` 显式设置 `EDUGRADE_PAGE_PROCESSING_MEM_LIMIT` 时，Compose 使用该值。

手动分批升级时，先升级网关，再升级 `image-quality-worker`。新 Worker 从统一队列领取已经激活的质检任务，旧 Worker 可继续使用原认领入口。需要回退网关时，先暂停新 Worker 的领取并排空正在处理的任务，再切回与旧网关配套的 Worker 版本。接续任务仍须使用原租约或按原有规则等待租约回收。

网关和独立 Worker 都按镜像内的兼容区间核对 `schema_migration`。当前区间仅包含该发布的最新版本，因此升级仍需要维护窗口。应用账号须能读取迁移账本。新增迁移后运行 `npm run sync:schema-version` 生成与评审过的兼容配置一致的代码。修改兼容区间要先验证新旧二进制与同一数据库双向读写。删列、删表适用先扩展结构、再迁移读写、最后清理的多次发布方式。

#### 可信代理与凭据密钥

主 Compose 为 nginx 固定 `EDUGRADE_PROXY_IP`（默认 `172.30.24.10`），网络使用 `EDUGRADE_COMPOSE_SUBNET`（默认 `172.30.24.0/24`）。网关的 `EDUGRADE_TRUSTED_PROXY_CIDRS` 必须仅包含该 nginx 的 `/32`，不能信任整个容器网段。若默认网段与主机路由冲突，三项一起调整；预检会核对地址归属。网关在请求入口统一解析来源，登录、公共学校查询和业务审计共用同一个 IP。nginx 的认证入口另按连接来源限速。

在同一主机运行多个项目时，为每个项目固定不同的 `COMPOSE_PROJECT_NAME` 或 `-p`，同时使用不同的宿主端口和互不重叠的容器网段。同步调整该项目的 nginx IP 和可信代理 `/32`。项目各自拥有默认网络和命名卷，证书及可写的主机绑定目录也应为各项目分别配置。

若 nginx 前还有 TLS 代理，应在 nginx 中仅对该代理地址配置 `set_real_ip_from` 和对应的 `real_ip_header`，并通过两台客户端核实后再开放流量。不能直接信任公网传来的转发头，否则会污染审计来源和来源限流。

Docker Desktop 转发及学校 NAT 可能把多名用户合并为同一来源地址，因此 nginx 不对认证入口按来源硬拒绝。网关仍在密码验证前原子预占账号与“账号/来源”组合额度；查不到真实账号的扫描另外受来源桶限制，但该桶不能阻止同出口其他真实账号登录。账号存在时采用服务端用户 ID 汇总用户名、手机号和工号别名的失败次数。上线验收仍应让两台不同来源客户端访问并核对 nginx 日志及审计 IP；此项需要部署网络实测，配置检查不能证明真实来源已保留。

首次安装由 `scripts/launch-local.ps1` 分别生成 `EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY` 和 `EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY`。手工部署也必须生成两份互不相同、至少 32 字符的随机秘密；示例值和旧公开模型主密钥在所有环境都被拒绝。密钥写入受保护的部署配置并纳入受控备份，不能提交仓库。

升级不会改写已有 `.env`。如果旧模型密钥是独立随机值，保留原值并新增独立证据 HMAC 密钥。若旧模型密钥是仓库公开默认值，应先在维护窗口备份数据库及旧配置、停用受影响模型配置，再生成新模型密钥并重新录入各供应商 API Key，确认凭据检测通过后启用。**不能只替换主密钥后继续使用旧密文**：旧密文无法用新密钥解密。怀疑公开密钥下的密文已泄露时，还须在供应商侧轮换 API Key。更换证据 HMAC 密钥会使原书签证据绑定失效，重新打开证据后使用新绑定，不影响正式成绩。

迁移 `000221` 还补充成绩表 RLS、证据引用保护与质量样本分池；升级前阅读 [成绩数据与质量样本维护](../../docs/engineering/grade-data-protection.md)，按其要求准备新盲投样本和重新校准。

登录限流首次写入时会把旧 Redis 字符串计数原子转换成带窗口标识的 hash，保留原计数与剩余有效期。同一 Redis 上的网关实例须一起升级，避免旧实例继续对 hash 执行 `INCR` 而进入降级状态。自定义 Redis ACL 需允许健康探针及单键脚本使用 `TYPE`、`HGET`、`HSET`、`HINCRBY`、`PTTL`、`PEXPIRE`、`DEL` 和脚本执行；升级后确认网关就绪检查通过，再恢复认证流量。

微信入口按来源和入口各自使用一分钟滑动窗口，原有固定窗口继续计数至过期。同一 Redis 上的网关需一起切换，旧二进制无法读取滑动窗口记录。自定义 Redis ACL 还需允许脚本使用 `TIME`、`ZREMRANGEBYSCORE`、`ZCARD`、`ZRANGE`、`ZADD`，并允许就绪探针访问 `edugrade:auth:wechat-limiter-health:*`。生产环境要求 `EDUGRADE_AUTH_LIMITER_FAIL_CLOSED=true`，Redis 故障时拒绝认证请求并返回 503。

先运行只读差异检查，报告仅列键名和受影响能力，不输出配置值：

```powershell
python .\scripts\check-upgrade-config.py
# 可选：生成独立的安全缺失项补丁，审阅后手工合并；不覆盖 .env 或已有补丁
python .\scripts\check-upgrade-config.py --patch-file .env.upgrade-defaults
```

配置调整后，从本目录运行部署预检，校验配置、Docker 和 Compose：

```sh
python3 ../cli/edugrade_ops.py preflight --env-file .env --compose-file docker-compose.yml
```

Windows 可使用 `python` 执行同一命令，也可运行 `scripts/preflight.ps1`。PowerShell 与 Linux 包装都把部署预检交给同一个 Python 入口。应用基础镜像缓存缺失默认发出警告，正式升级可指定 `--require-application-base-images`（PowerShell 对应 `-RequireApplicationBaseImages`）。

`.env` 不随仓库更新，升级后需要手工补齐以下新增项，否则 `preflight.ps1` 会直接拒绝启动。预检还会核对 `EDUGRADE_AI_PROMPT_VERSION` 与受治理提示词清单的版本，避免旧配置让评分服务反复重启：

- `EDUGRADE_QDRANT_API_KEY`：仅启用 `vector-search` profile 或配置 `EDUGRADE_QDRANT_URL` 时必填，至少 32 字符。容器与网关使用同一个值；默认核心部署可以保持空值或缺省。
- `EDUGRADE_OUTBOX_LOG_DISPATCH_ENABLED` 默认为 `true`，设为 `false` 可停用 Outbox 日志投递。修改后重新创建全部独立 `edugrade-worker` 副本。启用了内嵌 Worker 的部署重新创建承载内嵌 Worker 的全部 `api-gateway` 副本。数据库触发器的开关单独配置。详见 [可选 Outbox 配置](../../docs/deployment/preproduction-runbook.md#可选-outbox-配置)。
- 既有 `.env` 的 `EDUGRADE_AI_SERVICE_URL`、`EDUGRADE_INTERNAL_MATH_VERIFY_BASE_URL` 和两个 `*_HEALTH_URL` 改为示例中的 HTTPS 地址；补齐内部 CA、两个服务的证书/私钥路径和对应主机目录。主 Compose 的这两条链路不再允许本地环境省略 TLS；先准备并验证非 root 进程能读取证书，再升级服务。预检不会改写已有 `.env`。
- API 通过 `EDUGRADE_REDIS_USERNAME` 和 `EDUGRADE_REDIS_PASSWORD` 使用独立 ACL 用户。Redis 关闭默认用户，要求配置非空密码和不同于 `default` 的用户名。应用 ACL 禁止管理类和危险命令。
- production-like 环境必须设置 `EDUGRADE_REDIS_TLS_ENABLED=true`。将 Redis 服务证书按 `server.crt` / `server.key` 与签发 CA 的 `ca.crt` 放入 `EDUGRADE_REDIS_CERTS_DIR`，另将 CA 的 `ca.crt` 放入 `EDUGRADE_REDIS_CA_DIR`；`EDUGRADE_REDIS_TLS_CA_FILE` 应指向容器内 `/run/secrets/redis-ca/ca.crt`。服务证书必须包含内部 DNS 名 `redis`（或同步调整 `EDUGRADE_REDIS_TLS_SERVER_NAME`）。
- `EDUGRADE_POSTGRES_APP_USER` / `EDUGRADE_POSTGRES_APP_PASSWORD`：API 专用低权限登录账号；不能与迁移账号相同，密码至少 32 字符。
- `EDUGRADE_POSTGRES_TENANT_RLS=true`：所有 Compose 环境（包括本地）均需启用。API 的 `NOINHERIT` 登录账号依靠租户连接器切换到运行时权限角色。旧 `.env` 中的 `false` 必须改为 `true`，否则预检拒绝启动；不要通过给应用账号增加超级用户权限解决。
- `EDUGRADE_POSTGRES_ADMIN_DSN`：仅供 `db-migrate` 使用的迁移账号 DSN。该账号必须能创建/修改角色并授予成员关系（自托管 PostgreSQL 通常需要 `CREATEROLE`）；托管数据库若限制角色管理，需由平台管理员预先创建同等账号与授权。`EDUGRADE_POSTGRES_DSN` 必须改为上述 API 账号的 DSN，不能继续让 API 以 PostgreSQL superuser 或 `BYPASSRLS` 身份连接。
- `EDUGRADE_MINIO_ROOT_USER` / `EDUGRADE_MINIO_ROOT_PASSWORD`：只注入 MinIO 和 `minio-init`/备份恢复工具，不注入 API。
- `EDUGRADE_MINIO_APP_ACCESS_KEY` / `EDUGRADE_MINIO_APP_SECRET_KEY`：由 `minio-init` 创建并绑定到 `EDUGRADE_FILE_BUCKET` 的读写删与列举策略，API 只使用这组凭据。升级既有部署后应立即轮换旧 Root 凭据。
- production-like 环境必须设置 `EDUGRADE_MINIO_USE_SSL=true`。将 MinIO 服务证书按 `public.crt` / `private.key` 放入 `EDUGRADE_MINIO_CERTS_DIR`，将签发 CA 的 PEM 文件放入 `EDUGRADE_MINIO_CA_DIR`，并让 `EDUGRADE_MINIO_TLS_CA_FILE` 指向容器内的 `/run/secrets/minio-ca/ca.crt`。证书必须包含内部 DNS 名 `minio`（或同步调整 `EDUGRADE_MINIO_TLS_SERVER_NAME`）。证书目录已被 Git 忽略，禁止提交私钥。
- production-like 环境的 Worker/AI 链路必须启用内部 TLS。把内部 CA 放到 `EDUGRADE_INTERNAL_CA_DIR/ca.crt`，并分别为 `api-gateway`、`grading-agent`、`math-verification-worker` 签发含对应 Docker DNS SAN 的证书。API 证书放在 `EDUGRADE_API_TLS_CERTS_DIR`，Grading Agent 与数学验证证书放在各自的 `*_TLS_CERTS_DIR`；容器内证书/私钥路径写入对应 `*_TLS_CERT_FILE` / `*_TLS_KEY_FILE`。设置 API 内部监听端口（建议 `EDUGRADE_INTERNAL_TLS_PORT=8443`），并将 `EDUGRADE_INTERNAL_API_BASE_URL`、`EDUGRADE_AI_SERVICE_URL`、`EDUGRADE_INTERNAL_MATH_VERIFY_BASE_URL` 和两个内部健康 URL 改为 `https://`。模型 API 使用 HTTPS。内部 CA 和服务私钥目录均已被 Git 忽略。

`EDUGRADE_INTERNAL_BIND_HOST` 默认为 `127.0.0.1`。数据面端口默认只监听回环，仅 nginx 对外。各服务的 `EDUGRADE_*_MEM_LIMIT`、`EDUGRADE_*_CPU_LIMIT`、`EDUGRADE_DB_MIGRATE_CPUS`，以及 `EDUGRADE_CONTAINER_LOG_MAX_*` 和 `EDUGRADE_PAGE_PROCESSING_HEARTBEAT_*` 均有默认值。主 Compose 预检会在合并覆盖文件后核对基础服务的 CPU 和内存上限为正值。各上限按容器实例计算，`0.5` 表示半个逻辑 CPU。若需要从其他机器直连数据库或 MinIO 控制台，显式设置 `EDUGRADE_INTERNAL_BIND_HOST=0.0.0.0`（生产环境 preflight 会拒绝该值）。

production-like 部署还必须把 `.env.example` 中所有运行时镜像和 Dockerfile 基础镜像变量替换为 `registry/repository@sha256:<digest>`。API 的租户连接器会主动拒绝 `SUPERUSER` 或 `BYPASSRLS` 登录；迁移脚本创建无登录的 `edugrade_tenant_runtime` 权限角色，并把 API 账号加入该角色。本地开发仍可使用 tag；`preflight.ps1` 会在生产环境拒绝 tag、空值和格式不完整的 digest。应用镜像的正式 digest 来自 `Release immutable images` 工作流产物，不能从人类可读 tag 推断。

API 的 PostgreSQL 容量保护默认值为：最大连接 `10`、最大空闲连接 `5`、连接最长生命周期 `30m`、空闲回收 `5m`、单条语句超时 `60s`、锁等待超时 `5s`。可通过 `EDUGRADE_POSTGRES_MAX_*`、`EDUGRADE_POSTGRES_CONN_MAX_*`、`EDUGRADE_POSTGRES_STATEMENT_TIMEOUT` 和 `EDUGRADE_POSTGRES_LOCK_TIMEOUT` 调整；非法范围会使 API 启动失败。调整连接数前必须结合 PostgreSQL `max_connections`、API 副本数和后台工具连接预算，默认值不是容量验收结论。

外部阅卷使用 `EDUGRADE_GRADING_MODEL_BASE_URL`、`EDUGRADE_GRADING_MODEL_NAME` 和服务端 API Key。模型与提示词版本由 `EDUGRADE_AI_MODEL_VERSION` 和 `EDUGRADE_AI_PROMPT_VERSION` 配置，须与已评测的版本一致。

### Worker 对象直读与产物直传

默认由网关传输原件。确认网关与 Worker 均已升级，MinIO 已启用 TLS，且 Worker 能访问 Docker 内网的 MinIO 后，在 `.env` 设 `EDUGRADE_WORKER_OBJECT_ORIGIN=https://minio:9000`。使用 Compose 的默认 CA 挂载时，`EDUGRADE_WORKER_OBJECT_CA_FILE` 为 `/run/secrets/minio-ca/ca.crt`。直读使用由任务租约限定的单文件短效地址，无需给 Worker 配置 MinIO 访问密钥。Worker 校验文件长度和 SHA-256。撤回直读时清空来源配置并重建相关 Worker 容器。

图像质检 Worker 使用相同来源上传标准化 PNG。网关先为当前任务和尝试创建上传意图。Worker 使用签名 PUT 后通过原租约提交，网关核对对象大小与 MinIO 返回的完整 SHA-256。对象在提交前不会登记为可读资产。新 Worker 遇到明确声明不支持直传的网关时继续使用原上传入口。

停用直传时清空来源配置并重建质检 Worker。已发出的意图最多保留两分钟的签名窗口。网关或独立 Worker 的文件巡检运行时，专用回收路径在签名截止五分钟后清理未提交对象，普通巡检继续只报告。为使在途上传完成并清理旧桶中的意图，应保留原对象存储配置直到待件处理结束。

页面处理 Worker 在网关和数据库均升级至支持 `000280` 的版本后，可使用同一个可信来源直传采集 PDF 的解码 PNG。每页单独签名及核验，整份解码结果成功提交后才登记为可读资产。已核验页保留至当前任务尝试结束或租约到期，续租后的结果仍能提交。默认 `EDUGRADE_PAGE_PROCESSING_CAPTURE_PDF_OUTPUT_MODE=auto`。设置为 `legacy` 并重建页面处理 Worker 可切回代理上传，原件仍使用已配置的对象下载票据。

支持 `000281` 的网关还允许页面处理 Worker 直传配准整页、逐题切图和共享评分组图。产物只能对应任务冻结的题框或评分组，提交配准结果后才可读取。新 Worker 首次尝试明确遇到不支持的网关时，整项任务继续走原代理。人工修正预览沿用原上传方式。

### 轮询 Worker 健康与停机

常规 OCR、数学识别、试卷公式、画质和页面处理 Worker 的镜像包含健康探针。最近一次成功轮询（包括空队列）或网关确认的在途任务续租会刷新标记。探针反映轮询和续租通路，模型处理进度仍以任务状态为准。有效期默认 120 秒，使用 `EDUGRADE_WORKER_HEALTH_MAX_AGE` 配置。调整轮询、续租或请求超时后，应给标记留出相应余量。Compose 显示 `unhealthy` 时不会自动重启运行中的容器。

Compose 默认为这六个服务保留 15 分钟停机等待时间，可通过 `EDUGRADE_PYTHON_WORKER_STOP_GRACE_PERIOD` 调整。Worker 收到 SIGTERM 后让在途任务完成上报，随后退出。超过这段时间时 Docker 可以强制结束进程，由网关按租约到期规则恢复任务。调大主观题执行超时时，也应留出额外的结果上报时间。

数学等价校验服务在开始接收请求前预热两个独立的计算进程。排队和计算共用 `EDUGRADE_MATH_VERIFY_TIMEOUT_SECONDS`，默认 3 秒。一项计算超时只回收它使用的进程，每个进程正常处理 200 个请求后也会轮换。整个容器仍受 `EDUGRADE_MATH_VERIFY_MEM_LIMIT` 限制，默认 1 GiB。

### 采集原生分片

升级到 `000247` 后，可设置 `EDUGRADE_CAPTURE_NATIVE_MULTIPART=true` 为新采集会话启用 MinIO 分片。先启用 MinIO TLS，应用新的存储账号策略，让边缘代理允许续传分片路由接收 5 MiB，并验收桌面端按协商大小续传。原生会话在 PostgreSQL 保存分片摘要、回执与偏移，文件由 MinIO 保存。网关用私有临时文件核对每片摘要，合并后再从 MinIO 回读校验整个原件。部署时为网关临时目录预留每个并发请求约 5 MiB 空间。

清空开关只影响以后创建的会话。已经登记的会话需保留原对象存储地址与桶。未完成的原生会话创建满七天且无完成租约时，后台取消未合并分片。旧续传七天无进度时清理数据库暂存分片。两种会话均保留终态记录。先在隔离环境验证当前扫描流量和故障恢复，再在现场启用。

#### 旧 PostgreSQL 分块排空检查

1. 核对所有可能接收采集上传的网关实例和候选回退镜像，包括其他部署组和备用节点。将线上写入实例切到原生分片兼容版本，全部启用 `EDUGRADE_CAPTURE_NATIVE_MULTIPART=true` 并重建实例。逐组验证新会话以 5 MiB 协商且能完成，存量旧会话按原偏移继续。若仍有旧实例服务、旧配置被重新加载或回退关闭了开关，应用可能再次创建依赖 PostgreSQL 分块的会话，应重新排空。
2. 让已登记的旧会话继续上传和完成，或按现有过期规则由后台清理。检查命令读取主库的所有租户。两个未完成计数覆盖零偏移的旧会话以及租约过期但仍可接管的旧会话。分片行数还覆盖终态下的残留正文。计数非零时命令输出计数并返回非零退出码。保留旧表，终态残片须核实来源和文件登记情况后处理。

   在本目录启动一次性维护容器。通过当前终端的 `EDUGRADE_DATABASE_URL` 提供容器内可连接的主库 DSN，账号须能读取三个采集上传表并允许使用数据库的 `maintenance` 作用域。

   ```powershell
   docker compose run --rm --no-deps -T -e EDUGRADE_DATABASE_URL --entrypoint /usr/local/bin/reliability-repair edugrade-worker check-capture-legacy-upload-drain
   ```

3. `legacy_data_drained=true` 只表示读取时两个未完成计数和分片行数均为零。当前 `000247` 网关的旧上传、过期清理、采集批次取消及上传永久失败仍引用 `capture_upload_chunk`。schema 兼容范围只在启动时检查，无法阻止已运行的实例继续访问旧表。正式退役需有单独的收缩发布，在隔离环境验证新版本及可用回退镜像都能在移除旧表的 schema 下走完采集上传、失败恢复、过期清理和批次取消。维护窗口中确认备份可恢复，停止并排干仍可能访问旧表的进程，禁止旧镜像再次启动。收缩迁移须在自身事务内阻止会话、MinIO 登记和旧分片写入，重新检查排空条件后才能删表，发现存量就回滚。回退到依赖旧表的版本需要先按发布恢复流程恢复兼容的数据库与配置。

### 轮换模型凭据主密钥

迁移 `000241` 为存量模型配置补上 `legacy-v1` 密钥 ID，保留原密文。以下步骤使用新版本的网关、独立 Worker 和读库工具。数据库首次升级仍使用维护窗口。重加密步骤可在业务在线时运行。

1. 从已验证的数据库和密钥配置备份开始。保持原 `EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY`，按升级流程迁移数据库并更新所有进程。先确认模型调用正常。
2. 生成至少 32 字节且独立的随机密钥，分配未使用过的 ID，例如 `v2`。进入准备阶段时保持旧变量，设置 `EDUGRADE_MODEL_CREDENTIAL_KEYS=legacy-v1:,v2:<新密钥>`，重建或重启所有读取模型配置的进程。`legacy-v1:` 引用旧变量，排在首位时继续用旧密钥写入。部署通过 `*_FILE` 注入时，应让容器挂载对应文件，并清空同名内联值。
3. 全部进程加载两把密钥后，设置 `EDUGRADE_MODEL_CREDENTIAL_KEYS=v2:<新密钥>`，保留旧变量继续解密历史记录，再依次重建或重启进程。也可以用 `v2:<新密钥>,legacy-v1:<原密钥>` 完整配置列表，同时清空旧变量及其文件设置。列表第一项用于写入，其余为读取密钥。同一 ID 或同一密钥只能配置一次。旧密钥含逗号时保留原独立变量，以保持字节原样。
4. 确认所有写入进程已使用新密钥。在 `infra/docker-compose` 下，通过这次发布的 `edugrade-worker` 镜像启动一次性容器。命令沿用 Worker 的密钥配置和文件挂载。通过当前终端的 `EDUGRADE_DATABASE_URL` 提供容器内可连接的受限运行账号 DSN。自 `000307` 起，轮换命令以 `--tenant-id` 指定的学校执行，登录账号须能切换到 `edugrade_tenant_runtime`，不能是数据库所有者、超级用户或具备 `BYPASSRLS` 的角色。对每个租户先干跑，再加 `--apply`。默认每批 100 条，支持 1–500 条；写入会触发学校模型和指标投影刷新，数据库繁忙时可减小 `--batch-size`。

   ```powershell
   docker compose run --rm --no-deps -T -e EDUGRADE_DATABASE_URL --entrypoint /usr/local/bin/reliability-repair edugrade-worker rotate-model-keys --tenant-id $tenantId
   docker compose run --rm --no-deps -T -e EDUGRADE_DATABASE_URL --entrypoint /usr/local/bin/reliability-repair edugrade-worker rotate-model-keys --tenant-id $tenantId --apply
   ```

5. 命令覆盖禁用和归档配置，并保留凭据原值、业务版本和探测证据。失败时保留所有读取密钥并重跑。已成功提交的记录数会计入 `rotated`。另用具备全库读取权限的维护会话按 `tenant_id`、`encryption_key_id` 统计 `managed_model_api_config` 的全部行，确认所有旧 ID 的记录数为零。未设置租户范围的受限会话会返回空集，不能据此退役旧密钥。只用新密钥对每个租户干跑，确认解密检查通过且 `pending` 为零，再从在线配置移除旧密钥。保留历史备份所需的旧密钥，直到对应备份到期。

激活新密钥后，短期恢复使用当前版本和包含所有已写入 ID 的配置。若原密钥仍可信且需要恢复旧密钥写入，可在保留两把读取密钥的情况下将原密钥调回首位，待所有写入进程切换后重跑轮换。旧二进制回滚按前述升级流程恢复已验证的数据库和配置备份，当前精确 schema 门禁要求二进制和数据库版本匹配。

## 校验与初始化

```powershell
.\scripts\preflight.ps1
.\scripts\init.ps1
```

按需启用可选服务（账号密码必须先写入 `.env`）：

```powershell
.\scripts\init.ps1 -SkipBuild -EnableOcr
.\scripts\init.ps1 -SkipBuild -EnableQuality
.\scripts\init.ps1 -SkipBuild -EnableProcessing
.\scripts\init.ps1 -SkipBuild -EnableObservability
```

### 文字和公式识别模型

为文字识别、试卷公式和答题卡模板任务配置获准的多模态 API。模板区域坐标、定位标记与填涂格可独立进行几何测量，模型返回的题号、文字与公式仍需校验。验收使用合成或经许可的样本，需核对任务状态、页码、坐标、失败重试和人工复核路径。

日常统一从仓库根目录使用 `start-edugrade.cmd`，或等价的 PowerShell 入口（复用已保存的模型模式）：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\start-local.ps1
```

该命令复用已有镜像，不会无条件构建。依赖或源码确实发生变化时才执行：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\start-local.ps1 -Build
```

普通入口的 `-Build` 更新核心应用。首次启用 Worker 使用 `start-edugrade.cmd -EnableOcr` 等能力参数。核心镜像已核对来源时，构建这次所需的 Worker 镜像。

主 Compose 启用 AI 阅卷时，由独立 Go Worker 领取主观题任务。升级使用 `init.ps1` 或仓库根目录的 `start-edugrade.cmd -Build`。启动脚本核对新镜像的队列能力，并在迁移前按项目和服务标签停止旧 Python 消费者。旧任务按已有租约结算或恢复。需要回退时，恢复经核验的旧版配置和镜像，并按升级章节核对数据库备份与迁移兼容性。

每个副本单独消耗 CPU、内存和模型调用额度。扩容时观察队列滞留、失败重试和上游限流。[Compose 服务和副本](https://docs.docker.com/reference/compose-file/services/#container_name)

普通 OCR、数学识别、试卷公式、图像质量和页面处理服务使用镜像自带的 Worker 心跳探针。`db-migrate` 和 `minio-init` 是一次性任务，初始化脚本按运行退出状态判断结果。SearxNG 的 Compose 探针访问本地 `/healthz`，上游搜索可用性由实际检索验收。

Go 后台服务可在隔离环境按下式请求两个副本。先用 `init.ps1` 将所有 Go Worker 统一升级到包含评分恢复互斥机制的版本，再执行扩容。升级脚本按存量服务容器数量恢复 Go Worker，逐个确认就绪。

```sh
docker compose --env-file .env -f docker-compose.yml up -d --scale edugrade-worker=2 edugrade-worker
docker compose --env-file .env -f docker-compose.yml ps edugrade-worker
```

升级到支持试卷解析并发参数的 Worker 镜像后，可在独立覆盖文件设置每副本的并发数。使用 Docker Compose 命令启动该服务时，通过第二个 `-f` 参数载入覆盖文件。默认值为 1，有效范围为 1–8。两个副本各设为 2 时，最多同时处理四个试卷解析任务。按模型限流、内存和 PostgreSQL 连接预算确定并发值。

```yaml
services:
  edugrade-worker:
    command: ["--concurrency", "2"]
```

下列全部 profile 命令仅用于已配置所有服务账号和能力的开发/验收环境；不会替代日常启动预检：

```powershell
# 重建全部 Worker（包括 OCR）
powershell -ExecutionPolicy Bypass -File scripts\start-local.ps1 -AllProfiles -Build -BuildWorkers

# 只重建一个指定服务
powershell -ExecutionPolicy Bypass -File scripts\start-local.ps1 -AllProfiles -Build -BuildService ocr-worker
```

等价手工命令：

```powershell
docker compose --env-file .env -f docker-compose.yml up -d postgres redis minio
docker compose --env-file .env -f docker-compose.yml --profile tools run --rm db-migrate
docker compose --env-file .env -f docker-compose.yml --profile tools run --rm minio-init
docker compose --env-file .env -f docker-compose.yml up -d --build grading-agent api-gateway web-admin nginx
```

## 访问地址

- Web：`http://127.0.0.1:8088`
- API：`http://127.0.0.1:8080`
- MinIO Console：`http://127.0.0.1:9001`
- Qdrant：仅启用 `vector-search` profile 后为 `http://127.0.0.1:6333`

没有公开的 grading-agent 地址。需要诊断时使用：

```powershell
docker compose --env-file .env -f docker-compose.yml exec grading-agent python -c "import os,urllib.request; print(urllib.request.urlopen(os.environ['EDUGRADE_GRADING_AGENT_HEALTH_URL'],timeout=3).read().decode())"
docker compose --env-file .env -f docker-compose.yml exec grading-agent python -c "import os,ssl,urllib.parse,urllib.request; url=urllib.parse.urlsplit(os.environ['EDUGRADE_GRADING_AGENT_HEALTH_URL']); ready=urllib.parse.urlunsplit((url.scheme,url.netloc,'/ready','','')); print(urllib.request.urlopen(ready,context=ssl.create_default_context(cafile=os.environ['SSL_CERT_FILE']),timeout=5).read().decode())"
```

### 评分与文档服务独立部署

只配置学校托管 API 时，将全局模型的地址、名称、版本、密钥四项留空，适配器保留默认值。启用全局连接时同时填写 `EDUGRADE_GRADING_MODEL_BASE_URL`、`EDUGRADE_GRADING_MODEL_NAME`、`EDUGRADE_AI_MODEL_VERSION`、`EDUGRADE_GRADING_MODEL_API_KEY`，凭据可以改用下文的文件型配置。生产环境使用公开 HTTPS 端点。

默认由 `grading-agent` 同时处理评分和文档。启用独立部署时，在原 `COMPOSE_PROFILES` 中追加 `document-ai`，同时将 `EDUGRADE_DOCUMENT_AI_SERVICE_URL` 设为 `https://document-ai-service:8100`。API 网关与 Go Worker 将试卷解析、评分细则草拟、答题卡处理及 OCR 图片请求发往文档服务。评分服务只接收评分协议。两个服务使用同一镜像和服务令牌，分别检查就绪状态。

文档服务的证书应覆盖 `document-ai-service`，由内部 CA 签发。将 `server.crt`、`server.key` 放在 `EDUGRADE_DOCUMENT_AI_TLS_CERTS_DIR` 指定的目录，默认 `./certs/document-ai-service`。新的本地开发环境可以在首次初始化时生成。已有证书目录不会自动覆盖。可分别调整 `EDUGRADE_DOCUMENT_AI_WORKERS`、`EDUGRADE_DOCUMENT_AI_CPU_LIMIT`、`EDUGRADE_DOCUMENT_AI_MEM_LIMIT`。切回合并入口前先排空在途请求，同时移除配置中的专用地址和 profile，重新预检后启动。

### 评分进程与共享回执

主栈默认运行一个评分进程。评分和文档共用入口时，模型调用和文件解析使用各自的并发额度。容器探针请求 `/ready`，已配置的全局模型或共享回执依赖不可用时返回 503。仅使用学校托管 API 时，探针不向学校供应商发起测试请求。

生产、预生产及其他未明确标为开发测试的环境，即使仅启动一个评分进程，也必须配置共享回执。只有 `EDUGRADE_ENV` 为 `local`、`development`、`dev` 或 `test` 且只有一个评分进程时，允许使用进程内缓存。独立文档服务不需要回执凭据。升级现有环境时，先按下述步骤准备凭据并让预检通过，再停写、迁移和重建服务。

启用 Redis TLS，确认 `redis` 的证书可由 `EDUGRADE_REDIS_CA_DIR` 下的 `ca.crt` 验证。分别生成两份独立随机的 32 字节凭据，每份写成单行 64 位十六进制文本，使用只允许部署账号读取的文件。用 `EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD_HOST_FILE` 指定 Redis 专用口令文件，用 `EDUGRADE_GRADING_RECEIPT_KEY_HOST_FILE` 指定回执加密密钥文件。不要复用网关口令。

将 `-f compose.grading-receipts.yml` 加入现用 Compose 文件组合，先用单进程核对就绪和重放，再按实测负载调整 `EDUGRADE_GRADING_AGENT_WORKERS`。评分进程通过专用账号访问 `edugrade:grading:receipt:*`。回执默认保留 900 秒，按需设置 `EDUGRADE_GRADING_IDEMPOTENCY_TTL_SECONDS`。等待中的占位另计推理预算，超时的旧请求不能覆盖接管者的结果。启动时若配置不完整会拒绝启动，启用后 Redis 故障不会降级为进程内重试。

切换存储、轮换密钥或回退单进程前，停止新派发，等在途任务完成并核对结果不明的命令。所有副本应同时切换，旧密钥保留到旧回执过期。Redis 丢失数据、占位过期或供应商已接收但响应中断时，仍需由任务记录和供应商回执核对实际调用。

## 请求体上限

主 Compose 的 Nginx 默认限制请求体为 4 MiB，覆盖当前答卷分块的完整大小。只有文件上传、图文对话、答题卡调页序各使用独立的 110、14、20 MiB 上限。Go 网关仍校验实际请求大小及路由权限，普通 JSON 默认限制为 2 MiB。部署若调整网关的通用请求体或文件上传上限，需同时核对本文件目录下的 `nginx/nginx.conf` 与学校外层代理。

## API 代理超时

普通 API 的网关写期限默认 60 秒，可用 `EDUGRADE_HTTP_WRITE_TIMEOUT` 调整。同步评分、导出及流式对话等接口按已注册的请求方法和路由延长写期限。旧部署的显式设置仍会生效。主 Compose 的 Nginx 默认设置 60 秒的发送及读取空闲间隔，其中读超时计算相邻两次读取之间的间隔。

| 等待上游响应的空闲间隔 | 接口 |
| --- | --- |
| 120 秒 | 模板页分析、模板库视觉匹配、模型配置生成探测及已有配置更新 |
| 180 秒 | 答卷分块上传完成（120 秒处理预算及租约恢复时间） |
| 210 秒 | 学校助手对话 SSE，含网关 180 秒处理预算及返回超时响应的时间 |
| 270 秒 | 答题卡页序识别，包含识别客户端的 240 秒上限 |
| 780 秒 | 管理员模型对话、同步主观题评分与视觉探测、同步 Rubric 草拟、文件上传下载、答题卡批量打印、审计与成绩报表导出 |

学校助手的查询流在网关有 30 秒的总处理预算，代理保留 60 秒读空闲间隔，以便转发网关发出的超时事件。学校助手查询、学校助手对话及管理员对话的 SSE 事件到达代理后即向客户端转发。管理员对话的供应商请求默认允许等待 10 分钟。

学校助手的模型对话按租户和账号共享 Redis 并发名额，所有网关副本合计最多 5 路。超额返回 429，Redis 异常时返回 503。对话正常结束、失败或取消时归还本次名额，进程意外退出后不超过 4 分钟自动回收。这个限制适用于模型对话流，学校数据查询流沿用原处理规则。

可选的 `EDUGRADE_ASSISTANT_REQUESTS_PER_MINUTE` 对每个租户应用相同的学校助手请求上限，所有网关副本使用同一 60 秒滚动窗口。默认 `0`，可配置为 `1–10000`。启用时应在各副本配置同一值。一次对话可派发多次模型请求，每次分别占用额度。首个请求超额返回 HTTP 429，流开始后的超额以 SSE 错误结束，业务码为 `model_quota_exceeded`。Redis 无法确认额度时停止派发。该设置计数请求，日 Token、月费用和其他模型入口将由各自的门禁覆盖。

托管聊天的同步和流式接口另有一组共享名额，同一租户账号在所有网关副本合计最多 5 路。超额返回 429，Redis 异常返回 503。进程意外退出后，其占位在 14 分钟内到期。滚动切换时，须在所有副本启用新版本后核对全局并发上限。

可选的 `EDUGRADE_MANAGED_CHAT_REQUESTS_PER_MINUTE` 为通用托管聊天配置租户级滚动 60 秒请求额度，默认 `0`，可配置为 `1–10000`。同步、流式、文本和图像请求共用额度，学校助手使用独立配置。所有网关副本应配置同一值。真实供应商调用前检查额度，超额返回 HTTP 429（`model_quota_exceeded`），Redis 无法确认额度时返回 HTTP 503（`model_quota_unavailable`）。

## 内部指标

网关业务端口 `8080` 和可选的内部 TLS 业务端口不再提供 `/metrics`。Compose 显式启用独立的 `0.0.0.0:9091` 指标监听，仅供容器内网访问，不映射宿主机端口；三份 Nginx 配置均对 `/metrics` 返回 `404`。Prometheus 抓取 `http://api-gateway:9091/metrics`。指标端口只提供指标，不承载业务 API 或健康接口；现有 API 健康检查仍使用 `8080/health/ready`。

网关在此端口提供 Go 指标（如 `go_goroutines`、`go_memstats_heap_alloc_bytes`、`go_gc_duration_seconds`）和 Linux 进程指标（如 `process_resident_memory_bytes`、`process_open_fds`）。业务指标继续用注册路由模板；响应错误码和操作结果只展开固定值，其他非空标记归入 `other`。完整错误码仍可从 API 访问日志查找。评分调用指标 `edugrade_ai_grading_requests_total` 对 `ai_contract_version` 的 `v1`、`v2`、`v3` 均预置成功及失败的零值。

网关约每 30 秒采集 PostgreSQL 的队列深度、最老可领取任务等待时间和迟滞的 Worker 租约。只统计活动租户，未知队列与服务合并为 `other`。等待重试的任务计入队列深度，从允许再次领取时开始计算等待时间。仍持有任务的实例有至少一个租约超过两分钟未刷新时计入迟滞，同一服务、实例只计一次。Prometheus 抓取已采样的快照。快照超过 90 秒后暂停基于该快照的积压告警，并单独提示采样中断。连接池累计等待用 `edugrade_postgres_connection_wait_seconds_total`，按进程分别统计。

Prometheus 通过 Compose 服务 DNS 找到各 Go Worker，逐个抓取内网 `9091/metrics`。同一端口提供 `/health/live` 用于 Compose 检查。网关汇总共享队列，运行台批量读取最近失败尝试和实例心跳。

开启 `observability` profile 后，Prometheus 还会通过 `https://grading-agent:8100/metrics` 获取阅卷服务的模型熔断指标，并用 `EDUGRADE_INTERNAL_CA_DIR` 下的 `ca.crt` 验证服务证书。网关和阅卷服务分别统计本进程的熔断、拒绝和登记容量不足次数，指标不携带租户、模型或上游地址。`EduGradeModelProviderCircuitOpened` 会提示当前熔断或最近两分钟打开过的熔断，运维可结合对应服务日志核对影响范围。

原生进程默认 `EDUGRADE_METRICS_HOST=127.0.0.1`、`EDUGRADE_METRICS_PORT=0`，不启用额外监听，旧配置无需增加端口。需要本机抓取时显式设置空闲的非零端口。Compose 的容器端口固定为 `9091`，不受宿主机 `.env` 中同名变量覆盖，须与 Prometheus 配置一起维护。

升级时同时部署新网关与本目录的 Prometheus 抓取配置；回滚旧网关时也恢复对应的旧抓取配置。只回滚网关镜像会使 `9091` 抓取失败。观测配置不要求修改既有 `.env`。

主观题 Python 代理的容量结果属于历史版本。复跑该基线时，使用存档提交中的脚本、Compose 清单和对应镜像。当前 Go 队列的隔离链路用 STORY-060 验证。 [历史脚本](https://github.com/damiao168/yuejuan2/blob/8aa4c5c124db754bbc2ef1ef5708ca15fd75f35a/infra/docker-compose/scripts/measure-subjective-worker-concurrency.ps1)

STORY-060 账号夹具由独立的 `tools/story060-provision` 工具执行，只接受 `EDUGRADE_ENV=test`；生产 `api-gateway` 不再接受 `provision-story060-users` 子命令。隔离验收 Compose 显式构建 `services/api-gateway/Dockerfile` 的 `story060-provision` target，默认末尾 `runtime` target 仍仅打包生产网关与文件对账工具。

测量脚本默认还需要缓存的 `edugrade/story060-provision:local` 测试镜像，可在仓库根目录执行 `docker build --target story060-provision -f services/api-gateway/Dockerfile -t edugrade/story060-provision:local .` 准备，再用 `-ProvisionImage` 指定其他已构建版本。使用本地二进制时，分别传入 `-GatewayBinary` 与 `-ProvisionBinary`；后者将独立 Linux 工具挂载到缓存的网关镜像底座，不要求该底座自带新工具。报告记录两个可选二进制各自的 SHA-256。

部署配置与代理边界可单独验证：

```powershell
python .\scripts\test_metrics_isolation.py
python .\nginx\tests\check_proxy_authority.py --nginx C:\tools\nginx\nginx.exe
```

## 常用运维

需要独立学生域时启用 `student-portal` profile，将 HTTPS 入口的学生域指向回环端口 `8092`。该 profile 启动独立静态镜像、同源代理和学生专用会话网关，复用既有数据库和 Redis。可用 `EDUGRADE_STUDENT_EDGE_PORT` 调整回源端口。参见[学生端部署说明](../../apps/student-portal/README.md)。

定时文件巡检与 `file-reconcile` 工具在同一数据库内共享会话锁。一轮巡检占用一条连接，任务结束后释放。手动修复遇到正在进行的巡检会立即退出，待该轮结束后再重试。

```powershell
docker compose --env-file .env -f docker-compose.yml ps
docker compose --env-file .env -f docker-compose.yml logs -f api-gateway edugrade-worker grading-agent
.\scripts\smoke-test.ps1
.\scripts\backup.ps1
```

Linux 可从本目录运行 `sh ./scripts/smoke-test.sh`，或从仓库根目录运行 `python3 infra/cli/edugrade_ops.py smoke`。两端使用同一实现。通过 `--api-url`、`--public-url` 指定入口，`--skip-public` 仅检查网关。Windows 参数沿用 `-ApiUrl`、`-PublicUrl` 和 `-SkipPublic`。

Linux 可在维护窗口运行 `sh ./scripts/backup.sh`，也可从仓库根目录运行 `python3 -B infra/cli/edugrade_ops.py backup`。通过 `--compose-file`、`--env-file` 和 `--output-dir` 指定输入与输出。Windows 保留 `-ComposeFile`、`-EnvFile` 和 `-OutputDir`。备份会暂时停止 Compose 应用，执行前应准备好配置中的 MinIO 工具镜像。命令验证数据库、对象和 v3 清单后才发布备份目录。

需要验证认证时，通过环境变量提供 `EDUGRADE_SMOKE_TENANT_CODE`、`EDUGRADE_SMOKE_USERNAME` 和 `EDUGRADE_SMOKE_PASSWORD`。配置自定义 Cookie 名时同步提供 `EDUGRADE_SESSION_COOKIE_NAME`。非回环 API 的认证检查需要 HTTPS，并使用当前系统的信任证书。入口应直接返回探针响应，遇到重定向会结束验证。

停止服务不会删除数据：

```powershell
docker compose --env-file .env -f docker-compose.yml down
```

## 隔离恢复演练

`down -v` 会永久删除当前 Compose 项目的数据库和对象存储卷，只能在确认目标项目后用于一次性环境。日常升级不得执行。

在隔离项目中验收备份。将 `$backup`、`$drillCompose`、`$drillEnv` 和 `$drillProject` 设为已选定的备份目录、演练配置及项目名：

```powershell
.\scripts\verify-backup.ps1 -BackupDirectory $backup
.\scripts\restore-drill.ps1 -BackupDirectory $backup -ComposeFile $drillCompose -EnvFile $drillEnv -ExpectedComposeProject $drillProject
```

使用 Python 3.12 在仓库根目录运行 `python3 -B infra/cli/edugrade_ops.py verify-backup --backup-directory "$backup"`，Windows 使用 `python`。该命令离线校验 v3 清单、本地文件及对象引用。可传入 `--expected-environment` 和 `--expected-compose-project` 核对备份来源。

演练仅写入新建库和桶，核验通过后默认清理。有关接管、升级回退和在线容灾验收，见 [部署运维手册](../../docs/deployment/preproduction-runbook.md#11-隔离恢复验证)。

### 手动隔离恢复

手动恢复使用维护者选定的新库和新桶。先确认备份目录和非生产 Compose 项目，再从仓库根目录使用 Python 3.12 执行。以下示例可在 Windows 和 Linux 使用，Linux 的 Python 命令通常为 `python3`。

```sh
python -B infra/cli/edugrade_ops.py restore --backup-directory "backup-dir" --compose-file "drill/docker-compose.yml" --env-file "drill/.env" --expected-compose-project edugrade-drill --target-database restored_exam --target-bucket restored-exam --confirm-restore
```

命令从 v3 清单选取转储与对象，校验目标项目、MinIO 端点、迁移账本、对象字节和数据库引用。成功后输出 JSON 核验结果并保留库和桶。中途失败也会保留已创建的资源，供维护者检查。目标重名时创建失败，重试时使用新的目标名。主库、主桶及生产恢复继续使用现有 PowerShell 恢复流程。

## 外部模型服务凭据

### 使用 Compose 文件型凭据

在私有 `.env` 中填写所用覆盖文件对应的 `*_HOST_FILE`，清空相应内联变量。工作目录可以在仓库外。文件源使用绝对路径，或使用相对主 Compose 文件目录的路径。文件正文为单行 UTF-8，不带 BOM，最多 8192 字节，可以用 LF 或 CRLF 结尾。Python 服务凭据正文不得包含空白字符。阅卷和数学验证 token 各自至少 32 个字符，使用独立值。

| 覆盖文件 | 宿主机路径变量 | 读取凭据的服务 |
| --- | --- | --- |
| `compose.app-secrets.yml` | `EDUGRADE_POSTGRES_DSN_HOST_FILE`、`EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY_HOST_FILE`、`EDUGRADE_BARCODE_HMAC_KEYS_HOST_FILE` | API 网关、Go 后台 Worker |
| `compose.app-secrets.yml` | `EDUGRADE_POSTGRES_ADMIN_DSN_HOST_FILE`、`EDUGRADE_POSTGRES_APP_PASSWORD_HOST_FILE` | 数据库迁移器 |
| `compose.redis-secrets.yml` | `EDUGRADE_REDIS_PASSWORD_HOST_FILE` | Redis 的启动和健康探针、API 网关 |
| `compose.grading-receipts.yml` | `EDUGRADE_GRADING_RECEIPT_REDIS_PASSWORD_HOST_FILE`、`EDUGRADE_GRADING_RECEIPT_KEY_HOST_FILE` | 专用口令供 Redis 和评分服务使用，加密密钥仅挂载给评分服务 |
| `compose.grading-secrets.yml` | `EDUGRADE_GRADING_SERVICE_TOKEN_HOST_FILE` 对应内联变量 `EDUGRADE_GRADING_AGENT_TOKEN` | API 网关、Go 后台 Worker、阅卷服务 |
| `compose.grading-model-secrets.yml` | `EDUGRADE_GRADING_MODEL_API_KEY_HOST_FILE` | 阅卷服务 |
| `compose.math-secrets.yml` | `EDUGRADE_MATH_VERIFY_TOKEN_HOST_FILE` | 数学验证、OCR、数学识别 |
| `compose.ocr-secrets.yml` | `EDUGRADE_OCR_WORKER_PASSWORD_HOST_FILE` | OCR、数学识别、试卷公式 |
| `compose.quality-secrets.yml` | `EDUGRADE_IMAGE_QUALITY_PASSWORD_HOST_FILE` | 图像质量 |
| `compose.processing-secrets.yml` | `EDUGRADE_PAGE_PROCESSING_PASSWORD_HOST_FILE` | 页面处理 |

应用 DSN 中的口令须与迁移器用于配置应用角色的口令一致。Redis 文件模式下，网关和健康探针都使用 `EDUGRADE_REDIS_USERNAME` 指定的同一个受限账号。MinIO、Qdrant 及模型主密钥或密钥环按各自的部署配置填写。外部阅卷凭据采用文件注入时使用 `compose.grading-model-secrets.yml`。

文件放在仓库外的受限目录。Linux 上为实际读取文件的容器用户授予读取权限。Go 服务和阅卷服务使用 UID 10001，其余 Python Worker 使用各自镜像内的 `nobody`。文件型 Compose secret 的容器访问权限来自宿主文件及运行环境。预检会核对配置中引用的文件、凭据格式及启用的共享凭据值，容器用户的实际权限需在目标环境确认。

在本目录用同一组覆盖文件执行预检和初始化。下面的示例启用应用、阅卷服务、共享回执和数学验证凭据。其余覆盖文件按服务需求追加。

```powershell
$overlays = @('..\compose.app-secrets.yml', '..\compose.grading-secrets.yml', '..\compose.grading-receipts.yml', '..\compose.math-secrets.yml')
.\scripts\preflight.ps1 -ComposeOverlay $overlays
.\scripts\init.ps1 -ComposeOverlay $overlays -EnableMathVerification
```

```sh
sh ./scripts/preflight.sh --compose-overlay compose.app-secrets.yml \
  --compose-overlay compose.grading-receipts.yml \
  --compose-overlay compose.grading-secrets.yml --compose-overlay compose.math-secrets.yml
sh ./scripts/init.sh --compose-overlay compose.app-secrets.yml \
  --compose-overlay compose.grading-receipts.yml \
  --compose-overlay compose.grading-secrets.yml --compose-overlay compose.math-secrets.yml --enable-math-verification
```

本地初始化用文件为 Worker 账号配置口令时，需要包含本功能的 API 网关镜像。初始化先校验 Compose 挂载和账号配置，再向一次性配置任务传入口令并通过本机网关验证登录。直接使用 Compose 时，以相同顺序传入主文件及覆盖文件的 `-f` 参数。轮换文件后用同一组参数重建读取该文件的服务，再验证相应登录或内部请求。
