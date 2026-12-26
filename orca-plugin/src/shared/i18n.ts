export type LanguageSetting = 'auto' | 'en' | 'zh-CN'
export type ResolvedLocale = 'en' | 'zh-CN'

export function normalizeLanguageSetting(val: unknown): LanguageSetting {
  if (val === 'en' || val === 'zh-CN') return val
  return 'auto'
}

export function resolveLocale(setting: LanguageSetting, hostLocale?: string): ResolvedLocale {
  if (setting === 'en' || setting === 'zh-CN') return setting
  const loc = (hostLocale || '').toLowerCase()
  if (loc.startsWith('zh')) return 'zh-CN'
  return 'en'
}

export interface Messages {
  appTitle: string
  appSubtitle: string
  statusOnline: string
  statusReconnecting: string
  statusOffline: string
  statusBarOnline: (targetIp: string) => string
  statusBarReconnecting: string
  statusBarOffline: string
  directSkillWarning: string
  fingerprintMismatchError: string
  alreadyBoundTitle: string
  alreadyBoundBody: string
  rePairingTitle: string
  rePairingBody: string
  missingRelayAddrError: string
  missingPairingCodeError: string
  connectingLog: (addr: string, op: string) => string
  connectedLog: (targetIp: string) => string
  disconnectedLog: string
  targetSwitchedLog: (targetIp: string) => string
  connectFailedError: (detail: string) => string
  connectFailedLog: (detail: string) => string
  workerUnavailableError: (detail: string) => string
  connectRequestFailedError: (detail: string) => string
  disconnectRequestFailedError: (detail: string) => string
  connectionSectionTitle: string
  operatorLabel: string
  operatorHint: string
  operatorPlaceholder: string
  relayAddrLabel: string
  relayAddrPlaceholder: string
  pairingCodeLabel: string
  pairingCodeSavedHint: string
  pairingCodePlaceholder: string
  showCode: string
  hideCode: string
  connectBtn: string
  disconnectBtn: string
  cancelReconnectBtn: string
  connectingBtn: string
  reconnectingTitle: string
  reconnectingSubtitle: string
  relayShutdownError: string
  reconnectTimeoutError: string
  reverseRdpLabel: string
  reverseRdpAutoResetHint: string
  localRdpNotListeningWarn: string
  reverseRdpEnabledLog: string
  reverseRdpDisabledLog: string
  activeTargetTitle: string
  activeTargetHint: string
  notConnected: string
  mappedEndpointsTitle: string
  targetPortLabel: (port: number) => string
  copyBtn: string
  copiedBtn: string
  activityLogTitle: string
  idleLog: string
  langToggleLabel: string
  engineMissingTitle: string
  engineMissingBody: string
  engineOutdatedTitle: string
  engineOutdatedBody: (current: string, required: string) => string
  engineLegacyVersion: string
  engineDownloadBtn: string
  engineUpdateBtn: string
  engineOpenDirBtn: string
  engineFolderFooterBtn: string
  engineRecheckBtn: string
  engineReadyBadge: string
  statusNotifyOnline: (targetIp: string, ports: string) => string
  statusNotifyError: (status: string, err: string) => string
  statusNotifyBasic: (status: string) => string
}

