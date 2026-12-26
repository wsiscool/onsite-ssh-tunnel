import { execFile, spawn } from 'node:child_process'
import fs from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { promisify } from 'node:util'
import type { Disposable, OrcaWorkerApi } from 'orca/worker'
import { getMessages, normalizeLanguageSetting, resolveLocale } from '../shared/i18n.ts'
import type { ConnectInput, RPCEvent, SetLanguageInput, TunnelSnapshot } from '../shared/types.ts'
import { TunnelEngineManager, type TunnelEngine } from './engine.ts'

const execFileAsync = promisify(execFile)

export const REQUIRED_ENGINE_VERSION = '0.1.7'
const SECRET_PAIRING_CODE = 'pairing-code'
const DEFAULT_FORWARDS = [
  { local_port: 2222, target_port: 22 },
  { local_port: 13306, target_port: 3306 }
]

export interface WorkerControllerOptions {
  exePath?: string
  shutdownTimeoutMs?: number
  engineFactory?: (onEvent: (ev: RPCEvent) => void) => TunnelEngine
  probeEngineVersion?: (exePath: string) => Promise<string>
  probeLocalRdp?: (port: number) => Promise<boolean>
  openDirectory?: (dir: string) => void
}

function defaultProbeLocalRdp(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const sock = net.createConnection({ host: '127.0.0.1', port })
    let settled = false
    const finish = (ok: boolean) => {
      if (settled) return
      settled = true
      sock.destroy()
      resolve(ok)
    }
    sock.setTimeout(300)
    sock.once('connect', () => finish(true))
    sock.once('timeout', () => finish(false))
    sock.once('error', () => finish(false))
  })
}

