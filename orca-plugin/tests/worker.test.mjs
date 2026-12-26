import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { TunnelEngineManager } from '../src/worker/engine.ts'
import { createWorkerController } from '../src/worker/index.ts'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')

function createMockApi() {
  const secrets = new Map()
  const settings = new Map()
  const panelHandlers = new Map()
  const commandHandlers = new Map()
  const posted = []
  const hostCalls = []

  const api = {
    api: { major: 1, minor: 10 },
    grantedCapabilities: ['secrets:own', 'settings:own', 'notifications:show'],
    log() {},
    secrets: {
      async get(k) { return secrets.get(k) ?? null },
      async set(k, v) { secrets.set(k, v) },
      async delete(k) { secrets.delete(k) }
    },
    settings: {
      async get() { return Object.fromEntries(settings.entries()) },
      async set(k, v) { settings.set(k, v) },
      onDidChange() { return { dispose() {} } }
    },
    storage: {
      async get() { return null },
      async set() {},
      async delete() {},
      async keys() { return [] },
      onDidChange() { return { dispose() {} } }
    },
    panels: {
      handle(name, fn) {
        panelHandlers.set(name, fn)
        return { dispose() { panelHandlers.delete(name) } }
      },
      post(event, payload) {
        posted.push({ event, payload })
      }
    },
    commands: {
      register(id, fn) {
        commandHandlers.set(id, fn)
        return { dispose() { commandHandlers.delete(id) } }
      }
    },
    events: { on() { return { dispose() {} } } },
    hooks: { on() { return { dispose() {} } } },
    host: {
      has() { return true },
      async call(method, params) {
        hostCalls.push({ method, params })
        if (method === 'statusBar.update') return { ok: true }
        if (method === 'notifications.show') return { delivered: true }
        return {}
      }
    }
  }
  return { api, secrets, settings, panelHandlers, commandHandlers, posted, hostCalls }
}

test('manifest excludes admin scan commands, binds status bar to tunnel.status, and has no tunnel.openPanel', async () => {
  const raw = await readFile(path.join(root, 'orca-plugin.json'), 'utf8')
  const manifest = JSON.parse(raw)
  assert.equal(manifest.manifestVersion, 2)
  assert.equal(manifest.execution, 'trusted-worker')
  assert.ok(!manifest.id.toLowerCase().startsWith('orca'), `plugin id ${manifest.id} must not start with "orca"`)
  assert.equal(manifest.id, 'onsite-ssh-tunnel')
  assert.equal(manifest.contributes.statusBarItems[0].command, 'tunnel.status')
  const capKinds = manifest.capabilities.map((c) => c.kind)
  assert.ok(!capKinds.includes('storage:own'), 'unused storage:own capability must not be requested')
  assert.ok(capKinds.includes('secrets:own'))
  assert.ok(capKinds.includes('settings:own'))
  assert.ok(capKinds.includes('notifications:show'))
  const cmdIds = manifest.contributes.commands.map((c) => c.id)
  assert.ok(!cmdIds.includes('tunnel.openPanel'))
  assert.ok(cmdIds.includes('tunnel.status'))
  assert.ok(manifest.contributes.settings.some((s) => s.key === 'enginePath'))
  assert.ok(!raw.includes('relay-manager'))
})

test('i18n supports English and Simplified Chinese including direct-skill warning and no scan controls', async () => {
  const i18nSrc = await readFile(path.join(root, 'src/shared/i18n.ts'), 'utf8')
  assert.ok(i18nSrc.includes('当前网线连接的是中转服务器，请勿使用直连排查技能，否则可能查到中转服务器的数据'))
  assert.ok(i18nSrc.includes('Do NOT use direct-link troubleshooting skills'))
  assert.ok(i18nSrc.includes('中转服务器直连地址'))
  const panelSrc = await readFile(path.join(root, 'src/panel/main.tsx'), 'utf8')
  assert.ok(!panelSrc.includes('relay-manager'))
  assert.ok(!panelSrc.includes('tunnel.setTarget'))
})