const EN: Messages = {
  appTitle: 'Onsite SSH Tunnel',
  appSubtitle: 'Encrypted Relay',
  statusOnline: 'Online',
  statusReconnecting: 'Reconnecting',
  statusOffline: 'Offline',
  statusBarOnline: (ip) => (ip ? `Tunnel: ${ip}` : 'Tunnel: Online'),
  statusBarReconnecting: 'Tunnel: Reconnecting...',
  statusBarOffline: 'Tunnel: Offline',
  directSkillWarning:
    'Warning: Your Ethernet cable is connected to the relay server. Do NOT use direct-link troubleshooting skills, or you may query the relay server instead of the target.',
  fingerprintMismatchError:
    'Relay server restarted with a new certificate. Please enter the new pairing code.',
  alreadyBoundTitle: 'SSH Tunnel: Already Bound',
  alreadyBoundBody: 'The relay server is currently bound by another operator.',
  rePairingTitle: 'SSH Tunnel: Re-pairing Required',
  rePairingBody:
    'The relay server certificate changed. Enter the new pairing code in the SSH Tunnel panel.',
  missingRelayAddrError: 'Relay server direct-link address is required.',
  missingPairingCodeError: '4-digit pairing code is required.',
  connectingLog: (addr, op) => `Connecting to ${addr} (operator=${op || 'unknown'})...`,
  connectedLog: (ip) => `Connected to relay server; active target = ${ip}`,
  disconnectedLog: 'Disconnected.',
  targetSwitchedLog: (ip) => `Relay server switched target -> ${ip}`,
  connectFailedError: (detail) => (detail ? `Connection failed: ${detail}` : 'Connection failed.'),
  connectFailedLog: (detail) => `Connect failed: ${detail}`,
  workerUnavailableError: (detail) => `Worker unavailable: ${detail}`,
  connectRequestFailedError: (detail) => `Connect request failed: ${detail}`,
  disconnectRequestFailedError: (detail) => `Disconnect request failed: ${detail}`,
  connectionSectionTitle: 'Connection',
  operatorLabel: 'Operator Name',
  operatorHint: 'Display only',
  operatorPlaceholder: 'e.g. zhangsan (optional)',
  relayAddrLabel: 'Relay Server Direct-Link Address',
  relayAddrPlaceholder: '192.168.5.107:7443',
  pairingCodeLabel: '4-Digit Pairing Code',
  pairingCodeSavedHint: 'Saved (leave blank to reuse)',
  pairingCodePlaceholder: 'e.g. 4829',
  showCode: 'Show',
  hideCode: 'Hide',
  connectBtn: 'Connect Tunnel',
  disconnectBtn: 'Disconnect',
  cancelReconnectBtn: 'Cancel Reconnect',
  connectingBtn: 'Connecting...',
  reconnectingTitle: 'Reconnecting to relay server...',
  reconnectingSubtitle:
    'Will recover automatically if the cable is plugged back in. Click below to cancel if the relay server was closed.',
  relayShutdownError: 'Relay server was closed. Tunnel disconnected.',
  reconnectTimeoutError: 'Relay server is unreachable. Stopped reconnecting automatically.',
  reverseRdpLabel: 'Allow Reverse RDP (mstsc)',
  reverseRdpAutoResetHint: 'Auto-resets to off on disconnect',
  localRdpNotListeningWarn:
    'Remote Desktop is not listening on this laptop (requires Windows 11 Pro with Remote Desktop enabled).',
  reverseRdpEnabledLog: 'Reverse RDP enabled for current session (auto-resets on disconnect).',
  reverseRdpDisabledLog: 'Reverse RDP disabled (active RDP sessions closed).',
  activeTargetTitle: 'Active Target Server',
  activeTargetHint: 'Read-only · switch on relay console',
  notConnected: 'Not connected',
  mappedEndpointsTitle: 'Local Port Forwards',
  targetPortLabel: (p) => (p === 22 ? 'SFTP / SSH' : p === 3306 ? 'MySQL' : `Port ${p}`),
  copyBtn: 'Copy',
  copiedBtn: 'Copied',
  activityLogTitle: 'Activity Log',
  idleLog: 'No recent events.',
  langToggleLabel: '中文',
  engineMissingTitle: 'Background Engine Not Found (tunnel-laptop.exe)',
  engineMissingBody:
    'Download tunnel-laptop.exe and place it into the folder below. Do NOT double-click or run it manually — Orca will start it automatically.',
  engineOutdatedTitle: 'Engine Update Required (tunnel-laptop.exe)',
  engineOutdatedBody: (cur, req) =>
    `Installed engine (${cur}) does not match plugin v${req}. Download the latest tunnel-laptop.exe and overwrite it in the folder below — idle engine processes are stopped automatically.`,
  engineLegacyVersion: 'legacy / unknown',
  engineDownloadBtn: 'Download Engine',
  engineUpdateBtn: 'Download Latest',
  engineOpenDirBtn: 'Open Engine Folder',
  engineFolderFooterBtn: 'Engine Folder',
  engineRecheckBtn: 'Re-check',
  engineReadyBadge: 'Engine Ready',
  statusNotifyOnline: (ip, ports) => `Online | Target: ${ip} | Ports: ${ports}`,
  statusNotifyError: (st, err) => `${st.toUpperCase()} | ${err}`,
  statusNotifyBasic: (st) => `Status: ${st.toUpperCase()}`
}

