# Desktop Client

EduGrade Enterprise Windows 桌面客户端。

## 技术路线

- Tauri 2
- React
- TypeScript
- Vite
- Ant Design

## 当前能力

- 服务端地址配置：地址可保存到本次会话；远程服务必须使用 HTTPS，只有 `localhost`/回环地址允许 HTTP 开发连接。
- 登录：调用桌面客户端专用的 `POST /api/v1/auth/token`，访问令牌只保存在进程内存中。
- 保存登录与自动登录：仅 Windows Tauri 运行时可用。当前 Windows 用户可保存多个学校账号。只有一个已保存账号且有密码时，启动会尝试在线登录；有多个账号时，选择账号后可使用保存的密码登录或解锁仍在有效期内的本机草稿。
- Session 校验：调用真实 `GET /api/v1/auth/me`。
- 任务列表：调用真实 `GET /api/v1/review-tasks`，无 token 或无权限时显示真实错误。
- 扫描工作站：支持选择真实考试、批量选择 PDF/图片、上传前预览、本地质量检查、失败重试、真实 `POST /api/v1/files`、submission page 关联和服务端质量门禁入口。Windows 原生运行时使用 SQLite 队列与加密 spool 保存已入队文件，可在重启并登录同一账号后恢复；浏览器模式只恢复队列元数据，文件需重新选择。
- 扫描器：Windows 原生运行时通过 WIA 枚举驱动，并提供账号隔离的设备配置与扫描预检；发现驱动不等于已验证直接采集能力，真实设备须完成现场兼容性验证后才可启用采集。
- 离线阅卷：获取当前教师 review_task，聚合 answer_segment、submission page、OCR、Rubric、AI 建议分和当前会话答案图片预览；支持加密草稿、联网同步提交、冲突检测、同步重试和过期缓存清理。Windows 使用账号作用域内的原生存储。浏览器开发模式把 Web Crypto 加密草稿保存到 IndexedDB，首次打开时事务迁移旧草稿，提交后才清理已迁移的 localStorage 副本。
- 同步队列：展示答卷上传和本机评分草稿的真实状态；评分草稿可打开离线工作区继续同步或核对回执，失败与冲突保留待处理记录。
- 系统诊断：显示 Tauri/浏览器运行时、本地能力状态和后端 `/health` 检查入口。
- 本地日志：记录客户端侧关键操作并在前端、原生命令两层脱敏认证字段；Tauri 运行时不再向 WebView `localStorage` 写日志副本，并支持删除当前/轮转日志。这不是后端 `audit_log`。

## 未实现能力

以下能力在界面中必须显示“未配置/待接入”，不得冒充真实能力：

- TWAIN 或厂商 SDK 采集、未经现场兼容性验证的 WIA 直接采集。
- 设备绑定后端接口、设备吊销和绑定校验。
- Stronghold、SQLite 整库加密、专用离线包后端 API 和复杂冲突自动合并。现有本地持久化使用 SQLite 元数据、加密草稿与加密 spool，并由当前 Windows 用户的系统凭据保护密钥；这不代表已取得企业安全存储认证。
- 自动更新源、签名校验和灰度发布。
- 浏览器运行时的原生耐久文件恢复；没有 Windows 原生存储时，重启后仍需重新选择源文件。

## 开发命令

```powershell
npm.cmd --workspace apps/desktop-client run dev
npm.cmd --workspace apps/desktop-client run test
npm.cmd --workspace apps/desktop-client run typecheck
npm.cmd --workspace apps/desktop-client run build
npm.cmd --workspace apps/desktop-client run check:security-config
```

## Tauri 命令

Windows Rust 测试读取实际注册的 Tauri 命令和参数，核对提交的 TypeScript 签名。修改 Rust 命令名、参数、返回类型或二进制请求头后，在仓库根目录运行以下命令更新签名，再运行桌面端类型检查。共享业务 DTO 仍使用对应模块的 TypeScript 模型。

```powershell
$env:EDUGRADE_REGENERATE_TAURI_IPC = '1'
try { cargo test --locked --manifest-path apps/desktop-client/src-tauri/Cargo.toml --test tauri_ipc_contract }
finally { Remove-Item Env:EDUGRADE_REGENERATE_TAURI_IPC }
npm.cmd --workspace apps/desktop-client run typecheck
```

```powershell
npm.cmd --workspace apps/desktop-client run tauri:dev
npm.cmd --workspace apps/desktop-client run tauri:build
```

