import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import type { Disposable, OrcaWorkerApi } from 'orca/worker'
import { getMessages, normalizeLanguageSetting, resolveLocale } from '../shared/i18n.ts'
import type { ConnectInput, RPCEvent, SetLanguageInput, TunnelSnapshot } from '../shared/types.ts'
import { TunnelEngineManager, type TunnelEngine } from './engine.ts'

const SECRET_PAIRING_CODE = 'pairing-code'
const DEFAULT_FORWARDS = [
  { local_port: 2222, target_port: 22 },
  { local_port: 13306, target_port: 3306 }
]

export interface WorkerControllerOptions {
  exePath?: string
  shutdownTimeoutMs?: number
  engineFactory?: (onEvent: (ev: RPCEvent) => void) => TunnelEngine
}

export function createWorkerController(api: OrcaWorkerApi, opts: WorkerControllerOptions = {}) {
  const snapshot: TunnelSnapshot = {
    status: 'offline',
    targetIp: '',
    relayAddress: '',
    operator: '',
    language: 'auto',
    hasSavedPairingCode: false,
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
      if (ev.target_ip !== undefined) snapshot.targetIp = ev.target_ip
      if (ev.forwards && ev.forwards.length > 0) snapshot.forwards = ev.forwards

      if (!keepPriorError) {
        snapshot.errorCode = ev.code ?? ''
        snapshot.errorMessage = ev.error ?? ''
      }

      if (ev.code === 'fingerprint_mismatch') {
        snapshot.status = 'offline'
        pushLog(m.fingerprintMismatchError)
        void api.host.call('notifications.show', {
          title: m.rePairingTitle,
          body: m.rePairingBody
        })
      } else if (ev.code === 'already_bound') {
        snapshot.status = 'offline'
        pushLog(m.alreadyBoundBody)
        void api.host.call('notifications.show', {
          title: m.alreadyBoundTitle,
          body: m.alreadyBoundBody
        })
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

  let configuredEnginePath = ''
  let engine: TunnelEngine | null = null

  function getOrCreateEngine(): TunnelEngine {
    if (engine) return engine
    engine = opts.engineFactory
      ? opts.engineFactory(handleEngineEvent)
      : new TunnelEngineManager(resolveEnginePath(configuredEnginePath), handleEngineEvent, opts.shutdownTimeoutMs ?? 3000)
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
    void syncStatusBar()
  }

  const initPromise = loadInitialSettings()

  const disposables: Disposable[] = [
    api.panels.handle('tunnel.getState', async () => {
      await initPromise
      return { ...snapshot }
    }),

    api.panels.handle('tunnel.setLanguage', async (input: SetLanguageInput) => {
      await initPromise
      const lang = normalizeLanguageSetting(input?.language)
      await api.settings.set('language', lang)
      snapshot.language = lang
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
      if (engine) {
        await engine.stop()
        engine = null
      }
      snapshot.status = 'offline'
      snapshot.targetIp = ''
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
      if (engine) {
        await engine.stop()
        engine = null
      }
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
