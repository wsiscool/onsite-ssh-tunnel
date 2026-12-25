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
  operatorLabel: string
  operatorPlaceholder: string
  relayAddrLabel: string
  relayAddrPlaceholder: string
  pairingCodeLabel: string
  pairingCodeSavedHint: string
  pairingCodePlaceholder: string
  connectBtn: string
  disconnectBtn: string
  activeTargetTitle: string
  notConnected: string
  mappedEndpointsTitle: string
  activityLogTitle: string
  idleLog: string
  langToggleLabel: string
  statusNotifyOnline: (targetIp: string, ports: string) => string
  statusNotifyError: (status: string, err: string) => string
  statusNotifyBasic: (status: string) => string
}

const EN: Messages = {
  appTitle: 'Onsite SSH Tunnel',
  statusOnline: 'ONLINE',
  statusReconnecting: 'RECONNECTING',
  statusOffline: 'OFFLINE',
  statusBarOnline: (ip) => (ip ? `Tunnel: ${ip}` : 'Tunnel: Online'),
  statusBarReconnecting: 'Tunnel: Reconnecting...',
  statusBarOffline: 'Tunnel: Offline',
  directSkillWarning:
    'Warning: Your Ethernet cable is connected to relay Server A. Do NOT use direct-link troubleshooting skills, or you may query Server A instead of Server B.',
  fingerprintMismatchError:
    'Server A restarted with a new certificate. Please enter the new pairing code.',
  alreadyBoundTitle: 'SSH Tunnel: Already Bound',
  alreadyBoundBody: 'Server A is currently bound by another operator.',
  rePairingTitle: 'SSH Tunnel: Re-pairing Required',
  rePairingBody:
    'Server A restarted with a new certificate. Enter the new pairing code in the SSH Tunnel panel.',
  missingRelayAddrError: 'Server A direct-link address is required.',
  missingPairingCodeError: 'Pairing code (WD-...) is required.',
  connectingLog: (addr, op) => `Connecting to ${addr} (operator=${op || 'unknown'})...`,
  connectedLog: (ip) => `Connected to Server A; active target B = ${ip}`,
  disconnectedLog: 'Disconnected.',
  targetSwitchedLog: (ip) => `Target switched on Server A -> ${ip}`,
  connectFailedError: (detail) => (detail ? `Connection failed: ${detail}` : 'Connection failed.'),
  connectFailedLog: (detail) => `Connect failed: ${detail}`,
  workerUnavailableError: (detail) => `Worker unavailable: ${detail}`,
  connectRequestFailedError: (detail) => `Connect request failed: ${detail}`,
  disconnectRequestFailedError: (detail) => `Disconnect request failed: ${detail}`,
  operatorLabel: 'Operator Name (self-declared, saved in settings)',
  operatorPlaceholder: 'e.g. zhangsan (optional)',
  relayAddrLabel: 'Server A Direct-Link Address',
  relayAddrPlaceholder: '192.168.5.107:7443',
  pairingCodeLabel: 'Pairing Code (WD-...)',
  pairingCodeSavedHint: ' — saved in Orca secrets (leave blank to reuse)',
  pairingCodePlaceholder: 'WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX',
  connectBtn: 'Connect',
  disconnectBtn: 'Disconnect',
  activeTargetTitle: 'Active Target (Read-Only — Switch on Server A)',
  notConnected: '(not connected)',
  mappedEndpointsTitle: 'Mapped Local Endpoints',
  activityLogTitle: 'Activity Log',
  idleLog: 'Idle.',
  langToggleLabel: '中文',
  statusNotifyOnline: (ip, ports) => `Online | Target B: ${ip} | Ports: ${ports}`,
  statusNotifyError: (st, err) => `${st.toUpperCase()} | ${err}`,
  statusNotifyBasic: (st) => `Status: ${st.toUpperCase()}`
}

const ZH: Messages = {
  appTitle: 'Onsite SSH Tunnel',
  statusOnline: '在线',
  statusReconnecting: '重连中',
  statusOffline: '离线',
  statusBarOnline: (ip) => (ip ? `隧道: ${ip}` : '隧道: 在线'),
  statusBarReconnecting: '隧道: 重连中...',
  statusBarOffline: '隧道: 离线',
  directSkillWarning:
    '当前网线连接的是中转服务器 A，请勿使用直连排查技能，否则可能查到 A 的数据',
  fingerprintMismatchError: '中转服务器 A 已重启并生成新证书，请重新输入新的配对码。',
  alreadyBoundTitle: 'SSH 隧道：已被占用',
  alreadyBoundBody: '中转服务器 A 当前已被另一名实施人员占用。',
  rePairingTitle: 'SSH 隧道：需要重新配对',
  rePairingBody: '中转服务器 A 证书已更新，请在 SSH Tunnel 面板重新输入新的配对码。',
  missingRelayAddrError: '请填写中转服务器 A 的直连地址。',
  missingPairingCodeError: '请填写配对码（WD-...）。',
  connectingLog: (addr, op) => `正在连接 ${addr}（操作人=${op || 'unknown'}）...`,
  connectedLog: (ip) => `已连接到中转服务器 A；当前目标服务器 B = ${ip}`,
  disconnectedLog: '已断开连接。',
  targetSwitchedLog: (ip) => `中转服务器 A 已切换目标服务器 B -> ${ip}`,
  connectFailedError: (detail) => (detail ? `连接失败：${detail}` : '连接失败。'),
  connectFailedLog: (detail) => `连接失败：${detail}`,
  workerUnavailableError: (detail) => `后台工作进程不可用：${detail}`,
  connectRequestFailedError: (detail) => `连接请求失败：${detail}`,
  disconnectRequestFailedError: (detail) => `断开请求失败：${detail}`,
  operatorLabel: '操作人姓名（自行填写，仅作显示，不作认证依据）',
  operatorPlaceholder: '例如 zhangsan（选填）',
  relayAddrLabel: '中转服务器 A 直连地址',
  relayAddrPlaceholder: '192.168.5.107:7443',
  pairingCodeLabel: '配对码（WD-...）',
  pairingCodeSavedHint: ' — 已存于 Orca 密钥库（留空自动复用）',
  pairingCodePlaceholder: 'WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX',
  connectBtn: '连接',
  disconnectBtn: '断开',
  activeTargetTitle: '当前目标服务器 B（只读 — 仅可在服务器 A 切换）',
  notConnected: '（未连接）',
  mappedEndpointsTitle: '本地映射端口',
  activityLogTitle: '活动日志',
  idleLog: '空闲。',
  langToggleLabel: 'EN',
  statusNotifyOnline: (ip, ports) => `在线 | 目标 B: ${ip} | 端口: ${ports}`,
  statusNotifyError: (st, err) => `${st.toUpperCase()} | ${err}`,
  statusNotifyBasic: (st) => `状态: ${st.toUpperCase()}`
}

export function getMessages(locale: ResolvedLocale): Messages {
  return locale === 'zh-CN' ? ZH : EN
}
