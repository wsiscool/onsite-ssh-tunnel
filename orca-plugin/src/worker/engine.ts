import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process'
import readline from 'node:readline'
import type { PortForward, RPCEvent } from '../shared/types.ts'

export interface EngineConnectParams {
  relayAddress: string
  pairingCode: string
  operator: string
  localSshPort?: number
  forwards?: PortForward[]
}

export interface TunnelEngine {
  connect(params: EngineConnectParams): void
  setAllowReverseRdp(enabled: boolean): void
  stop(): Promise<void>
}

export class TunnelEngineManager implements TunnelEngine {
  private readonly exePath: string
  private readonly onEvent: (ev: RPCEvent) => void
  private readonly shutdownTimeoutMs: number
  private child: ChildProcessWithoutNullStreams | null = null
  private reqSeq = 0

  constructor(
    exePath: string,
    onEvent: (ev: RPCEvent) => void,
    shutdownTimeoutMs = 3000
  ) {
    this.exePath = exePath
    this.onEvent = onEvent
    this.shutdownTimeoutMs = shutdownTimeoutMs
  }

  isRunning(): boolean {
    return this.child !== null && !this.child.killed && this.child.exitCode === null
  }

  private reportSpawnError(err: unknown): void {
    const code = (err as { code?: string } | null)?.code ?? ''
    const detail = err instanceof Error ? err.message : String(err)
    let msg = `Failed to start tunnel engine (${this.exePath}): ${detail}`
    if (code === 'ENOENT') {
      msg = `Tunnel engine binary not found at ${this.exePath}. Download tunnel-laptop.exe from https://github.com/wsiscool/onsite-ssh-tunnel/releases and place it there (or configure enginePath in plugin settings).`
    } else if (code === 'EACCES' || code === 'EPERM') {
      msg = `Tunnel engine execution blocked (${code}) at ${this.exePath}`
    }
    this.onEvent({
      type: 'state',
      status: 'offline',
      code: 'engine_spawn_error',
      error: msg
    })
  }

  private ensureSpawned(): ChildProcessWithoutNullStreams | null {
    if (this.isRunning() && this.child) {
      return this.child
    }

    let child: ChildProcessWithoutNullStreams
    try {
      child = spawn(this.exePath, ['--stdio-rpc'], {
        stdio: ['pipe', 'pipe', 'pipe'],
        windowsHide: true
      })
    } catch (err) {
      this.reportSpawnError(err)
      return null
    }
    this.child = child

    child.on('error', (err) => {
      if (this.child === child) {
        this.child = null
      }
      this.reportSpawnError(err)
    })

    child.stdin.on('error', (err) => {
      if (this.child === child) {
        this.child = null
      }
      this.reportSpawnError(err)
    })

    const rl = readline.createInterface({ input: child.stdout })
    rl.on('line', (line) => {
      const trimmed = line.trim()
      if (!trimmed) return
      try {
        const ev = JSON.parse(trimmed) as RPCEvent
        this.onEvent(ev)
      } catch {
        this.onEvent({ type: 'log', message: trimmed })
      }
    })

    child.stderr.on('data', (chunk: Buffer) => {
      const msg = chunk.toString('utf8').trim()
      if (msg) {
        this.onEvent({ type: 'log', message: msg })
      }
    })

    child.on('exit', () => {
      if (this.child === child) {
        this.child = null
      }
      this.onEvent({ type: 'state', status: 'offline' })
    })

    return child
  }

  private sendCommand(payload: Record<string, unknown>): void {
    const child = this.ensureSpawned()
    if (!child) return
    this.reqSeq += 1
    const msg = JSON.stringify({ id: String(this.reqSeq), ...payload }) + '\n'
    try {
      child.stdin.write(msg, 'utf8')
    } catch (err) {
      this.reportSpawnError(err)
    }
  }

  connect(params: EngineConnectParams): void {
    this.sendCommand({
      method: 'connect',
      relay_address: params.relayAddress,
      pairing_code: params.pairingCode,
      operator: params.operator,
      local_ssh_port: params.localSshPort ?? 22,
      local_rdp_port: 3389,
      allow_reverse_rdp: false,
      forwards: params.forwards ?? [
        { local_port: 2222, target_port: 22 },
        { local_port: 13306, target_port: 3306 }
      ]
    })
  }

  setAllowReverseRdp(enabled: boolean): void {
    if (!this.isRunning()) return
    this.sendCommand({
      method: 'set_allow_reverse_rdp',
      allow_reverse_rdp: Boolean(enabled)
    })
  }

  async stop(): Promise<void> {
    const child = this.child
    if (!child) return

    await new Promise<void>((resolve) => {
      let settled = false
      const finish = () => {
        if (!settled) {
          settled = true
          clearTimeout(timer)
          if (this.child === child) {
            this.child = null
          }
          resolve()
        }
      }

      const timer = setTimeout(() => {
        try {
          child.kill()
        } catch {
          // ignore
        }
        finish()
      }, this.shutdownTimeoutMs)

      child.once('exit', finish)
      try {
        this.reqSeq += 1
        child.stdin.write(JSON.stringify({ id: String(this.reqSeq), method: 'shutdown' }) + '\n')
        child.stdin.end()
      } catch {
        try {
          child.kill()
        } catch {
          // ignore
        }
        finish()
      }
    })
  }
}