Windows 打包需要 Node.js 24、Rust 及 `x86_64-pc-windows-msvc` 目标、Visual Studio C++ 构建工具和 Windows SDK。MSI 使用 WiX，需要系统启用 VBScript，NSIS 生成 `-setup.exe`。参见 [Tauri 构建前置条件](https://v2.tauri.app/start/prerequisites/)和 [Windows 安装包说明](https://v2.tauri.app/distribute/windows-installer/)。

## Windows 打包演练

从仓库根目录运行。CI 使用 Rust 1.97.1，脚本需要 PowerShell 7 或更新版本。`-OutputDirectory` 指向有足够空间的新目录，构建、打包工具和临时文件占用该目录，Cargo 依赖缓存沿用 `CARGO_HOME`。脚本默认使用两个 Cargo 并行任务；可通过 `CARGO_BUILD_JOBS` 调整。构建失败后可保留原目录用于排查。

```powershell
npm.cmd ci
pwsh -NoProfile -File apps/desktop-client/scripts/package-rehearsal.ps1 -OutputDirectory D:/build/edugrade-desktop-rehearsal
```

演练使用仓库锁定的依赖，生成并检查一个 x64 MSI 和一个 x64 NSIS 安装包。在输出目录的 `target/x86_64-pc-windows-msvc/release/bundle` 中可找到两个安装包和 `SHA256SUMS.txt`。在 `bundle` 目录中用 Git Bash 运行 `sha256sum -c SHA256SUMS.txt` 可复核校验和。

工作流进入默认分支后，可在 GitHub Actions 手动运行 [Windows desktop package rehearsal](../../.github/workflows/desktop-package-rehearsal.yml) 并选择待验证分支。安装包留在临时运行器，校验和可在构建日志中查看。本地和 CI 演练均使用无签名产物，验证范围是打包、产物及哈希检查。

## Windows 签名发布候选

[桌面发布工作流](../../.github/workflows/release-desktop.yml) 响应 `v*` 标签推送，与 [镜像发布](../../.github/workflows/release-images.yml) 共用门禁。标签指向的提交必须属于 `main`，且该精确 SHA 的 `main` 推送 CI 必须通过 `CI Gate`。Windows 构建接受 `vMAJOR.MINOR.PATCH` 及带 SemVer 预发布后缀的标签。MSI 的 Windows 产品版本只使用三段数字；同一组三段版本的候选包应在隔离工作站做全新安装测试。

在 GitHub Actions 配置 `desktop-release` 环境，为标签设置部署限制和发布人审批。Windows 运行器需要能验证企业代码签名证书链，并访问支持 RFC 3161 的 HTTPS 时间戳服务。学校工作站也需要信任签名证书链。环境配置如下。

| 类型 | 名称 | 内容 |
| --- | --- | --- |
| Secret | `EDUGRADE_DESKTOP_AUTHENTICODE_PFX` | 企业 Authenticode PFX 文件的 Base64 文本 |
| Secret | `EDUGRADE_DESKTOP_AUTHENTICODE_PASSWORD` | PFX 密码 |
| Secret | `TAURI_SIGNING_PRIVATE_KEY` | Tauri 生成的受密码保护的更新私钥内容 |
| Secret | `TAURI_SIGNING_PRIVATE_KEY_PASSWORD` | 更新私钥密码 |
| Variable | `EDUGRADE_DESKTOP_AUTHENTICODE_THUMBPRINT` | PFX 中签名证书的 40 位十六进制指纹 |
| Variable | `EDUGRADE_DESKTOP_TIMESTAMP_URL` | RFC 3161 时间戳服务 HTTPS URL |
| Variable | `EDUGRADE_DESKTOP_UPDATER_PUBLIC_KEY` | 与更新私钥配对的 Tauri 公钥内容 |
| Variable | `EDUGRADE_DESKTOP_UPDATE_BASE_URL` | 校园网安装包的 HTTPS 根目录 URL |

GitHub Actions 运行产物包含 x64 MSI 和 NSIS 安装包、各自的 Tauri `.sig`、`latest.json`、公开更新密钥、CycloneDX 锁文件 SBOM 和 `SHA256SUMS.txt`。SBOM 记录工作区 npm 锁及桌面 Cargo 锁中的依赖，其中 npm 锁也覆盖其他工作区。上传前工作流检查两个安装包的 Authenticode 签名及时间戳，再用配置的公钥验证两个安装包的 Tauri 签名。

从同一次运行下载并解压产物，在产物目录用 Git Bash 运行 `sha256sum -c SHA256SUMS.txt`。如需校园网分发，由发布人先确认工作站验收，再把安装包放到 `<更新根目录>/<完整标签>/<安装包文件名>`，并在该渠道托管校验过的 `latest.json`。清单按 MSI 和 NSIS 区分更新目标，URL 与对应签名绑定到同一安装包。两种安装包均包含离线 WebView2 安装器。

首次签名验收应使用隔离环境的预发布标签。分别在干净工作站验证 MSI 和 NSIS 安装及安装后的应用签名，在已有较低版本的工作站验证同类安装包升级和本地数据保留。接入真实升级路径后，还要验证其拒绝篡改的安装包和错误签名。当前客户端尚未接入 Tauri Updater 插件、更新源或用户确认流程。自动更新、灰度及回滚仍需接入后单独验收。参见 [Tauri Windows 签名](https://v2.tauri.app/distribute/sign/windows/)和 [Tauri 更新清单](https://v2.tauri.app/plugin/updater/)。

## 安全存储运行边界

- 保存密码只在打包后的 Windows Tauri 客户端启用；浏览器开发模式会显示不可用，便于发现错误环境。
- 保存的密码和离线授权按规范化服务地址、租户 UUID 和账号 UUID 分别存入当前 Windows 用户的 Credential Manager。原生账号索引保存这些标识和登录页显示信息。密码和令牌不写入索引、WebView 存储、配置文件或日志。
- “清除已保存登录”清除当前登录或所选账号的密码与离线授权。退出登录撤销当前账号的离线授权。其他账号的登录信息与授权仍可从登录页选择。
- 撤销先写入账号索引，再删除 Windows 凭据。撤销记录已提交时，即使系统凭据删除失败或进程中断，桌面端也会拒绝离线解锁，直到该账号重新在线启用。
- 旧版离线授权按原服务器、租户及账号迁移，保留原有效期。使用旧版密码完成在线认证并选择继续保存后，密码迁移到服务器确认的账号。
- 自动登录失败不会把密码复制到其他存储，也不会删除凭据；用户可修正服务地址/密码后重新保存，或手动清除。
- 使用保存的密码时仍请求服务器登录接口，服务端禁用账号或修改密码会阻止自动登录。
