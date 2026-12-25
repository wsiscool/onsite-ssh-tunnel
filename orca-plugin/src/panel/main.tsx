import { render } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import { getMessages, resolveLocale, type LanguageSetting } from '../shared/i18n.ts'
import type { TunnelSnapshot } from '../shared/types.ts'

const INITIAL: TunnelSnapshot = {
  status: 'offline',
  targetIp: '',
  relayAddress: '',
  operator: '',
  language: 'auto',
  hasSavedPairingCode: false,
  forwards: [
    { local_port: 2222, target_port: 22 },
    { local_port: 13306, target_port: 3306 }
  ],
  errorCode: '',
  errorMessage: '',
  logs: []
}

function App() {
  const [snap, setSnap] = useState<TunnelSnapshot>(INITIAL)
  const [relayAddress, setRelayAddress] = useState('')
  const [operator, setOperator] = useState('')
  const [pairingCode, setPairingCode] = useState('')
  const [busy, setBusy] = useState(false)

  const hostLocale = typeof orca !== 'undefined' && orca.locale ? orca.locale : navigator.language
  const locale = resolveLocale(snap.language, hostLocale)
  const m = getMessages(locale)

  useEffect(() => {
    let mounted = true
    orca.plugin
      .request('tunnel.getState')
      .then((state) => {
        if (!mounted) return
        setSnap(state)
        setRelayAddress(state.relayAddress || '')
        setOperator(state.operator || '')
      })
      .catch((err: unknown) => {
        if (!mounted) return
        const msg = err instanceof Error ? err.message : String(err)
        setSnap((prev) => ({ ...prev, status: 'offline', errorMessage: m.workerUnavailableError(msg) }))
      })
    const sub = orca.plugin.on('tunnel.snapshot', (payload) => {
      const next = payload as TunnelSnapshot
      setSnap(next)
      if (next.errorCode === 'fingerprint_mismatch') {
        setPairingCode('')
      }
    })
    return () => {
      mounted = false
      sub.dispose()
    }
  }, [])

  async function onToggleLanguage() {
    const nextLang: LanguageSetting = locale === 'zh-CN' ? 'en' : 'zh-CN'
    try {
      const next = await orca.plugin.request('tunnel.setLanguage', { language: nextLang })
      setSnap(next)
    } catch {
      setSnap((prev) => ({ ...prev, language: nextLang }))
    }
  }

  async function onConnect() {
    setBusy(true)
    try {
      const trimmedCode = pairingCode.trim()
      const payload = trimmedCode
        ? { relayAddress, pairingCode: trimmedCode, operator }
        : { relayAddress, operator }
      const next = await orca.plugin.request('tunnel.connect', payload)
      setSnap(next)
      setPairingCode('')
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err)
      setSnap((prev) => ({ ...prev, status: 'offline', errorMessage: m.connectRequestFailedError(msg) }))
    } finally {
      setBusy(false)
    }
  }

  async function onDisconnect() {
    setBusy(true)
    try {
      const next = await orca.plugin.request('tunnel.disconnect')
      setSnap(next)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err)
      setSnap((prev) => ({ ...prev, errorMessage: m.disconnectRequestFailedError(msg) }))
    } finally {
      setBusy(false)
    }
  }

  const isOnline = snap.status === 'online'
  const isActive = snap.status === 'online' || snap.status === 'reconnecting'
  const statusLabel =
    snap.status === 'online'
      ? m.statusOnline
      : snap.status === 'reconnecting'
        ? m.statusReconnecting
        : m.statusOffline

  return (
    <div class="container">
      <header class="header">
        <h2>{m.appTitle}</h2>
        <div class="header-right">
          <button class="btn-lang" type="button" onClick={onToggleLanguage}>
            {m.langToggleLabel}
          </button>
          <span class={`badge badge-${snap.status}`}>{statusLabel}</span>
        </div>
      </header>

      {isOnline && (
        <div class="warning-banner" role="alert">
          {m.directSkillWarning}
        </div>
      )}

      {snap.errorMessage && (
        <div class="error-banner" role="alert">
          {snap.errorCode === 'fingerprint_mismatch' ? m.fingerprintMismatchError : snap.errorMessage}
        </div>
      )}

      <section class="card">
        <label class="field">
          <span>{m.operatorLabel}</span>
          <input
            type="text"
            value={operator}
            disabled={isActive}
            placeholder={m.operatorPlaceholder}
            onInput={(e) => setOperator((e.target as HTMLInputElement).value)}
          />
        </label>

        <label class="field">
          <span>{m.relayAddrLabel}</span>
          <input
            type="text"
            value={relayAddress}
            disabled={isActive}
            placeholder={m.relayAddrPlaceholder}
            onInput={(e) => setRelayAddress((e.target as HTMLInputElement).value)}
          />
        </label>

        <label class="field">
          <span>
            {m.pairingCodeLabel}
            {snap.hasSavedPairingCode ? m.pairingCodeSavedHint : ''}
          </span>
          <input
            type="password"
            value={pairingCode}
            disabled={isActive}
            placeholder={m.pairingCodePlaceholder}
            onInput={(e) => setPairingCode((e.target as HTMLInputElement).value)}
          />
        </label>

        <div class="actions">
          {!isActive ? (
            <button class="btn-primary" disabled={busy} onClick={onConnect}>
              {m.connectBtn}
            </button>
          ) : (
            <button class="btn-danger" disabled={busy} onClick={onDisconnect}>
              {m.disconnectBtn}
            </button>
          )}
        </div>
      </section>

      <section class="card">
        <h3>{m.activeTargetTitle}</h3>
        <div class="target-value">{snap.targetIp || m.notConnected}</div>
        <h3>{m.mappedEndpointsTitle}</h3>
        <ul class="ports">
          {snap.forwards.map((f) => (
            <li key={f.local_port}>
              <code>127.0.0.1:{f.local_port}</code> → Server B:<code>{f.target_port}</code>
            </li>
          ))}
        </ul>
      </section>

      <section class="card">
        <h3>{m.activityLogTitle}</h3>
        <pre class="logs">{snap.logs.length > 0 ? snap.logs.join('\n') : m.idleLog}</pre>
      </section>
    </div>
  )
}

const root = document.getElementById('root')
if (root) render(<App />, root)
