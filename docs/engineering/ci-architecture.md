# CI architecture

CI is organized as independent layers so one failure does not hide unrelated failures:

- Workflow syntax: the independent `workflow-lint.yml` runs actionlint whenever workflow files change.
- Static: `web-static`, `go-static`, `python-static`.
- `architecture-boundary` 按网关迁移中的列类型检查 `services/api-gateway/internal` 生产 Go 字符串里的 UUID 比较。直接用 UUID 列比较，在参数侧处理类型；输出投影仍可转为文本。检查支持常用 SQL 字面量和独立过滤片段，运行时拼出的列名仍需结合实际查询审查。[存量查询清单](../../scripts/ci/uuid-predicate-baseline.json) 按相对文件路径、SQL 指纹、转换表达式和出现次数冻结。修复后按门禁提示删减对应条目。
- Unit: `web-unit`, `go-unit`, `go-race`, and `python-tests` matrix entries.
- 契约和行为验收由 `workflow-static`、`web-static`、各语言测试及端到端作业共同运行。历史编号检查的当前入口见[迁移对照](../../scripts/ci/archive/README.md)。`lab` 独立验证评测工作区。
- Database/integration: `go-postgres`, `go-boundary`, `compose-config`.
- Security: `node-security`, `python-security`, `go-security`, and `supply-chain` (SBOM plus Trivy).
- 镜像发布由 `release-images.yml` 构建，基础镜像用不可变摘要锁定。各镜像在发布前通过 Trivy 扫描并生成 CycloneDX SBOM，随后用 Cosign 对仓库摘要签名并附加 SBOM 证明。可选 `template-ocr` 镜像使用本次流水线已签名的 `grading-agent` 和 `ocr-worker` 摘要。
- `compose-config` 通过 `python scripts/ci/check-release-matrix.py` 校验所有主 Compose profile 的镜像构建和发布名称、Dockerfile、目标阶段一致，并盘点仓库内的生产 Dockerfile。此命令需要 Docker Compose 和 `PyYAML==6.0.3`。
- `compose-config` 验证部署配置、预检、恢复回归和隔离栈。`compose-image-smoke` 构建主观题 Worker，检查镜像健康探针并加载配置。
- E2E: `web-e2e-mocked` tests browser flows with API mocks. `real-system-e2e` starts PostgreSQL, the API, workers and grading agent; checks persistence; runs real Playwright; preserves failure evidence; and always tears the stack down.
- `ci-gate` runs with `always()` and fails on failure, cancellation, or unexpected skip.

Jobs only use `needs` for the final aggregate; independent checks therefore run in parallel. CI refactoring must never reduce validation coverage. Local entry points are `npm run ci:workflow-lint`, `npm run ci:web:fast`, `npm run ci:contracts`, and `npm run ci:web:full`.

`web-static` 按网关 `go.mod` 安装 Go。路由覆盖生成和 Go 契约测试共用 AST 扫描器，读取生产 Go 源码中的 `Handle` 和 `HandleFunc` 字面量注册。运行 `npm run generate:route-coverage`、`npm run ci:contracts` 或 `npm run ci:web:full` 时，本地也需在 PATH 中提供 Go。动态路由模式、重复注册和源码解析失败会中止生成。

`go-postgres` 统一执行 `node scripts/ci/run-postgres-tests.mjs`。入口要求显式 `EDUGRADE_E2E_DATABASE_URL`，创建随机数据库并应用全部迁移，再把历史测试变量映射到该隔离库；原 DSN 指定的数据库不被迁移或删除。它运行整个 Go 测试树并解析 JSON 事件，数据库用例或子测试跳过、枚举出的用例未执行以及测试失败都会使作业失败；清理只删除本次建立的随机库。少量外部模型、Python 合同和崩溃子进程的显式例外在 `postgres-test-gate.mjs` 中说明，不得把新的数据库用例加入例外。作业启动临时 Redis，验证跨实例登录限流和双网关共享公开学校查询配额。

`python-tests` 的基础设施矩阵覆盖部署、TLS、评估脚本和架构 XML 工具，数学矩阵覆盖整个 `lab/evals/math-recognition`。`check-python-test-coverage.mjs` 对照 Git 中的 Python 测试与工作流目标，新增测试未被任何 pytest 目标包含时失败。架构工具额外安装自己的锁定依赖；TLS 过期证书用固定过去时间签发，不依赖 OpenSSL 是否接受负 `-days`。

本地修正失败用例后可显式复验受影响包，例如 `node scripts/ci/run-postgres-tests.mjs ./internal/auth ./internal/capture`。也可传入明确的 `./tools/<路径>`，支持多级普通目录，不接受通配符或父目录跳转。需要缩小到顶层测试时可追加 `--tests=TestNameOne,TestNameTwo`，只接受实际声明的完整测试名，不接受正则表达式；包含 internal 包的范围仍须至少有一个已枚举的数据库测试。纯工具包可以没有数据库用例，但 Go 退出码必须为 0，也不能跳过测试。输出会注明 `selected packages` 和选定测试，只核对该范围的必跑用例，不能当作完整门禁结果。CI 保持无参数调用，始终执行全树。

采集包在 `go-postgres` 的全量或整包范围须达到 50% 语句覆盖率。只取采集自身测试的包级汇总，缺少覆盖结果时门禁失败。按单个测试名定向复验仍核对零跳过。默认 `go-coverage` 作业单独执行 15 包单元覆盖率门禁，采集门槛为 40%。[门槛配置](../../contracts/testing/coverage-floor.json)

Go 每个包的测试超时为 45 分钟，`go-postgres` 作业总时限为 90 分钟，为依赖安装、建库迁移、其他包、清理和后续检查留出时间。测试自身超时会先产生失败事件并进入随机库清理；平台取消或强制终止进程时，仍需依赖托管服务销毁收回临时数据库。

## 制品配额与保留期限

日常构建性能和浏览器诊断制品保留 7 天，CI SBOM 保留 30 天，正式发布的镜像摘要和 SBOM 制品保留 90 天；发布镜像另有签名及 SBOM attestation。上传仍是必需步骤，配额不足不能通过忽略上传失败或放宽 CI Gate 来绕过。

工作流中的 `retention-days` 只约束新上传的制品，不会缩短已有制品的到期时间。遇到 `Artifact storage quota` 时，先检查 Actions 的失败上传和现有制品的 `expires_at`；清理前核对制品归属及证据留存要求，保留需要的发布证据。恢复配额后重跑失败 job，并确认该提交的主分支 CI Gate 成功。操作与保留期限说明见 [GitHub 制品管理文档](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/remove-workflow-artifacts) 和 [upload-artifact 参数](https://github.com/actions/upload-artifact#inputs)。

Initial bootstrap intentionally accepts only the `platform` tenant and `platform_admin` role. Ordinary users must be provisioned through normal user administration flows. For a new migration, create the file, run `npm run sync:schema-version`, then `npm run check:schema-version` and PostgreSQL tests.
