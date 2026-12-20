import { Alert, Button, Checkbox, ConfigProvider, Empty, Form, Input, Select, Space, Table, Tag, Tooltip, type TableColumnsType } from "antd";
import zhCN from "antd/locale/zh_CN";
import { componentColorValues } from "@edugrade/design-tokens";
import { motion } from "framer-motion";
import { CloudUpload, HardDrive, ListChecks, LogIn, RefreshCw, ScrollText, ServerCog, Settings, ShieldAlert, Stethoscope, Wifi } from "lucide-react";
import { getUserErrorMessage } from "./api/userError";
import { CapabilityTag, QueueList, ScanQueueRecovery, SectionHead, StatusLine } from "./components/DesktopStatusViews";
import { NativeStoragePanel } from "./components/NativeStoragePanel";
import { OfflineWorkbench } from "./components/OfflineWorkbench";
import { ScanWorkspace } from "./features/scan/ScanWorkspace";
import { hasDurableDesktopStore } from "./lib/durableStore";
import { dependencyLabel, dependencyTone, estimateLocalCacheBytes, formatBytes, formatDate } from "./lib/scanFiles";
import { reviewTaskState } from "./statusLabels";
import type { ReviewTask, SyncQueueItem } from "./types";
import { logTagColor, navItems, serviceStatusTone, sourceLabels, useDesktopApp } from "./useDesktopApp";
function App() {
  const {
    readingSize, setReadingSize, workspace, setWorkspace,
    offlineTaskId, setOfflineTaskId, offlineDrafts, offlineQueueError,
    setOfflineQueueError, registerLeaveGuard, leaveThen, logs,
    logEvent, clearLogs, client, serverUrl,
    setServerUrl, tenantCode, setTenantCode, username,
    setUsername, password, setPassword, rememberLogin,
    setRememberLogin, credentialStoreMessage, credentialStoreReady, token,
    expiresAt, user, authError, isLoggingIn,
    isLoggingOut, durableScopeKey, handleLogin, handleLogout,
    handleForgetStoredLogin, handleCheckSession, enableOfflineAccess, setEnableOfflineAccess,
    offlineAccess, offlineAccessMessage, offlineUnlocked, handleUnlockOffline,
    rememberedAccounts = [], selectedAccount, selectRememberedAccount, handleSavedLogin,
    handleRenewOfflineAccess, editorAccountKey, capabilities, diagnostics,
    localCacheSecurity, serviceStatus, isCheckingServiceStatus, diagnosticError,
    setDiagnosticError, refreshCapabilities, saveServerForSession, handleHealthCheck,
    handleSystemStatusCheck, healthResult, isCheckingHealth, legacyClaimConfirmed,
    setLegacyClaimConfirmed, legacyClaimError, isClaimingLegacy, legacyDataPresent,
    handleClaimLegacy, isOnline, tasks, taskError,
    isLoadingTasks, handleLoadTasks, examNames, capture,
    scanner, scanQueue, queue, offlineDraftCount,
    uploadSync, quality, activeCapabilityWarnings, sessionStatusColor,
    sessionStatusLabel,
  } = useDesktopApp();

  return (
    <ConfigProvider
      locale={zhCN}
      theme={{
        token: {
          fontSize: readingSize === "large" ? 16 : 14,
          fontSizeSM: readingSize === "large" ? 14 : 13,
          controlHeight: readingSize === "large" ? 44 : 40,
          controlHeightSM: 36,
          lineHeight: 1.6,
          colorPrimary: componentColorValues.action,
          colorSuccess: componentColorValues.successAccent,
          colorWarning: componentColorValues.warning,
          colorError: componentColorValues.danger,
          colorInfo: componentColorValues.info,
          borderRadius: 6,
          fontFamily: 'Inter, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif'
        }
      }}
    >
      <div className="desktop-shell">
        <aside className="desktop-sidebar">
          <div className="desktop-brand">
            <div className="desktop-brand-mark">E</div>
            <div>
              <h1>EduGrade EXE</h1>
              <p>扫描与离线工作站</p>
            </div>
          </div>
          <nav className="desktop-nav" aria-label="桌面工作区">
            {navItems.map((item) => (
              <button
                className={workspace === item.key ? "active" : ""}
                key={item.key}
                type="button"
                onClick={() => { if (workspace !== item.key) void leaveThen(() => setWorkspace(item.key)); }}
              >
                {item.icon}
                <span>{item.label}</span>
              </button>
            ))}
          </nav>
          <div className="desktop-sidebar-footer">
            <StatusLine label="后端" value={serverUrl} tone={token ? "ready" : "idle"} />
            <StatusLine label="安全存储" value={credentialStoreReady ? "Windows 凭据库" : "不可用"} tone={credentialStoreReady ? "ready" : "warning"} />
          </div>
        </aside>

        <main className="desktop-main">
          <header className="desktop-topbar">
            <div>
              <p className="eyebrow">Windows 桌面客户端</p>
              <h2>{navItems.find((item) => item.key === workspace)?.label}</h2>
            </div>
              <div className="topbar-actions">
                <Button aria-pressed={readingSize === "large"} onClick={() => setReadingSize((size) => size === "large" ? "standard" : "large")}>{readingSize === "large" ? "标准字号" : "大字阅读"}</Button>
              <Tag color={sessionStatusColor}>{sessionStatusLabel}</Tag>
              <Tag color={activeCapabilityWarnings.length ? "warning" : "success"}>
                {activeCapabilityWarnings.length ? "存在待接入能力" : "本地能力就绪"}
              </Tag>
              <Tooltip title="刷新本地能力与运行时诊断">
                <Button icon={<RefreshCw size={16} />} onClick={refreshCapabilities} />
              </Tooltip>
            </div>
          </header>

          <motion.div
            key={workspace}
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.18 }}
            className="workspace"
          >
            {workspace === "connect" && renderConnect()}
            {workspace === "tasks" && renderTasks()}
            {workspace === "scan" && <ScanWorkspace
              token={token}
              isOnline={isOnline}
              capture={capture}
              scanner={scanner}
              scanQueue={scanQueue}
              uploadSync={uploadSync}
              quality={quality}
            />}
            {workspace === "offline" && renderOffline()}
            {workspace === "sync" && renderSync()}
            {workspace === "diagnostics" && renderDiagnostics()}
            {workspace === "logs" && renderLogs()}
          </motion.div>
        </main>
      </div>
    </ConfigProvider>
  );

  function renderConnect() {
    return (
      <div className="workspace-grid">
        <section className="panel full">
          <SectionHead icon={<ServerCog size={20} />} title="连接学校服务器" description="服务器地址和学校代码由学校提供。填写后即可登录；连接失败时可先检查连接。" />
          <Form layout="vertical">
            <Form.Item label="学校服务器地址">
              <Input value={serverUrl} disabled={Boolean(token) || offlineUnlocked} onChange={(event) => setServerUrl(event.target.value)} placeholder="例如：https://grade.school.edu" />
            </Form.Item>
            <details><summary>连接检查与地址保存（可选）</summary><Space wrap>
              <Button type="primary" icon={<Settings size={16} />} disabled={Boolean(token)} onClick={saveServerForSession}>
                保存服务器地址
              </Button>
              <Button icon={<Wifi size={16} />} loading={isCheckingHealth} disabled={offlineUnlocked || !isOnline} onClick={handleHealthCheck}>
                检查连接
              </Button>
            </Space></details>
          </Form>
          {healthResult && <Alert className="section-alert" showIcon type={healthResult.ok ? "success" : "error"} message={healthResult.message} description={`${healthResult.server} · ${healthResult.elapsedMs} 毫秒`} />}
          {diagnosticError && <Alert className="section-alert" type="warning" message={diagnosticError} showIcon />}
          <h3>学校账号</h3>
          <Form layout="vertical">
            {!user && rememberedAccounts.length > 0 && (
              <Form.Item label="本机已保存的账号">
                <Select aria-label="本机已保存的账号" allowClear placeholder="选择账号或手动填写"
                  value={selectedAccount?.id} onChange={selectRememberedAccount} disabled={isLoggingIn || isLoggingOut}
                  options={rememberedAccounts.map((account) => ({
                    value: account.id,
                    label: `${account.username}（${account.tenantCode}）· ${account.serverUrl}${account.scope ? "" : " · 旧版登录"}`
                  }))} />
              </Form.Item>
            )}
            <Form.Item label="学校代码">
              <Input value={tenantCode} onChange={(event) => setTenantCode(event.target.value)} />
            </Form.Item>
            <Form.Item label="账号">
              <Input value={username} onChange={(event) => setUsername(event.target.value)} />
            </Form.Item>
            <Form.Item label="密码">
              <Input.Password value={password} onChange={(event) => setPassword(event.target.value)} onPressEnter={() => void leaveThen(handleLogin)} />
            </Form.Item>
            <Form.Item>
              <Checkbox checked={rememberLogin} disabled={!credentialStoreReady} onChange={(event) => setRememberLogin(event.target.checked)}>
                保存本账号的登录信息
              </Checkbox>
              {credentialStoreReady && <p className="muted">密码保存在当前 Windows 用户的系统凭据库。有多个已保存账号时，启动后请选择账号。</p>}
            </Form.Item>
            {hasDurableDesktopStore() && <Form.Item>
              <Checkbox checked={enableOfflineAccess} onChange={(event) => setEnableOfflineAccess(event.target.checked)}>允许本机离线解锁本账号草稿</Checkbox>
              <p className="muted">{offlineAccess && offlineAccess.actorId === user?.id && offlineAccess.tenantId === user?.tenant_id && offlineAccess.server === serverUrl && new Date(offlineAccess.expiresAt).getTime() > Date.now()
                ? <>可离线解锁至 {formatDate(offlineAccess.expiresAt)}；仅限当前 Windows 用户的本机加密数据，获取任务和上传仍需在线登录。退出登录或清除保存信息会撤销。</>
                : "在线登录后生效，仅当前 Windows 用户可用。有效期不超过本次登录，最长七天；退出登录或清除保存信息会撤销。"}</p>
            </Form.Item>}
            <Space wrap>
              <Button type="primary" icon={<LogIn size={16} />} loading={isLoggingIn} onClick={() => void leaveThen(handleLogin)}>
                登录
              </Button>
              {!user && selectedAccount?.savedLogin && (
                <Button disabled={!isOnline || isLoggingIn || isLoggingOut} onClick={() => void leaveThen(handleSavedLogin)}>
                  使用已保存的登录信息
                </Button>
              )}
              <Button icon={<ShieldAlert size={16} />} disabled={!token} onClick={handleCheckSession}>
                查看登录状态
              </Button>
              <Button disabled={!token && !durableScopeKey} loading={isLoggingOut} onClick={() => void leaveThen(handleLogout)}>
                退出登录
              </Button>
              <Button disabled={!credentialStoreReady || (!user && !selectedAccount) || isLoggingIn || isLoggingOut} onClick={() => void leaveThen(handleForgetStoredLogin)}>
                清除已保存登录
              </Button>
            </Space>
          </Form>
          {offlineAccess && !user && <Button loading={isLoggingIn} disabled={isLoggingOut} onClick={() => void leaveThen(async () => { if (await handleUnlockOffline()) setWorkspace("offline"); })}>解锁 {offlineAccess.username}（{offlineAccess.tenantCode}）的本机草稿</Button>}
          {offlineAccessMessage && <Alert className="section-alert" type="info" message={offlineAccessMessage} showIcon />}
          {credentialStoreMessage && <Alert className="section-alert" type={credentialStoreReady ? "info" : "warning"} message={credentialStoreMessage} showIcon />}
          {authError && <Alert className="section-alert" type="error" message={authError} showIcon />}
          {token && <Space wrap className="section-alert"><span>登录成功，接下来：</span><Button type="primary" onClick={() => void leaveThen(() => setWorkspace("tasks"))}>查看我的任务</Button><Button onClick={() => void leaveThen(() => setWorkspace("scan"))}>导入答卷</Button></Space>}
          {legacyDataPresent && token && <div className="legacy-claim-panel">
            <Alert type="warning" showIcon message="检测到旧版未绑定账号的本地数据" description="请先由管理员核对该工作站旧扫描队列和离线草稿确属当前登录账号。认领会迁入当前账号的加密存储；若当前账号已有本地记录，操作会拒绝。" />
            <Checkbox checked={legacyClaimConfirmed} onChange={(event) => setLegacyClaimConfirmed(event.target.checked)}>我已核对旧数据归属当前账号</Checkbox>
            <Button disabled={!legacyClaimConfirmed} loading={isClaimingLegacy} onClick={() => void handleClaimLegacy()}>认领并迁移旧数据</Button>
            {legacyClaimError && <Alert type="error" showIcon message={legacyClaimError} />}
          </div>}
          {user && (
            <div className="identity-strip">
              <span>{user.display_name || user.username}</span>
              <Tag color="blue">{user.tenant_code}</Tag>
              <Tag>{user.roles.join(", ") || "无角色"}</Tag>
              {expiresAt && <span className="muted">过期：{formatDate(expiresAt)}</span>}
            </div>
          )}
        </section>
      </div>
    );
  }

  function renderTasks() {
    const columns: TableColumnsType<ReviewTask> = [
      { title: "匿名号", dataIndex: "anonymous_code", width: 130 },
      { title: "题号", dataIndex: "question_no", width: 90 },
      {
        title: "来源",
        dataIndex: "source",
        render: (value: string) => sourceLabels[value] ?? "其他来源"
      },
      {
        title: "状态",
        dataIndex: "status",
        width: 110,
        render: (value: string) => <Tooltip title={reviewTaskState(value).detail}><Tag>{reviewTaskState(value).label}</Tag></Tooltip>
      },
      { title: "优先级", dataIndex: "priority", width: 90 },
      { title: "创建时间", dataIndex: "created_at", render: formatDate },
      { title: "考试", dataIndex: "exam_id", render: (value: string) => <Tooltip title={value}>{examNames[value] ?? "考试名称暂不可读"}</Tooltip> },
      { title: "截止时间", dataIndex: "due_at", render: (value?: string) => value ? formatDate(value) : "未设置" },
      { title: "操作", key: "open", render: (_value, task) => <Button disabled={!token || !reviewTaskState(task.status).canGrade} onClick={() => void leaveThen(() => { setOfflineTaskId(task.id); setWorkspace("offline"); })}>开始阅卷</Button> }
    ];
    return (
      <section className="panel full">
        <SectionHead
          icon={<ListChecks size={20} />}
          title="复核任务列表"
          description={`当前列表 ${tasks.length} 项。选择开始阅卷会打开已有本机草稿，或下载所选任务材料。`}
          action={
            <Button icon={<RefreshCw size={16} />} loading={isLoadingTasks} disabled={!token} onClick={handleLoadTasks}>
              刷新任务
            </Button>
          }
        />
        {!token && <Alert type="warning" message="请先在线登录，再读取分配给你的任务。已保存草稿可在离线阅卷中加载。" showIcon />}
        {taskError && <Alert className="section-alert" type="error" message={taskError} showIcon />}
        <Table rowKey="id" size="middle" columns={columns} dataSource={tasks} loading={isLoadingTasks} scroll={{ x: 760 }} locale={{ emptyText: <Empty description="暂无真实任务" /> }} />
      </section>
    );
  }


  function renderOffline() {
    const canRecoverAfterRestart = offlineAccess?.actorId === user?.id && offlineAccess?.tenantId === user?.tenant_id
      && offlineAccess?.server === serverUrl && new Date(offlineAccess.expiresAt).getTime() > Date.now();
    let offlineRecoveryDescription: string;
    if (canRecoverAfterRestart) {
      offlineRecoveryDescription = "请先加密保存草稿与已准备的答卷原件；重启后可在连接登录页解锁。未保存、超限或不支持的原件需联网恢复，获取新任务和上传仍需在线登录。";
    } else if (offlineAccess && user) {
      offlineRecoveryDescription = "当前未保存评分仍保留。请在本页联网验证同一账号后续期，再加密保存；续期失败也可以留在本页重试。";
    } else {
      offlineRecoveryDescription = "跨重启继续阅卷前，请到连接登录页勾选本机离线授权并再次在线登录。当前编辑内容仍须加密保存。";
    }
    return (
      <>
      {hasDurableDesktopStore() && <Alert className="section-alert" type={canRecoverAfterRestart ? "info" : "warning"} showIcon
        message={canRecoverAfterRestart ? `本机离线恢复有效至 ${new Date(offlineAccess!.expiresAt).toLocaleString("zh-CN")}` : "本机离线恢复尚未启用或已过期"}
        description={offlineRecoveryDescription} />}
      {hasDurableDesktopStore() && offlineAccess && user && (offlineUnlocked || !canRecoverAfterRestart) && <section className="panel full">
        <p>续期当前账号：{offlineAccess.username}（{offlineAccess.tenantCode}） · {offlineAccess.server}</p>
        <Form layout="vertical"><Form.Item label="当前账号密码"><Input.Password value={password} disabled={isLoggingIn} onChange={(event) => setPassword(event.target.value)} autoComplete="current-password" /></Form.Item>
          <Button loading={isLoggingIn} disabled={!isOnline || !password || isLoggingIn || isLoggingOut} onClick={() => void handleRenewOfflineAccess(password)}>联网续期并保留当前评分</Button></Form>
      </section>}
      {offlineAccessMessage && <Alert className="section-alert" type="info" message={offlineAccessMessage} showIcon />}
      {authError && <Alert className="section-alert" type="error" message={authError} showIcon />}
      {/* 同账号续期不离开工作区；新租约传给原编辑器，未保存输入继续由统一离开保护负责。 */}
      <OfflineWorkbench key={editorAccountKey} durableScopeKey={durableScopeKey} client={client} token={token} user={user} isOnline={isOnline} onLog={logEvent} registerLeaveGuard={registerLeaveGuard} initialTaskId={offlineTaskId} />
      </>
    );
  }

  function renderSync() {
    const draftItems: SyncQueueItem[] = offlineDrafts.map((draft) => ({ id: draft.taskId, title: `评分草稿 · ${draft.anonymousCode}`, kind: "offline_grade",
      status: ({ draft: "pending", syncing: "uploading", synced: "succeeded", failed: "failed", conflict: "conflict" } as const)[draft.syncStatus],
      progress: draft.syncStatus === "synced" ? 100 : 0, updatedAt: draft.savedAt,
      detail: `${draft.syncMessage ?? "已保存到本机，尚未提交"} / 保存 ${formatDate(draft.savedAt)}` }));
    return (
      <section className="panel full">
        <SectionHead icon={<CloudUpload size={20} />} title="同步队列" description="查看答卷上传和本机评分草稿的真实状态；评分草稿可打开继续同步或核对回执。" />
        {offlineQueueError && <Alert type="error" message={offlineQueueError} showIcon />}
        <ScanQueueRecovery status={scanQueue.queueRestoreStatus} error={scanQueue.queueRestoreError} onRetry={() => void scanQueue.restoreQueue()} onDiagnostics={() => setWorkspace("diagnostics")} />
        {scanQueue.queueContextError && <Alert type="warning" showIcon message={scanQueue.queueContextError} />}
        <Button disabled={!token || !isOnline || !queue.length} loading={scanQueue.loadingQueueContext} onClick={() => void scanQueue.refreshQueueContext()}>重新读取考试与批次名称</Button>
        <QueueList items={[...queue, ...draftItems]} emptyText={scanQueue.queueRestoreStatus === "ready" ? undefined : false} onOpen={(item) => void leaveThen(() => {
          if (item.kind === "offline_grade") { setOfflineTaskId(item.id); setWorkspace("offline"); }
          else if (item.examId && item.captureBatchId) { capture.handleOpenQueueContext(item.examId, item.captureBatchId); setWorkspace("scan"); }
          else setOfflineQueueError("该文件缺少原考试或采集批次，请联系学校管理员核对上传记录后再定位。");
        })} />
      </section>
    );
  }

  function renderDiagnostics() {
    const scanItems = queue.filter((item) => item.kind === "scan_upload");
    const recentErrors = logs.filter((entry) => entry.level === "error").slice(0, 5);
    const pendingUploads = scanItems.filter((item) => item.status === "pending" || item.status === "uploading").length;
    const failedUploads = scanItems.filter((item) => item.status === "failed").length;
    const localCacheBytes = estimateLocalCacheBytes();
    return (
      <div className="workspace-grid two">
        <section className="panel">
          <SectionHead
            icon={<Stethoscope size={20} />}
            title="运行时诊断"
            description="当前客户端运行环境（原生／浏览器开发模式）。"
            action={
              <Button icon={<RefreshCw size={16} />} onClick={refreshCapabilities}>
                刷新
              </Button>
            }
          />
          {diagnostics ? (
            <div className="diagnostic-list">
              <StatusLine label="Runtime" value={diagnostics.runtime} tone="ready" />
              <StatusLine label="Platform" value={diagnostics.platform} tone="idle" />
              <StatusLine label="Version" value={diagnostics.appVersion} tone="idle" />
              <StatusLine label="Log path" value={diagnostics.logPath ?? "未返回"} tone="idle" />
            </div>
          ) : (
            <Empty description="诊断信息读取中" />
          )}
          <Button className="section-button" icon={<Wifi size={16} />} loading={isCheckingHealth} disabled={offlineUnlocked || !isOnline} onClick={handleHealthCheck}>
            检查连接
          </Button>
          {healthResult && <Alert className="section-alert" showIcon type={healthResult.ok ? "success" : "error"} message={healthResult.message} description={`${healthResult.server} · ${healthResult.elapsedMs} 毫秒`} />}
          {diagnosticError && <Alert className="section-alert" type="warning" message={diagnosticError} showIcon />}
        </section>

        <section className="panel">
          <SectionHead
            icon={<ServerCog size={20} />}
            title="服务端连接"
            description="学校服务器状态（/api/v1/system/status）；未配置的依赖会单独标明。"
            action={
              <Button icon={<RefreshCw size={16} />} loading={isCheckingServiceStatus} disabled={!token || !isOnline} onClick={handleSystemStatusCheck}>
                检查状态
              </Button>
            }
          />
          <div className="diagnostic-list">
            <StatusLine label="Server" value={serverUrl} tone={serviceStatusTone(serviceStatus)} />
            <StatusLine label="Status" value={serviceStatus?.status ?? "未检查"} tone={serviceStatusTone(serviceStatus)} />
            <StatusLine label="Service" value={serviceStatus ? `${serviceStatus.service} / ${serviceStatus.environment}` : "未返回"} tone="idle" />
            <StatusLine label="Generated" value={serviceStatus ? formatDate(serviceStatus.generated_at) : "未返回"} tone="idle" />
          </div>
          {serviceStatus && (
            <div className="dependency-chip-list">
              {serviceStatus.dependencies.map((dependency) => (
                <Tooltip key={dependency.name} title={dependency.error ?? dependency.detail ?? `${dependency.duration_ms} ms`}>
                  <Tag color={dependencyTone(dependency.status)}>
                    {dependency.name}: {dependencyLabel(dependency.status)}
                  </Tag>
                </Tooltip>
              ))}
            </div>
          )}
        </section>

        <section className="panel">
          <SectionHead icon={<ShieldAlert size={20} />} title="本地能力状态" description="未接入能力必须明确显示，不作为真实可用能力。" />
          <div className="capability-list">
            {capabilities.map((capability) => (
              <div className="capability-row" key={capability.key}>
                <div>
                  <strong>{capability.name}</strong>
                  <p>{capability.detail}</p>
                </div>
                <CapabilityTag status={capability.status} />
              </div>
            ))}
          </div>
        </section>

        <section className="panel">
          <SectionHead icon={<HardDrive size={20} />} title="本地缓存与上传队列" description="基于当前客户端本地缓存和真实上传队列统计。" />
          <div className="diagnostic-summary-grid">
            <div>
              <span>界面缓存大小</span>
              <strong>{formatBytes(localCacheBytes)}</strong>
              <small>localStorage 估算，不含原件</small>
            </div>
            <div>
              <span>离线草稿</span>
              <strong>{offlineDraftCount}</strong>
              <small>{hasDurableDesktopStore() ? "加密 SQLite 草稿" : "浏览器开发草稿"}</small>
            </div>
            <div>
              <span>待上传</span>
              <strong>{pendingUploads}</strong>
              <small>等待上传/上传中</small>
            </div>
            <div>
              <span>失败队列</span>
              <strong>{failedUploads}</strong>
              <small>需人工处理</small>
            </div>
          </div>
          <NativeStoragePanel scope={durableScopeKey} />
          <div className="local-cache-security">
            <StatusLine
              label="缓存安全"
              value={localCacheSecurity.status === "passed" ? "未发现敏感缓存" : `${localCacheSecurity.issues.length} 个风险`}
              tone={localCacheSecurity.status === "passed" ? "ready" : "warning"}
            />
            <p>
              已扫描 {localCacheSecurity.scannedKeys} 个本地缓存键，最近检查 {formatDate(localCacheSecurity.checkedAt)}
            </p>
            {localCacheSecurity.issues.length ? (
              <div className="dependency-chip-list">
                {localCacheSecurity.issues.map((issue) => (
                  <Tooltip key={`${issue.key}-${issue.message}`} title={issue.message}>
                    <Tag color={issue.severity === "critical" ? "error" : "warning"}>{issue.key}</Tag>
                  </Tooltip>
                ))}
              </div>
            ) : null}
          </div>
        </section>

        <section className="panel full">
          <SectionHead icon={<ScrollText size={20} />} title="最近错误日志" description="客户端错误日志：仅本机记录，级别为 error。" />
          <div className="log-list">
            {recentErrors.length ? (
              recentErrors.map((entry) => (
                <div className="log-row" key={entry.id}>
                  <Tag color="error">{entry.level}</Tag>
                  <span>{formatDate(entry.at)}</span>
                  <strong>{entry.message}</strong>
                  {entry.context && <p>{entry.context}</p>}
                </div>
              ))
            ) : (
              <Empty description="暂无 error 日志" />
            )}
          </div>
        </section>
      </div>
    );
  }

  function renderLogs() {
    return (
      <section className="panel full">
        <SectionHead
          icon={<ScrollText size={20} />}
          title="本地日志"
          description="本机关键操作记录。学校审计请由有权限的管理员在管理端查看。"
          action={
            <Button
              danger
              onClick={() => void clearLogs()
                .catch((error) => setDiagnosticError(getUserErrorMessage(error, "本地日志清除失败")))}
            >
              清空本地日志
            </Button>
          }
        />
        <div className="log-list">
          {logs.length ? (
            logs.map((entry) => (
              <div className="log-row" key={entry.id}>
                <Tag color={logTagColor(entry.level)}>{entry.level}</Tag>
                <span>{formatDate(entry.at)}</span>
                <strong>{entry.message}</strong>
                {entry.context && <p>{entry.context}</p>}
              </div>
            ))
          ) : (
            <Empty description="暂无本地日志" />
          )}
        </div>
      </section>
    );
  }
}

export default App;
