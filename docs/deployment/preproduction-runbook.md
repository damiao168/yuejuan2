# EduGrade Enterprise 预生产部署 Runbook

适用版本：当前 `main`

适用拓扑：Windows 主机 + Docker Desktop/Engine + Docker Compose 单机私有化部署

## 1. 能力边界

本 Runbook 用于单机内网部署、受控试点和预生产验收。它覆盖 PostgreSQL、Redis、MinIO、API Gateway、Web Admin、Nginx、内部 `grading-agent`，以及按 profile 启用的 Qdrant 向量服务、OCR、图像质量、页面处理和可观测性服务的启动、迁移、初始化、登录、备份与恢复验证。Qdrant 当前没有生产业务向量读写链路，默认核心部署不启动或等待它。

该拓扑不提供多机高可用、自动故障转移或跨地域灾备。CI 已提供依赖检查、SBOM 和 High/Critical 漏洞门禁，学校环境仍需单独评估网络、主机和镜像仓库。`grading-agent` 通过受管 API 生成供教师复核的建议，图片文字识别使用多模态 API。Lab 的 `Pilot NOT_READY` 记录不能用作试点通过证明。OCR、图像质量和页面处理 worker 通过 profile 单独启用，扫描仪驱动与教师复核流程需要独立验收。

## 2. 主机要求

- Windows 10/11 或 Windows Server，启用 Docker Desktop/Engine Linux containers。
- Docker Engine 与 Docker Compose v2 可用。
- 建议至少 8 核 CPU、16 GB 内存、100 GB 可用磁盘。
- 宿主机端口默认使用：8088、8080、5432、6379、9000、9001；启用 `vector-search` profile 后才使用 Qdrant 的 6333、6334。`grading-agent:8100` 仅在 Compose 内网监听，不映射到宿主机。
- 正式环境必须有受控 DNS、TLS 证书、备份介质和限制访问的运维账号。

## 3. 配置准备

```powershell
Set-Location D:\project\yuejuan\infra\docker-compose
Copy-Item .env.example .env
```

本地/受控试点保持：

```text
EDUGRADE_ENV=local
```

首次启动前至少修改 PostgreSQL、Redis、MinIO 和 Grafana 密码。`.env` 不得提交仓库。