const ZH: Messages = {
  appTitle: 'Onsite SSH Tunnel',
  appSubtitle: '加密中转隧道',
  statusOnline: '已连接',
  statusReconnecting: '重连中',
  statusOffline: '未连接',
  statusBarOnline: (ip) => (ip ? `隧道: ${ip}` : '隧道: 已连接'),
  statusBarReconnecting: '隧道: 重连中...',
  statusBarOffline: '隧道: 未连接',
  directSkillWarning:
    '当前网线连接的是中转服务器，请勿使用直连排查技能，否则可能查到中转服务器的数据',
  fingerprintMismatchError: '中转服务器已重启并生成新证书，请重新输入新的配对码。',
  alreadyBoundTitle: 'SSH 隧道：已被占用',
  alreadyBoundBody: '中转服务器当前已被另一名实施人员占用。',
  rePairingTitle: 'SSH 隧道：需要重新配对',
  rePairingBody: '中转服务器证书已更新，请在 SSH Tunnel 面板重新输入新的配对码。',
  missingRelayAddrError: '请填写中转服务器直连地址。',
  missingPairingCodeError: '请填写 4 位数字配对码。',
  connectingLog: (addr, op) => `正在连接 ${addr}（操作人=${op || 'unknown'}）...`,
  connectedLog: (ip) => `已连接到中转服务器；当前目标 = ${ip}`,
  disconnectedLog: '已断开连接。',
  targetSwitchedLog: (ip) => `中转服务器已切换目标 -> ${ip}`,
  connectFailedError: (detail) => (detail ? `连接失败：${detail}` : '连接失败。'),
  connectFailedLog: (detail) => `连接失败：${detail}`,
  workerUnavailableError: (detail) => `后台工作进程不可用：${detail}`,
  connectRequestFailedError: (detail) => `连接请求失败：${detail}`,
  disconnectRequestFailedError: (detail) => `断开请求失败：${detail}`,
  connectionSectionTitle: '隧道连接',
  operatorLabel: '操作人姓名',
  operatorHint: '仅作显示，不作认证',
  operatorPlaceholder: '例如 zhangsan（选填）',
  relayAddrLabel: '中转服务器直连地址',
  relayAddrPlaceholder: '192.168.5.107:7443',
  pairingCodeLabel: '4 位数字配对码',
  pairingCodeSavedHint: '已保存，留空复用',
  pairingCodePlaceholder: '例如 4829',
  showCode: '显示',
  hideCode: '隐藏',
  connectBtn: '连接隧道',
  disconnectBtn: '断开连接',
  cancelReconnectBtn: '取消重连',
  connectingBtn: '正在连接...',
  reconnectingTitle: '正在重连中转服务器...',
  reconnectingSubtitle: '网线插回后会自动恢复；如已关闭中转机，点击下方按钮取消重连。',
  relayShutdownError: '中转服务器已关闭，隧道已断开。',
  reconnectTimeoutError: '中转服务器无响应，已自动停止重连。',
  reverseRdpLabel: '允许目标机远程桌面到本机',
  reverseRdpAutoResetHint: '断开后自动关闭',
  localRdpNotListeningWarn: '本机未开启远程桌面（需要 Win11 专业版）',
  reverseRdpEnabledLog: '已开启反向远程桌面（断开后自动关闭）。',
  reverseRdpDisabledLog: '已关闭反向远程桌面（已断开现有远程桌面会话）。',
  activeTargetTitle: '当前目标服务器',
  activeTargetHint: '只读 · 在中转服务器控制台切换',
  notConnected: '未连接',
  mappedEndpointsTitle: '本地映射端口',
  targetPortLabel: (p) => (p === 22 ? 'SFTP / SSH' : p === 3306 ? 'MySQL' : `端口 ${p}`),
  copyBtn: '复制',
  copiedBtn: '已复制',
  activityLogTitle: '活动日志',
  idleLog: '暂无日志。',
  langToggleLabel: 'EN',
  engineMissingTitle: '未检测到后台隧道引擎（tunnel-laptop.exe）',
  engineMissingBody:
    '请下载 tunnel-laptop.exe 后直接放入下方目录，无需手动双击运行——点击「连接隧道」时插件会自动在后台启动它。',
  engineOutdatedTitle: '需要更新后台隧道引擎（tunnel-laptop.exe）',
  engineOutdatedBody: (cur, req) =>
    `当前引擎版本（${cur}）与插件 v${req} 不一致。请下载新版 tunnel-laptop.exe 并直接覆盖放入下方目录（点击「打开存放目录」时会自动释放占用，无需手动结束进程）。`,
  engineLegacyVersion: '旧版',
  engineDownloadBtn: '下载引擎',
  engineUpdateBtn: '下载新版引擎',
  engineOpenDirBtn: '打开存放目录',
  engineFolderFooterBtn: '引擎目录',
  engineRecheckBtn: '重新检测',
  engineReadyBadge: '引擎已就绪',
  statusNotifyOnline: (ip, ports) => `在线 | 目标: ${ip} | 端口: ${ports}`,
  statusNotifyError: (st, err) => `${st.toUpperCase()} | ${err}`,
  statusNotifyBasic: (st) => `状态: ${st.toUpperCase()}`
}

export function getMessages(locale: ResolvedLocale): Messages {
  return locale === 'zh-CN' ? ZH : EN
}
