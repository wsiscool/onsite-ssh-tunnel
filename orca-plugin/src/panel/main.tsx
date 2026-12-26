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
  engineVersion: '',
  requiredEngineVersion: '0.1.7',
  engineOutdated: false,
  enginePath: '',
  engineDir: '',
  allowReverseRdp: false,
  localRdpReady: null,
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
  const [pairingCode, setPairingCode] = useState('')
  const [showCode, setShowCode] = useState(false)
  const [showLogs, setShowLogs] = useState(false)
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
      })
      .catch((err: unknown) => {
        if (!mounted) return
        const msg = err instanceof Error ? err.message : String(err)
        setSnap((prev) => ({ ...prev, status: 'offline', errorMessage: m.workerUnavailableError(msg) }))
      })
    const sub = orca.plugin.on('tunnel.snapshot', (payload) => {
      const next = payload as TunnelSnapshot
      setSnap(next)
      if (next.errorCode === 'fingerprint_mismatch' || next.errorCode === 'invalid_token') {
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
        ? { relayAddress, pairingCode: trimmedCode, operator: snap.operator }
        : { relayAddress, operator: snap.operator }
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

  async function onToggleReverseRdp() {
    try {
      const next = await orca.plugin.request('tunnel.setAllowReverseRdp', {
        enabled: !snap.allowReverseRdp
      })
      setSnap(next)
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : String(err)
      setSnap((prev) => ({ ...prev, errorMessage: msg }))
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
  const isReconnecting = snap.status === 'reconnecting'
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
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
              <path d="M12 22v-5" />
              <path d="M9 8V2" />
              <path d="M15 8V2" />
              <path d="M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z" />
            </svg>
          </div>
          <h1>{m.appTitle}</h1>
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
        {(!snap.engineReady || snap.engineOutdated) && (
          <section class="card engine-card" role="alert">
            <div class="engine-head">
              <span class="engine-title">
                {snap.engineOutdated ? m.engineOutdatedTitle : m.engineMissingTitle}
              </span>
            </div>
            <p class="engine-desc">
              {snap.engineOutdated
                ? m.engineOutdatedBody(
                    snap.engineVersion || m.engineLegacyVersion,
                    snap.requiredEngineVersion
                  )
                : m.engineMissingBody}
            </p>
            {snap.engineDir && <code class="engine-path">{snap.engineDir}</code>}
            <div class="engine-actions">
              <button class="btn-sm btn-sm-primary" type="button" onClick={onOpenDownload}>
                {snap.engineOutdated ? m.engineUpdateBtn : m.engineDownloadBtn}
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
            <span>{m.directSkillWarning}</span>
          </div>
        )}

        {snap.errorMessage && !isReconnecting && (
          <div class="alert alert-danger" role="alert">
            <span>
              {snap.errorCode === 'fingerprint_mismatch' ? m.fingerprintMismatchError : snap.errorMessage}
            </span>
          </div>
        )}

        {isOnline ? (
          <section class="card target-card">
            <div class="card-head">
              <span class="section-title">{m.activeTargetTitle}</span>
              <span class="section-hint">{m.activeTargetHint}</span>
            </div>
            <div class={`target-display ${snap.targetIp ? 'target-active' : 'target-empty'}`}>
              <span class="status-dot status-dot-online" />
              <span class="target-ip">{snap.targetIp || m.notConnected}</span>
            </div>

            <div class="endpoint-list">
              {snap.forwards.map((f) => (
                <div class="endpoint-row" key={f.local_port}>
                  <div class="endpoint-main">
                    <span class="endpoint-tag">{m.targetPortLabel(f.target_port)}</span>
                    <code class="endpoint-addr">127.0.0.1:{f.local_port}</code>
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

            <div class={`rdp-toggle-box ${snap.allowReverseRdp ? 'rdp-toggle-on' : ''}`}>
              <div class="rdp-toggle-row">
                <div class="rdp-toggle-text">
                  <span class="rdp-toggle-label">{m.reverseRdpLabel}</span>
                  <span class="rdp-toggle-hint">{m.reverseRdpAutoResetHint}</span>
                </div>
                <button
                  type="button"
                  role="switch"
                  aria-checked={snap.allowReverseRdp}
                  class={`switch-btn ${snap.allowReverseRdp ? 'switch-on' : ''}`}
                  onClick={onToggleReverseRdp}
                >
                  <span class="switch-knob" />
                </button>
              </div>
              {snap.allowReverseRdp && snap.localRdpReady === false && (
                <div class="rdp-warn">{m.localRdpNotListeningWarn}</div>
              )}
            </div>

            <div class="actions">
              <button class="btn btn-danger" type="button" disabled={busy} onClick={onDisconnect}>
                {m.disconnectBtn}
              </button>
            </div>
          </section>
        ) : isReconnecting ? (
          <section class="card reconnecting-card" role="status">
            <div class="reconnecting-head">
              <span class="spinner" aria-hidden="true" />
              <div class="reconnecting-text">
                <div class="reconnecting-title">{m.reconnectingTitle}</div>
                {snap.relayAddress && <code class="reconnecting-addr">{snap.relayAddress}</code>}
              </div>
            </div>
            <p class="reconnecting-desc">{m.reconnectingSubtitle}</p>
            {snap.errorMessage && <div class="reconnecting-detail">{snap.errorMessage}</div>}
            <div class="actions">
              <button class="btn btn-cancel-reconnect" type="button" disabled={busy} onClick={onDisconnect}>
                {m.cancelReconnectBtn}
              </button>
            </div>
          </section>
        ) : (
          <section class="card">
            <div class="form-group">
              <label class="field-label" for="relay-addr">
                <span>{m.relayAddrLabel}</span>
              </label>
              <input
                id="relay-addr"
                class="input input-mono"
                type="text"
                value={relayAddress}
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
                  inputMode="numeric"
                  maxLength={4}
                  value={pairingCode}
                  placeholder={m.pairingCodePlaceholder}
                  onInput={(e) => setPairingCode((e.target as HTMLInputElement).value)}
                />
                <button
                  class="inline-btn"
                  type="button"
                  onClick={() => setShowCode((v) => !v)}
                >
                  {showCode ? m.hideCode : m.showCode}
                </button>
              </div>
            </div>

            <div class="actions">
              <button
                class="btn btn-primary"
                type="button"
                disabled={busy || !snap.engineReady || snap.engineOutdated}
                onClick={onConnect}
              >
                {busy ? m.connectingBtn : m.connectBtn}
              </button>
            </div>
          </section>
        )}

        <div class="log-toggle-wrap">
          <div class="footer-row">
            <button class="log-toggle-btn" type="button" onClick={() => setShowLogs((v) => !v)}>
              <span>{showLogs ? '▾' : '▸'} {m.activityLogTitle}</span>
              <span class="log-count">{snap.logs.length}</span>
            </button>
            <button
              class="footer-dir-btn"
              type="button"
              title={snap.engineDir || ''}
              onClick={onOpenEngineDir}
            >
              {m.engineFolderFooterBtn}
            </button>
          </div>
          {showLogs && (
            <pre class="logs">{snap.logs.length > 0 ? snap.logs.join('\n') : m.idleLog}</pre>
          )}
        </div>
      </main>
    </div>
  )
}

const root = document.getElementById('root')
if (root) render(<App />, root)