export function createWorkerController(api: OrcaWorkerApi, opts: WorkerControllerOptions = {}) {
  const snapshot: TunnelSnapshot = {
    status: 'offline',
    targetIp: '',
    relayAddress: '',
    operator: '',
    language: 'auto',
    hasSavedPairingCode: false,
    engineReady: false,
    engineVersion: '',
    requiredEngineVersion: REQUIRED_ENGINE_VERSION,
    engineOutdated: false,
    enginePath: '',
    engineDir: '',
    allowReverseRdp: false,
    localRdpReady: null,
    forwards: [...DEFAULT_FORWARDS],
    errorCode: '',
    errorMessage: '',
    logs: []
  }

  function currentMessages() {
    const sysLocale = process.env.LANG || Intl.DateTimeFormat().resolvedOptions().locale
    return getMessages(resolveLocale(snapshot.language, sysLocale))
  }

  function pushLog(msg: string) {
    const line = `[${new Date().toLocaleTimeString()}] ${msg}`
    snapshot.logs = [...snapshot.logs.slice(-49), line]
  }

  async function syncStatusBar() {
    const m = currentMessages()
    let text = m.statusBarOffline
    let tone: 'neutral' | 'success' | 'warning' | 'danger' = 'neutral'
    if (snapshot.status === 'online') {
      text = m.statusBarOnline(snapshot.targetIp)
      tone = 'success'
    } else if (snapshot.status === 'reconnecting') {
      text = m.statusBarReconnecting
      tone = 'warning'
    } else if (snapshot.errorCode || snapshot.errorMessage) {
      tone = 'danger'
    }
    try {
      await api.host.call('statusBar.update', {
        id: 'tunnel-status',
        text,
        tone,
        visible: true
      })
    } catch {
      // ignore if host status bar not mounted
    }
  }

  function broadcastSnapshot() {
    api.panels.post('tunnel.snapshot', { ...snapshot })
    void syncStatusBar()
  }

  function handleEngineEvent(ev: RPCEvent) {
    const m = currentMessages()
    if (ev.type === 'state') {
      const nextStatus = ev.status ?? snapshot.status
      const keepPriorError =
        nextStatus === 'offline' &&
        !ev.error &&
        !ev.code &&
        (snapshot.errorCode !== '' || snapshot.errorMessage !== '')

      snapshot.status = nextStatus
      if (nextStatus === 'offline') {
        snapshot.allowReverseRdp = false
        snapshot.localRdpReady = null
      }
      if (ev.target_ip !== undefined) snapshot.targetIp = ev.target_ip
      if (ev.forwards && ev.forwards.length > 0) snapshot.forwards = ev.forwards

      if (!keepPriorError) {
        snapshot.errorCode = ev.code ?? ''
        snapshot.errorMessage = ev.error ?? ''
      }

      if (ev.code === 'fingerprint_mismatch') {
        snapshot.status = 'offline'
        pushLog(m.fingerprintMismatchError)
        void stopEngine()
        void api.host.call('notifications.show', {
          title: m.rePairingTitle,
          body: m.rePairingBody
        })
      } else if (ev.code === 'already_bound') {
        snapshot.status = 'offline'
        pushLog(m.alreadyBoundBody)
        void stopEngine()
        void api.host.call('notifications.show', {
          title: m.alreadyBoundTitle,
          body: m.alreadyBoundBody
        })
      } else if (ev.code === 'relay_shutdown') {
        snapshot.status = 'offline'
        snapshot.targetIp = ''
        snapshot.errorMessage = m.relayShutdownError
        pushLog(m.relayShutdownError)
        void stopEngine()
      } else if (ev.code === 'reconnect_timeout') {
        snapshot.status = 'offline'
        snapshot.targetIp = ''
        snapshot.errorMessage = m.reconnectTimeoutError
        pushLog(m.reconnectTimeoutError)
        void stopEngine()
      } else if (ev.code === 'invalid_token' || ev.code === 'engine_spawn_error') {
        snapshot.status = 'offline'
        if (ev.error) {
          snapshot.errorMessage = m.connectFailedError(ev.error)
          pushLog(m.connectFailedLog(ev.error))
        }
        void stopEngine()
      } else if (ev.error) {
        snapshot.errorMessage = m.connectFailedError(ev.error)
        pushLog(m.connectFailedLog(ev.error))
      } else if (ev.status === 'online') {
        pushLog(m.connectedLog(snapshot.targetIp))
      }
      broadcastSnapshot()
      return
    }

    if (ev.type === 'target_changed' && ev.target_ip) {
      snapshot.targetIp = ev.target_ip
      pushLog(m.targetSwitchedLog(ev.target_ip))
      broadcastSnapshot()
      return
    }

    if (ev.type === 'response' && ev.ok === false) {
      snapshot.status = 'offline'
      snapshot.errorCode = ev.code ?? 'connect_failed'
      const detail = ev.error || ''
      snapshot.errorMessage = m.connectFailedError(detail)
      pushLog(m.connectFailedLog(detail || 'unknown error'))
      void stopEngine()
      broadcastSnapshot()
      return
    }

    if (ev.type === 'log' && ev.message) {
      pushLog(ev.message)
      broadcastSnapshot()
    }
  }

  const defaultWorkerDir = path.dirname(fileURLToPath(import.meta.url))
  const defaultUserBin = path.join(os.homedir(), '.ssh-tunnel', 'bin', 'tunnel-laptop.exe')
  const bundledBin = path.resolve(defaultWorkerDir, '..', 'bin', 'tunnel-laptop.exe')

  function resolveEnginePath(configuredPath: string): string {
    if (opts.exePath) return opts.exePath
    if (configuredPath.trim()) return configuredPath.trim()
    if (fs.existsSync(defaultUserBin)) return defaultUserBin
    if (fs.existsSync(bundledBin)) return bundledBin
    return defaultUserBin
  }

  async function probeVersion(exePath: string): Promise<string> {
    if (opts.probeEngineVersion) {
      return (await opts.probeEngineVersion(exePath)).trim()
    }
    try {
      const { stdout } = await execFileAsync(exePath, ['--version'], {
        timeout: 2000,
        windowsHide: true
      })
      return (stdout || '').trim().split(/\r?\n/)[0]?.trim() ?? ''
    } catch {
      return ''
    }
  }

  async function refreshEngineStatus() {
    const resolved = resolveEnginePath(configuredEnginePath)
    snapshot.enginePath = resolved
    snapshot.engineDir = path.dirname(resolved)
    if (opts.engineFactory && !opts.probeEngineVersion) {
      snapshot.engineReady = true
      snapshot.engineVersion = REQUIRED_ENGINE_VERSION
      snapshot.engineOutdated = false
      return
    }
    const exists = fs.existsSync(resolved)
    snapshot.engineReady = exists
    if (!exists) {
      snapshot.engineVersion = ''
      snapshot.engineOutdated = false
      return
    }
    const ver = await probeVersion(resolved)
    snapshot.engineVersion = ver
    snapshot.engineOutdated = ver !== REQUIRED_ENGINE_VERSION
  }

  let configuredEnginePath = ''
  let engine: TunnelEngine | null = null

  async function stopEngine() {
    if (engine) {
      const cur = engine
      engine = null
      await cur.stop()
    }
  }

  function getOrCreateEngine(): TunnelEngine {
    if (engine) return engine
    if (!snapshot.enginePath) {
      snapshot.enginePath = resolveEnginePath(configuredEnginePath)
      snapshot.engineDir = path.dirname(snapshot.enginePath)
    }
    engine = opts.engineFactory
      ? opts.engineFactory(handleEngineEvent)
      : new TunnelEngineManager(snapshot.enginePath, handleEngineEvent, opts.shutdownTimeoutMs ?? 3000)
    return engine
  }

  async function loadInitialSettings() {
    const [settings, savedSecret] = await Promise.all([
      api.settings.get(),
      api.secrets.get(SECRET_PAIRING_CODE)
    ])
    const op = typeof settings.operator === 'string' ? settings.operator : ''
    const addr = typeof settings.relayAddress === 'string' ? settings.relayAddress : ''
    const ep = typeof settings.enginePath === 'string' ? settings.enginePath : ''
    snapshot.operator = op.trim()
    snapshot.relayAddress = addr.trim()
    configuredEnginePath = ep.trim()
    snapshot.language = normalizeLanguageSetting(settings.language)
    snapshot.hasSavedPairingCode = Boolean(savedSecret && savedSecret.trim())
    await refreshEngineStatus()
    void syncStatusBar()
  }

  const initPromise = loadInitialSettings()

  const disposables: Disposable[] = [
    api.panels.handle('tunnel.getState', async () => {
      await initPromise
      await refreshEngineStatus()
      return { ...snapshot }
    }),

    api.panels.handle('tunnel.checkEngine', async () => {
      await initPromise
      const settings = await api.settings.get()
      configuredEnginePath = typeof settings.enginePath === 'string' ? settings.enginePath.trim() : ''
      await refreshEngineStatus()
      broadcastSnapshot()
      return { ...snapshot }
    }),

    api.panels.handle('tunnel.openEngineDir', async () => {
      await initPromise
      if (snapshot.status !== 'online') {
        await stopEngine()
      }
      await refreshEngineStatus()
      const targetDir = snapshot.engineDir || path.dirname(defaultUserBin)
      try {
        fs.mkdirSync(targetDir, { recursive: true })
        if (opts.openDirectory) {
          opts.openDirectory(targetDir)
        } else if (process.platform === 'win32') {
          const child = spawn('explorer.exe', [targetDir], { detached: true, stdio: 'ignore' })
          child.unref()
        } else if (process.platform === 'darwin') {
          const child = spawn('open', [targetDir], { detached: true, stdio: 'ignore' })
          child.unref()
        } else {
          const child = spawn('xdg-open', [targetDir], { detached: true, stdio: 'ignore' })
          child.unref()
        }
        return { ok: true, dir: targetDir }
      } catch (err: unknown) {
        return { ok: false, dir: targetDir, error: err instanceof Error ? err.message : String(err) }
      }
    }),

    api.panels.handle('tunnel.setLanguage', async (input: SetLanguageInput) => {
      await initPromise
      const lang = normalizeLanguageSetting(input?.language)
      await api.settings.set('language', lang)
      snapshot.language = lang
      broadcastSnapshot()
      return { ...snapshot }
    }),

    api.panels.handle('tunnel.setAllowReverseRdp', async (input: { enabled: boolean }) => {
      await initPromise
      const m = currentMessages()
      const enabled = Boolean(input?.enabled)
      snapshot.allowReverseRdp = enabled
      if (enabled) {
        const probe = opts.probeLocalRdp ?? defaultProbeLocalRdp
        snapshot.localRdpReady = await probe(3389)
        pushLog(m.reverseRdpEnabledLog)
      } else {
        snapshot.localRdpReady = null
        pushLog(m.reverseRdpDisabledLog)
      }
      if (engine) {
        engine.setAllowReverseRdp(enabled)
      }
      broadcastSnapshot()
      return { ...snapshot }
    }),

    api.panels.handle('tunnel.connect', async (input: ConnectInput) => {
      await initPromise
      const m = currentMessages()
      const relayAddress = (input.relayAddress ?? '').trim()
      const operator = (input.operator ?? '').trim()
      if (!relayAddress) {
        snapshot.status = 'offline'
        snapshot.errorMessage = m.missingRelayAddrError
        broadcastSnapshot()
        return { ...snapshot }
      }

      let pairingCode = (input.pairingCode ?? '').trim()
      if (pairingCode) {
        await api.secrets.set(SECRET_PAIRING_CODE, pairingCode)
        snapshot.hasSavedPairingCode = true
      } else {
        pairingCode = ((await api.secrets.get(SECRET_PAIRING_CODE)) ?? '').trim()
      }
      if (!pairingCode) {
        snapshot.status = 'offline'
        snapshot.errorMessage = m.missingPairingCodeError
        broadcastSnapshot()
        return { ...snapshot }
      }

      await Promise.all([
        api.settings.set('operator', operator),
        api.settings.set('relayAddress', relayAddress)
      ])
      snapshot.operator = operator
      snapshot.relayAddress = relayAddress
      snapshot.allowReverseRdp = false
      snapshot.localRdpReady = null
      snapshot.errorCode = ''
      snapshot.errorMessage = ''
      snapshot.status = 'reconnecting'
      pushLog(m.connectingLog(relayAddress, operator))
      broadcastSnapshot()

      getOrCreateEngine().connect({
        relayAddress: relayAddress.includes(':') ? relayAddress : `${relayAddress}:7443`,
        pairingCode,
        operator
      })
      return { ...snapshot }
    }),

    api.panels.handle('tunnel.disconnect', async () => {
      const m = currentMessages()
      await stopEngine()
      snapshot.status = 'offline'
      snapshot.targetIp = ''
      snapshot.allowReverseRdp = false
      snapshot.localRdpReady = null
      snapshot.errorCode = ''
      snapshot.errorMessage = ''
      pushLog(m.disconnectedLog)
      broadcastSnapshot()
      return { ...snapshot }
    }),

    api.commands.register('tunnel.status', async () => {
      await initPromise
      const m = currentMessages()
      const ports = snapshot.forwards.map((f) => `127.0.0.1:${f.local_port}->${f.target_port}`).join(', ')
      const body =
        snapshot.status === 'online'
          ? m.statusNotifyOnline(snapshot.targetIp, ports)
          : snapshot.errorMessage
            ? m.statusNotifyError(snapshot.status, snapshot.errorMessage)
            : m.statusNotifyBasic(snapshot.status)
      await api.host.call('notifications.show', {
        title: m.appTitle,
        body
      })
      return body
    })
  ]

  return {
    getSnapshot: () => ({ ...snapshot }),
    handleEngineEvent,
    async dispose() {
      for (const d of disposables) d.dispose()
      await stopEngine()
    }
  }
}

let activeController: ReturnType<typeof createWorkerController> | null = null

export default function activate(api: OrcaWorkerApi): void {
  activeController = createWorkerController(api)
}

export async function deactivate(): Promise<void> {
  if (activeController) {
    const ctrl = activeController
    activeController = null
    await ctrl.dispose()
  }
}
