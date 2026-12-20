# STORY-A23：Desktop Durable Storage

状态：Implemented（当前工作树）

## 范围

- Windows Tauri 扫描站使用 SQLite 保存队列/草稿元数据，本地受控目录保存扫描文件。
- 主密钥存于 Windows Credential Manager；持久化信封采用 AES-GCM，不把生产扫描队列降级为浏览器 localStorage。

## 接线

- `src-tauri/src/durable_store/`、`durableStore.ts` 提供队列、草稿、归档和受控资产读取边界。
- 浏览器开发模式明确报错或使用显式开发回退，不能伪装为生产耐久存储。

## SQLite 升级与恢复

- 离线库 `offline.sqlite3` 当前为版本 2。旧版六表、八表和初始化中断留下的部分表都可能显示版本 0。升级补齐现有结构并保留数据。扫描配置库 `scanner-profiles.sqlite3` 独立维护版本，当前为版本 1。
- 升级存量库前，客户端将含已提交 WAL 内容的单文件快照保存到 `durable-store-v2/accounts/.schema-backups/<账号作用域>/<库名>.bak-v<原版本>-<尝试编号>`。备份失败时停止升级。迁移失败时回滚事务，已发布的快照继续保留。
- 需要回退时，先退出该工作站上的所有桌面客户端，将当前库及其 `-wal`、`-shm` 文件一起移到保留目录，再将同一账号的快照复制为原数据库文件。这样可以避免旧 WAL 重放到恢复后的库。恢复离线素材还需要该账号的加密 Spool 文件和 Windows Credential Manager 中原有凭据。多个快照可能对应不同时间点，复制前按恢复目标核对版本和记录。

## 验证

- Desktop Vitest、Rust 库测试、Clippy、TypeScript 和生产构建已执行。

## 外部边界

- Credential Manager 的真实写入、安装升级、磁盘配额和崩溃恢复需要在目标 Windows 设备验收。