test('worker handles connect success, connect failure, fingerprint_mismatch, already_bound, and keeps pairing code secret', async () => {
  const secretCode = '4829'
  const { api, panelHandlers, commandHandlers, hostCalls } = createMockApi()
  let emitEvent = null
  const ctrl = createWorkerController(api, {
    engineFactory: (onEvent) => {
      emitEvent = onEvent
      return {
        connect() {},
        setAllowReverseRdp() {},
        async stop() {}
      }
    }
  })

  // 1. Connect success
  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: secretCode,
    operator: 'alice'
  })
  emitEvent({ type: 'state', status: 'online', target_ip: '10.10.2.88' })
  let snap = ctrl.getSnapshot()
  assert.equal(snap.status, 'online')
  assert.equal(snap.targetIp, '10.10.2.88')
  assert.ok(!JSON.stringify(snap).includes(secretCode), 'pairing code must never appear in snapshot or logs')

  // Status command shows desktop notification
  const statusText = await commandHandlers.get('tunnel.status')()
  assert.ok(statusText.includes('10.10.2.88'))
  assert.ok(hostCalls.some((c) => c.method === 'notifications.show'))

  // 2. Connect failure (response ok:false -> status offline + error shown)
  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: secretCode,
    operator: 'alice'
  })
  emitEvent({ type: 'response', id: '1', ok: false, error: 'listen local 127.0.0.1:2222: address already in use' })
  snap = ctrl.getSnapshot()
  assert.equal(snap.status, 'offline')
  assert.ok(snap.errorMessage.includes('2222'))

  // Force English for deterministic notification title assertion
  await panelHandlers.get('tunnel.setLanguage')({ language: 'en' })

  // 3. fingerprint_mismatch -> offline + notification
  emitEvent({ type: 'state', status: 'offline', code: 'fingerprint_mismatch', error: 'cert mismatch' })
  snap = ctrl.getSnapshot()
  assert.equal(snap.status, 'offline')
  assert.equal(snap.errorCode, 'fingerprint_mismatch')
  assert.ok(hostCalls.some((c) => c.method === 'notifications.show' && c.params.title.includes('Re-pairing')))

  // 4. already_bound -> offline + notification
  emitEvent({ type: 'state', status: 'offline', code: 'already_bound', error: 'already bound' })
  snap = ctrl.getSnapshot()
  assert.equal(snap.status, 'offline')
  assert.equal(snap.errorCode, 'already_bound')
  assert.ok(hostCalls.some((c) => c.method === 'notifications.show' && c.params.title.includes('Already Bound')))

  assert.ok(!JSON.stringify(snap).includes(secretCode), 'pairing code must never leak into logs or snapshot')

  // 5. Chinese locale renders Chinese messages & logs (with underlying error appended)
  await panelHandlers.get('tunnel.setLanguage')({ language: 'zh-CN' })
  let zhSnap = await panelHandlers.get('tunnel.connect')({ relayAddress: '', pairingCode: '', operator: 'alice' })
  assert.ok(zhSnap.errorMessage.includes('直连地址'))

  const { api: apiZh, panelHandlers: zhHandlers } = createMockApi()
  let zhEmit = null
  const zhCtrl = createWorkerController(apiZh, {
    engineFactory: (onEvent) => {
      zhEmit = onEvent
      return { connect() {}, setAllowReverseRdp() {}, async stop() {} }
    }
  })
  await zhHandlers.get('tunnel.setLanguage')({ language: 'zh-CN' })
  zhSnap = await zhHandlers.get('tunnel.connect')({ relayAddress: '192.168.5.107:7443', pairingCode: '', operator: 'alice' })
  assert.ok(zhSnap.errorMessage.includes('配对码'))
  await zhHandlers.get('tunnel.connect')({ relayAddress: '192.168.5.107:7443', pairingCode: secretCode, operator: 'alice' })
  zhEmit({ type: 'state', status: 'online', target_ip: '10.10.2.88' })
  zhEmit({ type: 'target_changed', target_ip: '10.10.2.95' })
  zhEmit({ type: 'response', id: '1', ok: false, error: 'bind: address already in use' })
  await zhHandlers.get('tunnel.disconnect')()
  const zhLogs = zhCtrl.getSnapshot().logs.join('\n')
  assert.ok(zhLogs.includes('正在连接'))
  assert.ok(zhLogs.includes('已连接到中转服务器'))
  assert.ok(zhLogs.includes('已切换目标 -> 10.10.2.95'))
  assert.ok(zhLogs.includes('连接失败：bind: address already in use'))
  assert.ok(zhLogs.includes('已断开连接'))
  await zhCtrl.dispose()

  await ctrl.dispose()
})

