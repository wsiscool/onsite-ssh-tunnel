import { render } from 'preact'
import { useEffect, useState } from 'preact/hooks'
import { getMessages, resolveLocale, type LanguageSetting } from '../shared/i18n.ts'
import type { TunnelSnapshot } from '../shared/types.ts'

const ENGINE_RELEASE_URL = 'https://github.com/wsiscool/onsite-ssh-tunnel/releases/latest'

const INITIAL: TunnelSnapshot = {
  status: 'offline',
  targetIp: '',
  relayAddress: '',
  operator: '',
  language: 'auto',
  hasSavedPairingCode: false,
  engineReady: true,
  enginePath: '',
  engineDir: '',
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
  const [showCode, setShowCode] = useState(false)
  const [busy, setBusy] = useState(false)
  const [copiedPort, setCopiedPort] = useState<number | null>(null)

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

  function onOpenDownload() {
    const host = (orca as unknown as { shell?: { openExternal?: (url: string) => Promise<unknown> } }).shell
    if (host?.openExternal) {
      void host.openExternal(ENGINE_RELEASE_URL)
      return
    }
    window.open(ENGINE_RELEASE_URL, '_blank', 'noopener,noreferrer')
  }

  async function onOpenEngineDir() {
    try {
      const res = await orca.plugin.request('tunnel.openEngineDir')
      if (!res.ok && res.error) {
        setSnap((prev) => ({ ...prev, errorMessage: res.error ?? '' }))
      }
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err)
      setSnap((prev) => ({ ...prev, errorMessage: msg }))
    }
  }

  async function onRecheckEngine() {
    try {
      const next = await orca.plugin.request('tunnel.checkEngine')
      setSnap(next)
    } catch {
      // ignore
    }
  }

  function onCopyEndpoint(port: number) {
    const text = `127.0.0.1:${port}`
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text)
    }
    setCopiedPort(port)
    setTimeout(() => {
      setCopiedPort((cur) => (cur === port ? null : cur))
    }, 1400)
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
    <div class="app">
      <header class="topbar">
        <div class="brand">
          <div class={`brand-icon brand-icon-${snap.status}`} aria-hidden="true">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <path d="M12 22v-5" />
              <path d="M9 8V2" />
              <path d="M15 8V2" />
              <path d="M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z" />
            </svg>
          </div>
          <div class="brand-text">
            <h1>{m.appTitle}</h1>
            <span class="brand-sub">{m.appSubtitle}</span>
          </div>
        </div>
        <div class="topbar-actions">
          <button class="lang-btn" type="button" onClick={onToggleLanguage}>
            {m.langToggleLabel}
          </button>
          <span class={`status-pill status-pill-${snap.status}`}>
            <span class={`status-dot status-dot-${snap.status}`} />
            {statusLabel}
          </span>
        </div>
      </header>

      <main class="content">
        {!snap.engineReady && (
          <section class="card engine-card" role="alert">
            <div class="engine-head">
              <svg class="alert-icon engine-icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
                <polyline points="7 10 12 15 17 10" />
                <line x1="12" x2="12" y1="15" y2="3" />
              </svg>
              <span class="engine-title">{m.engineMissingTitle}</span>
            </div>
            <p class="engine-desc">{m.engineMissingBody}</p>
            {snap.engineDir && <code class="engine-path">{snap.engineDir}</code>}
            <div class="engine-actions">
              <button class="btn-sm btn-sm-primary" type="button" onClick={onOpenDownload}>
                {m.engineDownloadBtn}
              </button>
              <button class="btn-sm" type="button" onClick={onOpenEngineDir}>
                {m.engineOpenDirBtn}
              </button>
              <button class="btn-sm" type="button" onClick={onRecheckEngine}>
                {m.engineRecheckBtn}
              </button>
            </div>
          </section>
        )}

        {isOnline && (
          <div class="alert alert-warning" role="alert">
            <svg class="alert-icon" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" />
              <path d="M12 9v4" />
              <path d="M12 17h.01" />
            </svg>
            <span>{m.directSkillWarning}</span>
          </div>
        )}

        {snap.errorMessage && (
          <div class="alert alert-danger" role="alert">
            <svg class="alert-icon" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <circle cx="12" cy="12" r="10" />
              <path d="m15 9-6 6" />
              <path d="m9 9 6 6" />
            </svg>
            <span>
              {snap.errorCode === 'fingerprint_mismatch' ? m.fingerprintMismatchError : snap.errorMessage}
            </span>
          </div>
        )}

        <section class="card target-card">
          <div class="card-head">
            <span class="section-title">{m.activeTargetTitle}</span>
            <span class="section-hint">{m.activeTargetHint}</span>
          </div>
          <div class={`target-display ${snap.targetIp ? 'target-active' : 'target-empty'}`}>
            <span class={`status-dot status-dot-${snap.status}`} />
            <span class="target-ip">{snap.targetIp || m.notConnected}</span>
          </div>

          <div class="divider" />

          <div class="card-head">
            <span class="section-title">{m.mappedEndpointsTitle}</span>
          </div>
          <div class="endpoint-list">
            {snap.forwards.map((f) => (
              <div class="endpoint-row" key={f.local_port}>
                <div class="endpoint-main">
                  <span class="endpoint-tag">{m.targetPortLabel(f.target_port)}</span>
                  <code class="endpoint-addr">127.0.0.1:{f.local_port}</code>
                  <span class="endpoint-arrow">→ :{f.target_port}</span>
                </div>
                <button
                  class={`copy-btn ${copiedPort === f.local_port ? 'copy-btn-done' : ''}`}
                  type="button"
                  onClick={() => onCopyEndpoint(f.local_port)}
                >
                  {copiedPort === f.local_port ? m.copiedBtn : m.copyBtn}
                </button>
              </div>
            ))}
          </div>
        </section>

        <section class="card">
          <div class="card-head">
            <span class="section-title">{m.connectionSectionTitle}</span>
            {snap.engineReady && (
              <button class="link-btn" type="button" onClick={onOpenEngineDir}>
                {m.engineReadyBadge} · {m.engineOpenDirBtn}
              </button>
            )}
          </div>

          <div class="form-group">
            <label class="field-label" for="relay-addr">
              <span>{m.relayAddrLabel}</span>
            </label>
            <input
              id="relay-addr"
              class="input input-mono"
              type="text"
              value={relayAddress}
              disabled={isActive}
              placeholder={m.relayAddrPlaceholder}
              onInput={(e) => setRelayAddress((e.target as HTMLInputElement).value)}
            />
          </div>

          <div class="form-group">
            <label class="field-label" for="pairing-code">
              <span>{m.pairingCodeLabel}</span>
              {snap.hasSavedPairingCode && <span class="field-badge">{m.pairingCodeSavedHint}</span>}
            </label>
            <div class="input-with-btn">
              <input
                id="pairing-code"
                class="input input-mono"
                type={showCode ? 'text' : 'password'}
                value={pairingCode}
                disabled={isActive}
                placeholder={m.pairingCodePlaceholder}
                onInput={(e) => setPairingCode((e.target as HTMLInputElement).value)}
              />
              <button
                class="inline-btn"
                type="button"
                disabled={isActive}
                onClick={() => setShowCode((v) => !v)}
              >
                {showCode ? m.hideCode : m.showCode}
              </button>
            </div>
          </div>

          <div class="form-group">
            <label class="field-label" for="operator-name">
              <span>{m.operatorLabel}</span>
              <span class="field-hint">{m.operatorHint}</span>
            </label>
            <input
              id="operator-name"
              class="input"
              type="text"
              value={operator}
              disabled={isActive}
              placeholder={m.operatorPlaceholder}
              onInput={(e) => setOperator((e.target as HTMLInputElement).value)}
            />
          </div>

          <div class="actions">
            {!isActive ? (
              <button class="btn btn-primary" type="button" disabled={busy || !snap.engineReady} onClick={onConnect}>
                {busy ? m.connectingBtn : m.connectBtn}
              </button>
            ) : (
              <button class="btn btn-danger" type="button" disabled={busy} onClick={onDisconnect}>
                {m.disconnectBtn}
              </button>
            )}
          </div>
        </section>

        <section class="card log-card">
          <div class="card-head">
            <span class="section-title">{m.activityLogTitle}</span>
            <span class="log-count">{snap.logs.length}</span>
          </div>
          <pre class="logs">{snap.logs.length > 0 ? snap.logs.join('\n') : m.idleLog}</pre>
        </section>
      </main>
    </div>
  )
}

const root = document.getElementById('root')
if (root) render(<App />, root)
