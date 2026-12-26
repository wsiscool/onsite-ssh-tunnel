import type { LanguageSetting } from './i18n.ts'

export type PortForward = {
  local_port: number
  target_port: number
}

export type TunnelStatus = 'offline' | 'reconnecting' | 'online'

export type TunnelSnapshot = {
  status: TunnelStatus
  targetIp: string
  relayAddress: string
  operator: string
  language: LanguageSetting
  hasSavedPairingCode: boolean
  engineReady: boolean
  engineVersion: string
  requiredEngineVersion: string
  engineOutdated: boolean
  enginePath: string
  engineDir: string
  allowReverseRdp: boolean
  localRdpReady: boolean | null
  forwards: PortForward[]
  errorCode: string
  errorMessage: string
  logs: string[]
}

export type ConnectInput = {
  relayAddress: string
  pairingCode?: string
  operator: string
}

export type SetLanguageInput = {
  language: LanguageSetting
}

export type RPCEvent = {
  type: 'response' | 'state' | 'target_changed' | 'error' | 'log'
  id?: string
  ok?: boolean
  status?: TunnelStatus
  target_ip?: string
  relay_ip?: string
  operator?: string
  forwards?: PortForward[]
  code?: string
  error?: string
  message?: string
}

declare module 'orca' {
  interface PluginRequests {
    'tunnel.getState': {
      output: TunnelSnapshot
    }
    'tunnel.connect': {
      input: ConnectInput
      output: TunnelSnapshot
    }
    'tunnel.disconnect': {
      output: TunnelSnapshot
    }
    'tunnel.setLanguage': {
      input: SetLanguageInput
      output: TunnelSnapshot
    }
    'tunnel.setAllowReverseRdp': {
      input: { enabled: boolean }
      output: TunnelSnapshot
    }
    'tunnel.checkEngine': {
      output: TunnelSnapshot
    }
    'tunnel.openEngineDir': {
      output: { ok: boolean; dir: string; error?: string }
    }
  }

  interface PluginPanelEvents {
    'tunnel.snapshot': TunnelSnapshot
  }
}