test('missing engine exe reports offline with clear error and does not crash worker', async () => {
  const { api, panelHandlers } = createMockApi()
  const ctrl = createWorkerController(api, {
    exePath: path.join(root, 'bin', 'does-not-exist-tunnel-laptop.exe')
  })

  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: '4829',
    operator: 'alice'
  })

  await new Promise((r) => setTimeout(r, 150))
  const snap = ctrl.getSnapshot()
  assert.equal(snap.status, 'offline')
  assert.equal(snap.errorCode, 'engine_spawn_error')
  assert.ok(snap.errorMessage.includes('not found') || snap.errorMessage.includes('Failed to start'))
  const checked = await panelHandlers.get('tunnel.checkEngine')()
  assert.equal(checked.engineReady, false)
  assert.ok(checked.engineDir.endsWith('bin'))
  await ctrl.dispose()
})

test('engine shutdown timeout force-kills unresponsive child process cleanly', async () => {
  const events = []
  // Spawn node itself ignoring stdin to simulate a hung child process.
  const mgr = new TunnelEngineManager(process.execPath, (ev) => events.push(ev), 150)
  // Manually start a child via connect (node ignores --stdio-rpc if we pass -e; instead test real timeout using a small node script via spawn).
  // Use a real unresponsive child by spawning node with a 10s sleep script.
  const { spawn } = await import('node:child_process')
  const hung = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], {
    stdio: ['pipe', 'pipe', 'pipe'],
    windowsHide: true
  })
  mgr.child = hung

  const start = Date.now()
  await mgr.stop()
  const elapsed = Date.now() - start
  assert.ok(elapsed < 1500, `expected force-kill within timeout, took ${elapsed}ms`)
  assert.equal(mgr.isRunning(), false)
})

test('outdated or legacy engine version sets engineOutdated and matching version clears it', async () => {
  const { api, panelHandlers } = createMockApi()
  let probedVersion = ''
  const ctrl = createWorkerController(api, {
    exePath: process.execPath,
    probeEngineVersion: async () => probedVersion
  })

  // Legacy binary (empty version output)
  let snap = await panelHandlers.get('tunnel.getState')()
  assert.equal(snap.engineReady, true)
  assert.equal(snap.engineOutdated, true)
  assert.equal(snap.engineVersion, '')

  // Old version
  probedVersion = '0.1.3'
  snap = await panelHandlers.get('tunnel.checkEngine')()
  assert.equal(snap.engineOutdated, true)
  assert.equal(snap.engineVersion, '0.1.3')

  // Matching version
  probedVersion = snap.requiredEngineVersion
  snap = await panelHandlers.get('tunnel.checkEngine')()
  assert.equal(snap.engineOutdated, false)
  assert.equal(snap.engineVersion, snap.requiredEngineVersion)

  await ctrl.dispose()
})