默认保持 `EDUGRADE_QDRANT_URL` 和 `EDUGRADE_QDRANT_API_KEY` 为空。确需启用本地 Qdrant 时，设置 URL 为 `http://qdrant:6333`、独立随机且至少 32 字符的密钥，并将 `vector-search` 加入 `.env` 的 `COMPOSE_PROFILES`；也可在配置 URL 与密钥后使用 `init.ps1 -EnableVectorSearch`。外部 Qdrant 只需配置 URL 与密钥。既有安装显式选用该 profile 后继续运行；不自动改写配置、停止旧容器或删除 `qdrant_data` 卷，步骤见 [Compose 可选向量服务](../../infra/docker-compose/README.md#可选向量服务)。

production-like 环境必须同时满足：

- `EDUGRADE_SESSION_COOKIE_SECURE=true`
- `EDUGRADE_POSTGRES_TENANT_RLS=true`
- API 使用独立的 `EDUGRADE_POSTGRES_APP_USER` 与 `EDUGRADE_POSTGRES_DSN`；迁移专用账号只出现在 `EDUGRADE_POSTGRES_ADMIN_DSN`，两者不得相同；迁移账号必须具备角色管理能力，或由托管数据库管理员预先完成等价授权
- PostgreSQL 使用非示例凭据，DSN 不得包含 `sslmode=disable`
- Redis 使用独立 ACL 用户与非示例密码，并设置 `EDUGRADE_REDIS_TLS_ENABLED=true`；服务证书和 API 信任的 CA 按 Compose 部署说明挂载
- API Gateway 到 Worker/Grading Agent/数学验证及远端模型的非 loopback 链路使用内部 CA 验证的 HTTPS；API 的 Worker 专用 TLS 监听、三个服务端证书和内部健康 URL 均已配置
- MinIO 使用非示例 access key/secret
- CORS 不包含 localhost/127.0.0.1
- `.env.example` 列出的运行时镜像（含 `EDUGRADE_DB_MIGRATE_IMAGE`）与构建基础镜像使用 `repository@sha256:<digest>`，应用镜像 digest 与发布证据一致；Qdrant 镜像只在启用本地 `vector-search` profile 时要求
- Web/API 经 TLS 反向代理暴露

API 会再次执行相同安全校验；不安全配置会拒绝启动。

### 可选 Outbox 配置

迁移 `000238` 默认保留通用数据变更与考试归档的事件副本。默认 Compose 由独立 `edugrade-worker` 轮询 Outbox、记录事件摘要，并在写入摘要后将记录标为已发布。启用内嵌 Worker 的部署由 `api-gateway` 执行同一投递循环。启用停写前，确认本部署没有依赖这些副本的下游订阅、导出或日志采集。

1. 应用 `000238` 后，由数据库管理员对实际应用库设置下列参数。示例中的数据库名为 `edugrade`。

   ```sql
   ALTER DATABASE edugrade SET edugrade.emit_mutation_outbox = 'off';
   ```

2. 关闭并重连该数据库的所有写入连接池，再在新连接上检查 `SELECT current_setting('edugrade.emit_mutation_outbox', true);` 返回 `off`。旧连接仍使用建立连接时的配置。强审计和考试归档回执仍随业务事务提交，题库与答案分组仍在各自事务内写入领域事件。已有 Outbox 行保留。
3. 如需同时停用日志投递，在部署使用的环境文件中设置 `EDUGRADE_OUTBOX_LOG_DISPATCH_ENABLED=false`。沿用实际的 Compose 项目、环境文件、覆盖文件和副本数，重新创建所有独立 `edugrade-worker` 副本。部署启用了内嵌 Worker 时，重新创建所有承载内嵌 Worker 的 `api-gateway` 副本。以下示例用于已运行两个独立 Worker 副本的部署，从 Compose 目录执行。

   ```powershell
   docker compose up -d --no-deps --force-recreate --scale edugrade-worker=2 edugrade-worker
   ```

   停用日志投递期间，既有待投递事件保留，新写入的事件会在库中累积。需要继续处理待投递事件时，保留默认值 `true`。

恢复通用事件写入时，执行 `ALTER DATABASE edugrade RESET edugrade.emit_mutation_outbox;` 并再次重连写入池。停用期间跳过的事件不会补写。恢复日志投递时，把变量改回 `true`，按上一步重新创建实际负责投递的全部副本。已有待投递记录按既有重试规则处理。

使用维护工具按单个租户查看已发布的考试归档、恢复事件副本。连接配置沿用 `EDUGRADE_DATABASE_URL`，数据库登录须可切换到租户运行角色。将示例 UUID 和 RFC3339 截止时间换成实际范围。

```powershell
./bin/reliability-repair.exe report-outbox-archive-candidates --tenant-id 00000000-0000-0000-0000-000000000001 --published-before 2026-11-01T00:00:00+08:00 --limit 100
```

报告在只读事务中核对同事务的命令回执、审计和完整载荷。只列早于截止时间且无租约、无死信标记的事件，最多 500 条。`has_more` 表示结果受本次上限截断。结果只供核对，日志发布标记只表示摘要写入成功。后续清理须确认实际消费者、回退期和证据留存要求。

### Worker 历史尝试留存预览

在维护环境以 PostgreSQL 受限运行登录执行。连接配置沿用 `EDUGRADE_DATABASE_URL`。命令跨租户统计，每页至多扫描 2,000 条，`--max-batches` 接受 1–10，默认 5。

```powershell
./bin/reliability-repair.exe report-worker-attempt-retention --max-batches 2
```

结果只含已扫描数 `scanned`、符合留存条件数 `candidates` 和可能还有后续记录的标记 `has_more`。各页使用独立只读快照，最后一页满时 `has_more` 为真。候选限于成功任务中早于 720 小时、在最终成功前结束的失败或租约过期尝试。报告保留所有明细和原回执。

尝试数据量较大时，可用现有在线索引工具单独检查并安装 `(completed_at, id)` 部分索引。使用 `EDUGRADE_POSTGRES_ADMIN_DSN` 指向受控目标，选低负载时段执行，等待限额及重试规则沿用[在线索引部署](#首批核心外键索引)。

```powershell
go -C services/api-gateway run ./tools/online-fk-indexes retention check
go -C services/api-gateway run ./tools/online-fk-indexes retention apply
go -C services/api-gateway run ./tools/online-fk-indexes retention check
```

核对保留政策后，可在独立 `edugrade-worker` 配置 `EDUGRADE_WORKER_ATTEMPT_RETENTION_ENABLED=true` 启用清理，默认关闭。数据库必须启用租户 RLS。每 30 秒最多扫描 2,000 条，单批失败保留原进度，扫描完成后 6 小时从头复查。副本跳过已有行锁的候选。循环只清理符合上述条件的尝试，父任务、最终成功尝试及业务回执保留。成功写入和失败分别查看 `worker_attempt_retention_pruned` 与 `worker_attempt_retention_failed` 日志。恢复 `false` 并重建各 Worker 副本可停止后续清理，已经提交删除的行需要从备份恢复。

### 导出兼容入口

新增文件导出采用 JSON 命令回执和独立下载入口。Go 路由门禁核对 OpenAPI 中的文件响应及已知下载处理器，防止写入口通过通用幂等中间件缓存文件正文。

两条兼容入口仍可直接返回 CSV。显式命令键沿用已有响应重放行为和 2 MiB 限额。兼容入口退役，或替换后验证旧客户端与存量命令仍可恢复，才能关闭这两条例外。[审计导出](../api/audit.md#异步-csv-导出) · [考试报表导出](../api/reports.md#export)

### 租户学年日历

迁移 `000242` 为租户设置默认时区 `Asia/Shanghai` 和开学月 `9`。年级新建和调整先读取学校已有的 `academic_year.is_current` 标记。学校没有标记时，网关根据租户时区的当地日期，在开学月第一天切换学年。自动建立的学年自该月首日开始，至次年同月首日的前一天结束。遇到已有学年时沿用已保存的日期。

需要调整时，在维护窗口暂停目标租户的组织写入。数据库管理员按租户 UUID 查询并记录原配置，核对各校现有学年标记，再在应用数据库内更新。下例设置洛杉矶时区和四月开学，执行前替换示例 UUID。

```sql
UPDATE public.tenant
   SET timezone = 'America/Los_Angeles', academic_year_start_month = 4, updated_at = now()
 WHERE id = '00000000-0000-0000-0000-000000000000'::uuid AND deleted_at IS NULL
 RETURNING id, code, timezone, academic_year_start_month;
```

确认语句返回目标租户的一行。月份范围为 `1` 到 `12`，时区使用 PostgreSQL 识别的 IANA 地区名称或 `UTC`。先更新网关，再更新 Web 管理端。配置写入后，刷新「年级与班级」或「组织初始化」，核对学校返回的 `current_academic_year_start` 和新增届别提示，最后恢复写入。需恢复配置时，用同一租户 UUID 回填记录的原值，再刷新确认。存量显式标记优先于租户配置，启用学校自动换年前应单独核对该校现有标记和学年日期。

阅卷回标按当前租户时区解释首尾日期，变更时区后要重新预览受影响任务。平台运营侧的 AI 用量来自按 UTC 自然日写入的账本汇总，页面和 API 均标注 UTC。租户时区变更后，历史用量仍可按原日期对账。

## 4. 部署预检

公开学校名称查询按可信客户端来源共享 60 秒内 60 次额度。多台网关应使用同一个 Redis 实例或连接地址和相同配置。超额响应为 `429`，携带 `Retry-After: 60`。正式部署启用 `EDUGRADE_AUTH_LIMITER_FAIL_CLOSED=true`，共享额度不可用时接口返回 `503`。仅允许降级的开发配置可在 Redis 失败时暂用每个进程的本地限额。

```powershell
.\scripts\preflight.ps1 -ComposeOverlay '..\compose.grading-receipts.yml'
```

预生产和生产环境运行上述命令前，先按[共享回执配置](../../infra/docker-compose/README.md#评分进程与共享回执)启用 Redis TLS，准备专用口令和独立加密密钥。预检、初始化、升级和服务重建都要使用相同的覆盖文件。以下示例只列出单进程和多进程都需要的共享回执文件。使用其他覆盖文件时，按原启动顺序一并传入。

预检查验以下项目。

- Docker daemon 和 Compose 可用。
- Compose 配置可以解析；`vector-search` 仅在选用时加入预检。
- 必填环境变量存在。
- production-like 配置满足安全门禁。
- production-like 的 RLS 开关已启用，所有镜像引用均为不可变 digest。
- 应用基础镜像是否已缓存。

严格要求本机已有构建基础镜像：

```powershell
.\scripts\preflight.ps1 -ComposeOverlay '..\compose.grading-receipts.yml' -RequireApplicationBaseImages
```

Linux 可从同一目录执行 `sh ./scripts/preflight.sh --compose-overlay compose.grading-receipts.yml --require-application-base-images`。

## 5. 首次初始化

```powershell
.\scripts\init.ps1 -ComposeOverlay '..\compose.grading-receipts.yml'
```

Linux 可从同一目录执行 `sh ./scripts/init.sh --compose-overlay compose.grading-receipts.yml`。Windows PowerShell 和 Linux Shell 均调用 Python 运维 CLI。参数可通过 Linux 的 `sh ./scripts/init.sh --help` 查看。

先准备 TLS、渲染 Compose，并构建和核对本次迁移、网关及 Go Worker 镜像，再启动依赖并确认健康。随后停止应用写入，迁移数据库，初始化私有 MinIO bucket，最后启动应用和已配置的 Worker 并执行 HTTP 冒烟。使用 `-SkipBuild` 或 `--skip-build` 时预先准备同一发布的镜像。正式环境从发布工作流的 `image-db-migrate.digest` 取得迁移镜像的不可变引用。升级前验证数据库和配置备份。迁移失败后应先修复同一发布或恢复旧备份，初始化入口会停在启动新应用之前。

迁移 SQL 随 `db-migrate` 镜像发布。迁移器持有会话级锁，先验证全部历史记录的 SHA-256，再执行待应用 SQL。每份 SQL 和对应的账本记录一起提交，重试从最后一条已提交的记录继续。迁移会话与在线外键索引工具共享同一锁，等待超时可在占锁任务完成后重试。初始化可重复执行，bucket 会保持 private，现有 volume 和管理员保持原样。

### PostgreSQL 连接池预算

每副本网关业务池默认最多打开 10 条数据库连接，最多保留 5 条空闲连接。队列指标采集和内嵌 Worker 使用网关的独立维护池，每个网关最多另开 4 条。独立 Go Worker 的维护池最多打开 4 条，默认保留 2 条空闲连接。网关业务池用 `EDUGRADE_POSTGRES_MAX_OPEN_CONNS` 和 `EDUGRADE_POSTGRES_MAX_IDLE_CONNS` 覆盖。空闲上限留空时，取 5 和网关业务池打开上限的较小值。Compose 中 Worker 用 `EDUGRADE_WORKER_POSTGRES_MAX_OPEN_CONNS` 和 `EDUGRADE_WORKER_POSTGRES_MAX_IDLE_CONNS` 单独配置，实际打开连接不超过维护池上限。

横向扩容前先执行 `SHOW max_connections;`。将每个网关的业务池与维护池、每个 Worker 的维护池以及其他常驻数据库客户端的上限相加，总数宜不超过 `max_connections` 的 80%。例如 PostgreSQL 上限为 100、配置 2 个网关和 2 个 Worker，且网关都开维护池时，每个网关业务池最多 32 条，每个维护池最多 4 条，共 80 条。其他常驻连接还需从这 80 条中扣除。剩余连接留给运维、迁移和故障切换。

本机 50 并发成绩列表对照中，40/15 减少了连接池等待，但冷连接与热连接的 P95 均高于 10/5。当前默认采用 10/5。调整后结合 `edugrade_postgres_connection_wait_total` 与 `edugrade_postgres_connection_wait_seconds_total` 观察排队，并对照数据库 CPU、锁等待及请求 P95。短时突发和长期饱和分开判断，继续增大连接池前先检查当前瓶颈。

开启租户行级安全时，每个 PostgreSQL 会话连接固定低权限运行角色。普通会话按需切换租户，事务中的租户设置随事务结束恢复，跨租户维护标记在连接再次借出前清除。连接池使用直连或保持 PostgreSQL 会话的代理模式，事务级代理无法保留这些会话设置。`edugrade_db_rls_context_switches_total` 记录租户设置尝试次数，与业务查询耗时和连接池等待分开观测。

维护工具也使用小型维护池。开启行级安全时，业务池拒绝跨租户维护上下文。两个池继续使用部署配置中的低权限数据库登录，维护读取由显式上下文和表策略共同控制。

### 数据库兼容范围与分阶段升级

网关启动时核对 `schema_migration` 的版本是否落在镜像编译的闭区间。范围来自 `contracts/architecture/postgres-schema-compatibility.json`。新增迁移时，先在隔离 PostgreSQL 验证受影响镜像的启动和关键读写，再更新契约并运行 `npm run sync:schema-version`。示例配置的 `EDUGRADE_SCHEMA_VERSION` 仅用于发布元数据。

Expand-Contract 先补充新结构并保留旧路径。执行扩展迁移前，确认当前运行和回退用的镜像已覆盖目标结构，包括重启后仍能通过版本校验。用隔离数据库验证扩展前后受影响服务的启动和关键读写，再滚动切换应用并完成必要的双写、回填和对账。确认所有进程与回退版本都已停止使用旧结构后，用后续发布清理旧字段或表。迁移文件需在事务内执行，事务由迁移器管理。排期还要检查 DDL 锁等待和存量数据校验的影响。

当前网关及独立 Go Worker 的编译范围为 `000266–000266`。`000266` 对当前发布指针强制租户行级安全，学生发布视图按调用角色读取源表。学生发现接口用已认证的学生身份过滤同租户成绩。`000265` 对发布题分和匿名页强制租户行级安全。两次迁移沿用历史发布、题分、匿名页与撤销事实。

`000257` 对答案分组、成员、抽检、决定和候选启用并强制租户行级安全，沿用既有归属。`000256` 保护复评任务、明细、事件、主观题申诉事件和旧申诉调分。`000255` 保护发布门禁策略、证据和豁免请求及决定，`000254` 保护评分评估明细，`000253` 保护旧评语模板和扫描仪配置。按学校处理时使用对应租户上下文，跨租户运维走显式维护上下文。

从早于 `000252` 的版本升级时，`000252` 会修正评分评估草稿的派生记录删除触发器。草稿在正常完成流程中重算，完成和失效运行继续禁止删除。

若从早于 `000251` 的版本升级，`000251` 会扩展导出作业的考试绑定约束，使正式成绩工作簿可以复用该表。现有审计、报表和打印包作业继续使用原有类型和对象键。

升级前备份数据库，并停止所有使用该数据库的旧网关、独立 Go Worker 和兼容内嵌执行器。使用 `init.ps1` 的停机迁移顺序，并确认其他 Compose 项目或手动启动的实例也已退出。使用 `-SkipBuild` 时，在停机前按同一发布清单核对迁移、网关和 Worker 的镜像摘要。完成迁移后统一启动对应镜像。启动失败时可在 `000266` 上修复后重试。回退至旧镜像之前先恢复迁移前备份，随后核对迁移账本、服务状态及备份之后的写入。

若从早于 `000250` 的版本升级，`000250` 会将量规草拟接入统一 Worker 队列。它保留等待任务的执行时间、已用尝试次数和历史结果，将迁移时仍在运行或取消中的任务结算为失败或取消。上次模型调用可能已计费，教师核对后可手动重试。

初始化入口在停止应用之前，从迁移镜像读取实际嵌入的目标版本，再让网关和 Go Worker 的二进制分别校验。检查在无网络、无部署挂载的临时容器中完成。镜像缺失、版本输出无法识别或目标版本超出任一二进制的兼容范围时，脚本会在停机前退出。

#### 已演练扩展的镜像预检

计划在线扩展时，先读取目标库的实际迁移账本，再从仓库根目录执行下面的命令。用实际的相邻源版本和目标版本替换示例值。

```powershell
python -B infra/cli/edugrade_ops.py schema-rollout-check --source 000101 --target 000102
```

审批存放在 [在线扩展契约](../../contracts/architecture/postgres-online-expansions.json)。每条审批记录两个相邻版本、目标 SQL 文件名与 SHA-256、迁移镜像、桥接与候选应用镜像的不可变摘要，以及演练证据。添加审批前，应在隔离库记录旧读写、DDL 锁影响、候选切换及扩展后重启桥接镜像的验证结果。契约当前没有审批项时，仍按停机步骤升级。

命令只检查当前 Docker 实例的本地镜像。迁移命令的 `--schema-receipt` 返回内嵌的最新 SQL 文件名与 SHA-256。桥接和候选镜像的网关、Go Worker 都需接受两个版本。验收后应核对在用副本和回退镜像的摘要，再按演练顺序操作。此命令不会连接数据库、运行迁移或切换应用。

### 仲裁回避约束

迁移 `000244` 执行前停止应用和 Worker 的写入。迁移会锁定 `arbitration_task`，检查所有租户的现有记录并安装回避约束。若出现 `existing arbitration tasks violate reviewer recusal`，本次迁移和账本记录会一起回滚。数据库管理员可在只读事务内定位冲突，交由对应租户核实后再重试。

```sql
BEGIN READ ONLY;
SET LOCAL edugrade.tenant_id = 'maintenance';
SELECT tenant_id, id, status, deleted_at
FROM arbitration_task
WHERE NOT allow_same_arbitrator AND assigned_to IN (first_reviewer_id, second_reviewer_id)
ORDER BY tenant_id, id;
ROLLBACK;
```

### 终评写入顺序

迁移 `000245` 为新终评分配写入序号，并给存量记录保留原有排序。发布后请用要求 `000245` 的网关镜像启动。旧镜像的兼容范围不包含 `000245`。需要恢复旧版本时，按升级前备份流程恢复数据库并核对迁移账本。

### 首个管理员

在当前 PowerShell 会话安全输入一次性 bootstrap 密码：

```powershell
$secure = Read-Host "Bootstrap password" -AsSecureString
$ptr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure)
try {
  $env:EDUGRADE_BOOTSTRAP_PASSWORD = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($ptr)
  .\scripts\init.ps1 -ComposeOverlay '..\compose.grading-receipts.yml' -SkipBuild -BootstrapAdmin
} finally {
  [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($ptr)
  Remove-Item Env:EDUGRADE_BOOTSTRAP_PASSWORD -ErrorAction SilentlyContinue
}
```

如果 active 平台管理员已经存在，bootstrap 会拒绝覆盖。

## 6. 已有数据库采用 migration tracking

STORY-052 之前部署的库可能已有业务表但缺少 `schema_migration`。确认其结构对应 000020 后执行一次：

```powershell
.\scripts\init.ps1 -ComposeOverlay '..\compose.grading-receipts.yml' -SkipBuild -SkipSmoke -MigrationBaselineVersion 000020
```

该参数只允许在确认旧库确实对应 000020 时使用一次。迁移器会先校验表、字段类型、非空约束、默认值、索引和租户复合外键指纹，只登记到 000020，再执行后续 migration；不会再把全部文件直接标记为已执行。没有显式版本或指纹不匹配时会拒绝启动迁移。

已应用 migration 文件不得原地修改；校验和变化会阻止继续部署。修正数据库结构必须新增 migration。

## 7. 访问与冒烟

- Web/Nginx：[http://127.0.0.1:8088](http://127.0.0.1:8088)
- API liveness：[http://127.0.0.1:8080/health/live](http://127.0.0.1:8080/health/live)
- API readiness：[http://127.0.0.1:8080/health/ready](http://127.0.0.1:8080/health/ready)
- MinIO Console：[http://127.0.0.1:9001](http://127.0.0.1:9001)
- Qdrant（仅启用 `vector-search` profile 后）：[http://127.0.0.1:6333/dashboard](http://127.0.0.1:6333/dashboard)

匿名 smoke：

```powershell
.\scripts\smoke-test.ps1
```

登录与 readiness smoke：

```powershell
$env:EDUGRADE_SMOKE_TENANT_CODE="platform"
$env:EDUGRADE_SMOKE_USERNAME="platform_admin"
$env:EDUGRADE_SMOKE_PASSWORD="<temporary-shell-secret>"
try {
  .\scripts\smoke-test.ps1
} finally {
  Remove-Item Env:EDUGRADE_SMOKE_PASSWORD -ErrorAction SilentlyContinue
}
```

在 Linux 的 Compose 目录可运行 `sh ./scripts/smoke-test.sh`。CLI 沿用上述环境变量，支持 `--api-url`、`--public-url` 和 `--skip-public`。远端认证探针使用 HTTPS，登录后的 Cookie 只用于查询当前会话和系统状态。

`/health/live` 是匿名存活探针；`/health/ready` 是匿名但脱敏的依赖就绪探针。详细依赖错误、Worker 影响和构建版本只通过受 `system:read` 保护的 `/api/v1/system/status` 提供。旧 `/ready` 仅兼容保留。

Qdrant 不属于核心就绪依赖；只有非空 `EDUGRADE_QDRANT_URL` 才触发其探活，未配置时不应为启动核心应用而补入虚假 URL 或密钥。

## 8. OCR、图像质量与页面处理 Worker

先创建具备最小权限的 worker 账号，并在 `.env` 配置对应 tenant、username、password。

```powershell
.\scripts\init.ps1 -ComposeOverlay '..\compose.grading-receipts.yml' -SkipBuild -EnableQuality
.\scripts\init.ps1 -ComposeOverlay '..\compose.grading-receipts.yml' -SkipBuild -EnableOcr
.\scripts\init.ps1 -ComposeOverlay '..\compose.grading-receipts.yml' -SkipBuild -EnableProcessing
```

OCR Worker 使用网关为学校分配的多模态模型 API。启动前配置 Worker 凭据，并核对学校的视觉模型选择；OCR 任务执行时由网关验证租约并获取模型配置。确认模型可用后再用合成答卷验证识别结果和复核流程。

## 9. 镜像仓库与离线部署

基础镜像可通过以下变量替换为企业镜像仓库：

```text
EDUGRADE_GO_BUILD_IMAGE
EDUGRADE_API_RUNTIME_IMAGE
EDUGRADE_NODE_BUILD_IMAGE
EDUGRADE_WEB_RUNTIME_IMAGE
EDUGRADE_AI_PYTHON_IMAGE
EDUGRADE_OCR_PYTHON_IMAGE
EDUGRADE_QUALITY_PYTHON_IMAGE
EDUGRADE_PAGE_PROCESSING_PYTHON_IMAGE
```

联网机器准备离线包：

```powershell
docker pull golang:1.26.9-alpine
docker pull alpine:3.22
docker pull node:24-alpine
docker pull nginx:1.29-alpine
docker pull nginxinc/nginx-unprivileged:1.29-alpine
docker pull python:3.12.13-alpine3.24
docker pull python:3.11.15-slim-trixie
docker save -o edugrade-base-images.tar golang:1.26.9-alpine alpine:3.22 node:24-alpine nginx:1.29-alpine nginxinc/nginx-unprivileged:1.29-alpine python:3.12.13-alpine3.24 python:3.11.15-slim-trixie
```

离线机器导入：

```powershell
docker load -i edugrade-base-images.tar
.\scripts\preflight.ps1 -ComposeOverlay '..\compose.grading-receipts.yml' -RequireApplicationBaseImages
```

镜像拉取失败时先检查 DNS、代理、IPv4/IPv6 路由和企业 registry；不要通过关闭 API 安全配置解决网络问题。

前端镜像以 UID/GID `101:101` 运行，Compose 内部端口为 `8080`。从内部端口为 `80` 的版本升级时，要在同次发布中重建 `web-admin`，并重新创建边缘 `nginx`。采用自建前端代理时，也要将它的 `web-admin` 上游改为 `8080`。学校访问的外部端口继续由边缘代理配置决定。回滚时一起恢复旧前端镜像与旧代理配置。

### 首批核心外键索引

完成正常 schema 迁移后，在能访问目标 PostgreSQL 的运维环境中配置 `EDUGRADE_POSTGRES_ADMIN_DSN`。账号需要拥有目标表或具备相应的 DDL 权限。仓库根目录下可执行以下命令。

```powershell
go -C services/api-gateway run ./tools/online-fk-indexes check
go -C services/api-gateway run ./tools/online-fk-indexes apply
go -C services/api-gateway run ./tools/online-fk-indexes check
```

`check` 只读取数据库目录，任一索引缺失、不可用或同名冲突时返回非零。`apply` 与 `db-migrate` 使用相同会话锁，整批核对目标外键及同名关系后逐条并发建索引。首批覆盖 `answer_segment`、`ai_grade`、`ai_human_disagreement`、`answer_sheet_template_library` 和 `answer_sheet_template_library_instance`。外键校验也可能读取已软删除的引用，因此使用完整 B-tree。两个同时存在单列和带租户外键的目标，将引用列放在复合索引首位。

选择低负载时段执行并关注 `pg_stat_progress_create_index`。并发建索引允许普通写入，长事务、其他 DDL 和磁盘负载仍会影响耗时。等待锁超过 5 秒或单条命令超过 30 分钟会退出。重新 `apply` 会保留已就绪索引，按定义重建中断后留下的不可用索引。同名但定义不同的对象需由运维核对。若并发重建也被中断，核实是否额外生成不可用的 `_ccnew` 或 `_ccold` 索引后再清理。此操作独立于应用启动和事务迁移的版本账本。 [PostgreSQL 并发建索引](https://www.postgresql.org/docs/16/sql-createindex.html#SQL-CREATEINDEX-CONCURRENTLY) · [并发重建和重试](https://www.postgresql.org/docs/16/sql-reindex.html)

### 全库外键索引覆盖

`coverage check` 从目标数据库目录列出未覆盖的外键并返回实际覆盖比例。按部署容量选择待处理的表，以少量相关表为一批运行 `coverage apply`。该命令仅部署 [在线索引计划](../../services/api-gateway/tools/online-fk-indexes/coverage-plan.txt) 且仍有缺口的索引，完成后复核所选表。

```powershell
go -C services/api-gateway run ./tools/online-fk-indexes coverage check
go -C services/api-gateway run ./tools/online-fk-indexes coverage apply capture_page submission_page
go -C services/api-gateway run ./tools/online-fk-indexes coverage check
```

CI 从迁移后的真实目录核对每个外键都有已就绪索引或明确的在线部署计划。新增外键的迁移应提供可用索引，业务大表也可同时登记在线计划。目录核对要求可用的完整 B-tree 以外键列为前缀，软删除条件下的部分索引与 `INCLUDE` 列不计入。

### 检索索引

完成正常迁移后，在同一运维环境中执行以下命令。仅在计划启用检索索引时执行 `apply`，目标数据库需要提供 `pg_trgm` 扩展。

```powershell
go -C services/api-gateway run ./tools/online-fk-indexes search check
go -C services/api-gateway run ./tools/online-fk-indexes search apply
go -C services/api-gateway run ./tools/online-fk-indexes search check
```

此批次包含学生姓名和学号、用户账号及联系方式、题库名称和说明、题目编码及 JSONB 题干的 trigram GIN 索引。已软删除的学生和用户由查询与索引使用相同的排除条件。B-tree 另覆盖图像评分成功建议的输入和快照 ID、有效采集页的分组状态、扫描端轮询的待处理原件，以及采集页、原件、批次关联答卷、登记历史、AI 评分历史和种子观测的分页。

`check` 仅读取目录和解析目标表达式。`apply` 通过预检查后按需安装 `pg_trgm`，然后逐条并发建索引，沿用外键批次的会话锁、超时和中断恢复规则。已经安装在其他 schema 的 `pg_trgm` 可复用。短词及只有标点的字面量仍可搜索，匹配模式提取不到 trigram 时可能扫描更多行。 [PostgreSQL pg_trgm](https://www.postgresql.org/docs/16/pgtrgm.html)

如需回退本批索引，先用 `search check` 核对定义，再通过 `DROP INDEX CONCURRENTLY` 逐条卸载已确认的索引。扩展可供其他查询共用，回退索引时保留它。

## 10. 备份

```powershell
.\scripts\backup.ps1
```

脚本先核对 Compose 解析后的数据库、桶、MinIO 端点和 TLS 模式与已部署容器是否匹配。进入维护窗口后，识别当前 Compose 项目运行的容器，停止除 PostgreSQL、Redis、MinIO、Qdrant 外的服务（包括各 profile 的 worker 和后续新增服务），再执行数据库快照和对象复制。成功或失败后，`finally` 都只重启原先运行的容器。维护期间业务会暂时不可用，不得另行运行 `compose up/start` 或同时执行另一份备份/主环境恢复。

该维护边界仅覆盖当前 Compose 项目。备份前须停止项目外的数据库/S3 写入任务、直接连接数据库的工具、外部 worker 和对象生命周期删除规则；脚本不能冻结这些外部写入方。若部署存在这些来源，需先在其运行平台停写后再进入此流程。

每次备份生成含时间戳和随机 ID 的独立目录，包含：

- PostgreSQL custom dump
- MinIO mirror 目录
- 版本 3 的 `manifest-*.json`，绑定唯一 dump、MinIO 目录与引用清单
- `file-references-*.json`，记录未删除且为 `active` / `orphan_recovered` 的文件引用、bucket、key、字节数和 SHA-256
- 文件 SHA-256
- 已应用 migration 数量和最高版本，以数据库迁移账本为准
- 当前 Compose 镜像 ID（包含为备份暂时停止的应用容器）和维护停写证据

脚本在容器内生成并用 `pg_restore --list` 校验 dump。Python 通过无 TTY 的 `docker exec` 将转储按二进制流写入主机文件。随后逐条核对数据库有效文件引用对应的对象大小和 SHA-256。缺失、损坏或指向其他 bucket 时拒绝发布备份。进行中的上传、删除和隔离记录保留在数据库中，由恢复后的业务流程继续处理。

旧版备份没有维护停写和引用证据，本流程会拒绝其清单；升级后应重新备份。不要手工把旧清单版本改成 3。

逻辑备份包包含明文数据库和对象。学校运维需要在事先批准的受控加密工作区生成备份，限制 ACL，并使用批准的加密方式复制到独立介质。备份和主库恢复会在 PostgreSQL 容器的 `/tmp` 暂存转储。隔离演练通过容器标准输入发送转储，并在运行 Python 的宿主机临时目录下载对象校验。临时空间须位于受控加密存储，并预留对象备份所需容量。仅从受控来源取回备份用于恢复，清单 SHA-256 用于一致性检查。

## 11. 隔离恢复验证

使用隔离演练项目的 Compose 文件与环境文件。演练项目需使用独立 PostgreSQL、MinIO 数据卷和凭据。在 `$backup`、`$drillCompose`、`$drillEnv` 和 `$drillProject` 中选定已批准的备份目录及演练目标。先做离线校验，再执行恢复。默认清理本次创建的随机库和桶。

Linux 可从 Compose 目录执行 `python3 -B ../cli/edugrade_ops.py verify-backup --backup-directory "$backup"` 进行同样的离线校验。校验期间应保持备份目录稳定，使用已经完成写入的备份。

```powershell
.\scripts\verify-backup.ps1 -BackupDirectory $backup
$evidence = .\scripts\restore-drill.ps1 `
  -BackupDirectory $backup `
  -ComposeFile $drillCompose `
  -EnvFile $drillEnv `
  -ExpectedComposeProject $drillProject | ConvertFrom-Json
```

Linux 从 Compose 目录可执行同一演练。

```sh
sh ./scripts/restore-drill.sh --backup-directory "$backup" \
  --compose-file "$drillCompose" --env-file "$drillEnv" \
  --expected-compose-project "$drillProject"
```

脚本校验已部署的 PostgreSQL 和 MinIO 容器及项目网络。转储使用该 PostgreSQL 容器的本地套接字，MinIO 工具使用已核验实例的网络命名空间。源转储实际导入的字节须匹配备份摘要。演练只新建库和桶，有同名资源时退出。已有应用继续运行。演练检查迁移数量、各表租户关系和实际对象的字节与哈希。清理失败时报告残留资源。增加 `-KeepDrillData` 可保留成功创建的演练数据供人工检查，检查结束后在演练项目内清理。

脚本在任何停服、删库或建库操作前验证完整清单、所有文件的大小/哈希，并确认传入 dump 和对象目录正是该清单绑定的路径。`-MinioBackupDirectory` 可省略，由清单选择；显式指定其他目录会失败。

Windows 和 Linux 均可使用共用 CLI 手动隔离恢复，新建维护者指定的数据库和桶。数据库和桶名称必须未被占用，已创建的资源由运维人员处理。参数和示例见 [手动隔离恢复](../../infra/docker-compose/README.md#手动隔离恢复)。

使用 `restore.ps1` 手动隔离恢复时，明确传入隔离项目的 Compose 文件和环境文件，以及 `-CreateTargetDatabase`、`-TargetDatabase`、`-TargetBucket`、`-ConfirmRestore`。

恢复时先核对库内文件引用和迁移账本的记录数，再复制并重新下载目标桶对象，验证实际字节大小与 SHA-256。桶名不同时，在同一事务内锁住文件表，只对已核验的对象临时暂停题库、答题卡模板库和阅卷参考材料的存储位置保护。重映射只写桶名，提交前恢复每条触发器的原启用模式。尚未完成的上传和删除在保护恢复后更新到目标桶，重试时只操作目标桶。已删除资产保留原定位。

主恢复和手工隔离恢复在验证账本后检查会话授权缓存。包含 000261 的库须通过授权变更触发器核验，并在一个事务中更换世代和清空失效标记，之后才能继续恢复。Redis 保留在线，旧投影在读取时因世代不同而失效。早于 000261 且没有缓存对象的备份继续按原流程恢复。若原库残留的缓存对象与旧账本不一致，应在维护窗口使用干净目标库恢复。重置失败的主恢复保留网关停服状态。 [授权缓存维护约定](../engineering/auth-grant-cache.md)

主库和主桶必须成对恢复，需要维护窗口，同时提供 `-AllowPrimaryDatabase` 与 `-AllowPrimaryBucket`。生产环境还需 `-AllowProductionRestore`。脚本在停服前核对 Compose 配置和已部署容器的数据库、桶及网关环境，以免新配置尚未生效时认错主目标。

主恢复由 `minio-init` 以网关实际使用的 MinIO 应用账号读取目标对象。网关与工具应连接同一个 `minio:9000` 并使用相同 TLS 模式。应用凭据可由已部署网关的 `*_FILE` 读取，内容必须与工具配置匹配。校验期间不会为应用账号扩权。目标库和目标桶均隔离时，使用运维账号验证对象。

保留升级前备份并确认回退窗口。数据库与对象存储之间没有跨系统事务。若主库或主桶已开始变更且验证失败，脚本保留维护停服状态，并输出原运行容器的 `docker start` 命令。在完整恢复和验证通过后再启动这些容器。主恢复在改动数据前失败时自动恢复原运行集合。

成功 JSON 可归档为逻辑快照演练记录，包含源和目标项目、迁移数量、对象引用校验数、清理状态和从离线校验开始到演练验证结束的实测秒数。正式 RTO 还需计入异地下载、解密、接管及业务探针的用时。

### 共用主恢复候选入口

`edugrade_ops.py restore-primary` 已通过命令桩验证，实际 PostgreSQL 与 MinIO 联测待完成。现行主恢复仍使用 `restore.ps1`。

从仓库根目录执行 `python -B infra/cli/edugrade_ops.py restore-primary --help` 可查看候选参数。命令要求指定 Compose 项目、目标主库、目标主桶和备份目录，并同时传入 `--confirm-restore`、`--allow-primary-database` 和 `--allow-primary-bucket`。生产类环境还需 `--allow-production-restore`。`--create-target-database` 在停写后删库重建，省略时在原主库中恢复。

候选入口要求 `minio-init` 直接配置运维账号和应用账号的环境变量。网关的应用凭据可以使用 `*_FILE`，已部署容器中的文件值必须与工具的应用账号一致。工具账号通过文件挂载的场景仍待接入共用主恢复。

### 在线容灾验收

学校确认独立存储位置、密钥保管及恢复责任人、备份和学生数据留存策略后，再在学校的隔离环境测量在线容灾指标。保留以下验收证据：

- 在线归档和对象备份期间的业务读写探针结果、错误数与归档延迟，按 Phase 4.4 核对无中断和 RPO 小于 5 分钟。
- 在隔离环境用批准的恢复身份从异地仓取回备份，验证数据及归档均加密，并记录密钥获取、解密和读取验证结果。
- 在恢复目标时间前后写入可识别的合成事务，核验目标时间前 1 分钟的事务存在、目标时间后的事务未恢复。恢复的对象版本要与数据库引用匹配，并用实际下载字节复验大小与 SHA-256。
- 留存处理使用合成数据证明受 `legal_hold` 保护的记录始终保留、已超期且无保护的孤儿对象按配额清理并留下审计记录。真实学生数据的匿名化、删除及备份到期规则按学校批准的政策执行。

脚本回归测试（PowerShell 7）：

```powershell
.\scripts\tests\recovery.tests.ps1
# 使用可创建临时数据库的独立 PostgreSQL 测试实例：
.\scripts\tests\recovery-postgres.tests.ps1 -PostgresTestURL $env:EDUGRADE_RECOVERY_TEST_DATABASE_URL
# 可选：使用真实 Docker，自动创建和清理唯一项目、临时卷与合成数据，不接触已有部署。
.\scripts\tests\recovery-docker.tests.ps1
```

## 12. 升级与回滚

升级前：

1. 运行 preflight。
2. 执行 backup 并完成隔离恢复验证。
3. 记录当前 `.env`、镜像 ID 和 manifest。
4. 构建或导入目标镜像。
5. 执行 init，让 migration runner 只应用新增 SQL。
6. 执行 authenticated smoke 和核心业务验收。

当前仓库没有 down migration。升级失败时的回滚方式是：停止新镜像、恢复升级前 PostgreSQL/MinIO 备份、恢复原 `.env` 和镜像 tag、重新执行 smoke。不能只回退应用镜像而保留不兼容的新 schema。

### 幂等指纹分阶段启用

当前适用于创建采集批次、处理采集批次、启动评分、取消纸卷导入、提交答卷 OCR 任务、确认成绩、补印答题卡和同步考试报表导出。网关默认仍创建 v1。等所有网关副本都能为这八条路由读取 v1 和 v2 后，再启用 `EDUGRADE_IDEMPOTENCY_RESOURCE_HASH_V2=true` 写入 v2。原有 v1 收据继续要求原授权指纹精确匹配。分批引入期间的旧版本只能重放其已支持路由的 v2 收据。

需要停止新写入时，把开关切回 `false` 并保留可读两版的网关。计划回退至只读 v1 的版本时，先确认尚未过期的 v2 记录已处理，避免回退实例无法重放这些收据。任一版本仍要求本次请求通过资源和角色授权。

### 旧同步导出入口观察

管理端默认使用持久导出作业。停用旧入口前，按发布版本记录所有网关副本的成功请求量和近期错误。以下 PromQL 示例查看过去 24 小时实际走旧路由的成功请求。周期应覆盖该部署的升级、考试和报表使用周期。

```promql
sum by (route) (
  increase(edugrade_http_requests_total{
    route=~"POST /api/v1/audit-logs/export|POST /api/v1/exams/[{]examId[}]/reports/export|GET /api/v1/exams/[{]examId[}]/score-releases/export",
    status=~"2.."
  }[24h])
)
```

计数无时间序列时先核对抓取是否覆盖全部网关。按三条路由分开核对仍在运行的客户端。两条旧 POST 还需在权限和恢复演练中核对未过期的命令回执及管理员恢复路径。旧 GET 同时提供 CSV 和 XLSX，退役结论还需要核实仍使用 CSV 的调用方。观察结果随发布保存，确认兼容调用与回执均可收口后再安排退役。

### 旧采集匹配完整响应观察

当前管理端用 `view=submissions` 和 `view=candidates` 分页读取匹配队列，拆卷和合卷使用 `view=changes`。旧客户端仍可用原请求获取完整答卷、页面及冻结名册。各网关副本的内部 `/metrics` 按 `queue`、`split`、`merge` 和存储调用结果计数，每个组合从零开始。仅统计通过路由鉴权并进入旧版存储调用的请求。请求参数、租户及资源标识不进入指标标签。

```promql
sum by (operation, outcome) (
  increase(edugrade_capture_matching_legacy_requests_total[24h])
)
```

退役前确认每个网关副本均运行带此指标的版本且正常抓取。观察窗口应覆盖现行客户端升级和实际采集、人工匹配及拆合卷使用周期。按操作核对成功与失败计数，并确认仍受支持的客户端已使用有界视图。成功计数表示存储调用成功，客户端接收情况需另行核对。带幂等键的请求如果直接重放旧回执，不会增加计数。退役前还需核对部署的回执有效期。旧版拆合卷可能已提交后才在读取完整队列时失败，遇到错误先核对批次状态再决定是否重试。保存各副本覆盖情况、客户端核对结果和观察窗口，三项操作均无旧版调用后再安排退役。

## 13. TLS 与正式环境

正式环境不得直接暴露本 Runbook 的 HTTP 端口。由企业 Nginx、负载均衡或零信任网关终止 TLS，并验证：

- TLS 1.2/1.3 和完整证书链。
- HTTP 到 HTTPS 重定向。
- `X-Forwarded-Proto=https`。
- session cookie 包含 Secure、HttpOnly 和适当 SameSite。
- API 与 Web 同源，CORS 只允许真实域名，并允许 Web 必需的 `X-EduGrade-CSRF` 请求头。
- PostgreSQL、MinIO 和备份链路满足组织内部加密要求。

真实证书与私钥不进入仓库。

## 14. 故障定位

查看状态：

```powershell
docker compose --env-file .env -f docker-compose.yml ps
```

查看单服务日志：

```powershell
docker compose --env-file .env -f docker-compose.yml logs --tail 200 api-gateway
```

常见问题：

- Qdrant 未运行：默认部署的正常结果。只有选用 `vector-search` 后才用 `docker compose --env-file .env -f docker-compose.yml --profile vector-search ps qdrant` 检查；容器启动拒绝时先检查密钥是否至少 32 字符，已运行但 unhealthy 时检查 6333 监听。当前探针读取 `/proc/net/tcp`，不依赖 `wget`。
- MinIO init 输出 `mc` help：确认 `command` 是单元素 shell script，运行 `config --format json` 检查。
- migration 提示 baseline：只在已核实旧 schema 后使用一次 baseline 参数。
- migration checksum mismatch：已应用 SQL 被修改，恢复原文件并新增 migration。
- API 拒绝 unsafe production configuration：按错误逐项修复 cookie、DSN、MinIO 和 CORS，不要改代码绕过。
- Docker Hub timeout：使用基础镜像变量切换企业 mirror，或 `docker save/load` 离线导入。
- `8088` 不通：先验证 nginx、web-admin 和 api-gateway 都为 healthy。

## 15. 预生产验收记录

在[项目测试与验收记录](project-acceptance.md#交付签收)核对证据并签收。

生产控制、能力降级、指标告警、供应链、错误模型和安全测试边界见 [生产安全与可靠性控制](../architecture/production-security-and-reliability.md)。