test('engine process is auto-stopped on connect failure, fatal auth error, and openEngineDir when not online', async () => {
  const { api, panelHandlers } = createMockApi()
  let emitEvent = null
  let stopCount = 0
  let openedDir = ''
  const ctrl = createWorkerController(api, {
    exePath: process.execPath,
    probeEngineVersion: async () => '0.1.7',
    openDirectory: (dir) => { openedDir = dir },
    engineFactory: (onEvent) => {
      emitEvent = onEvent
      return {
        connect() {},
        setAllowReverseRdp() {},
        async stop() { stopCount += 1 }
      }
    }
  })

  // Connect failure (response ok:false) stops idle engine automatically
  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: '4829',
    operator: 'alice'
  })
  emitEvent({ type: 'response', id: '1', ok: false, error: 'pairing code must be 4 digits' })
  await new Promise((r) => setTimeout(r, 20))
  assert.equal(stopCount, 1)

  // Fatal invalid_token state stops engine automatically
  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: '4829',
    operator: 'alice'
  })
  emitEvent({ type: 'state', status: 'offline', code: 'invalid_token', error: 'invalid token' })
  await new Promise((r) => setTimeout(r, 20))
  assert.equal(stopCount, 2)

  // openEngineDir while reconnecting stops engine so user can overwrite exe without Task Manager
  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: '4829',
    operator: 'alice'
  })
  const res1 = await panelHandlers.get('tunnel.openEngineDir')()
  assert.equal(res1.ok, true)
  assert.ok(openedDir.length > 0)
  assert.equal(stopCount, 3)

  // openEngineDir while online does NOT disrupt active tunnel
  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: '4829',
    operator: 'alice'
  })
  emitEvent({ type: 'state', status: 'online', target_ip: '10.10.2.88' })
  await panelHandlers.get('tunnel.openEngineDir')()
  assert.equal(stopCount, 3)

  // relay_shutdown stops engine immediately and transitions to offline
  emitEvent({ type: 'state', status: 'offline', code: 'relay_shutdown', error: 'relay server shut down' })
  await new Promise((r) => setTimeout(r, 20))
  assert.equal(stopCount, 4)
  assert.equal(ctrl.getSnapshot().status, 'offline')
  assert.equal(ctrl.getSnapshot().targetIp, '')

  // reconnect_timeout stops engine immediately and transitions to offline
  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: '4829',
    operator: 'alice'
  })
  emitEvent({ type: 'state', status: 'offline', code: 'reconnect_timeout', error: 'relay server unreachable' })
  await new Promise((r) => setTimeout(r, 20))
  assert.equal(stopCount, 5)
  assert.equal(ctrl.getSnapshot().status, 'offline')

  await ctrl.dispose()
})

test('allowReverseRdp defaults to false, toggles live without reconnecting, probes local 3389, and resets on disconnect', async () => {
  const { api, panelHandlers } = createMockApi()
  let emitEvent = null
  const rdpCommands = []
  let localRdpListening = false
  const ctrl = createWorkerController(api, {
    exePath: process.execPath,
    probeEngineVersion: async () => '0.1.7',
    probeLocalRdp: async () => localRdpListening,
    engineFactory: (onEvent) => {
      emitEvent = onEvent
      return {
        connect() {},
        setAllowReverseRdp(v) { rdpCommands.push(v) },
        async stop() {}
      }
    }
  })

  await panelHandlers.get('tunnel.connect')({
    relayAddress: '192.168.5.107:7443',
    pairingCode: '4829',
    operator: 'alice'
  })
  emitEvent({ type: 'state', status: 'online', target_ip: '10.10.2.88' })
  assert.equal(ctrl.getSnapshot().allowReverseRdp, false)

  // Turn on while local 3389 is NOT listening -> sends live RPC and flags localRdpReady=false
  let snap = await panelHandlers.get('tunnel.setAllowReverseRdp')({ enabled: true })
  assert.equal(snap.allowReverseRdp, true)
  assert.equal(snap.localRdpReady, false)
  assert.deepEqual(rdpCommands, [true])

  // Turn off -> sends live RPC immediately
  snap = await panelHandlers.get('tunnel.setAllowReverseRdp')({ enabled: false })
  assert.equal(snap.allowReverseRdp, false)
  assert.equal(snap.localRdpReady, null)
  assert.deepEqual(rdpCommands, [true, false])

  // Turn on again while local 3389 IS listening, then disconnect -> auto-resets to false
  localRdpListening = true
  snap = await panelHandlers.get('tunnel.setAllowReverseRdp')({ enabled: true })
  assert.equal(snap.localRdpReady, true)
  snap = await panelHandlers.get('tunnel.disconnect')()
  assert.equal(snap.allowReverseRdp, false)
  assert.equal(snap.localRdpReady, null)

  await ctrl.dispose()
})
