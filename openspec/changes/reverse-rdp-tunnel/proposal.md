# Proposal

## Why

Using SSH from the command line has a learning curve for Windows users who already rely on native Remote Desktop (`mstsc`) on Windows 11. Adding **opt-in reverse RDP (`Target Host → Laptop`)** over the existing TLS 1.3 + Yamux tunnel lets users operate the laptop's full desktop directly from the target host with zero software installed or settings changed on the target host.

Forward RDP (`Laptop → Target Host`) is intentionally excluded: target hosts are single-session Windows 11 workstations where forward RDP would lock or kick the onsite operator's local screen and would require changing target host settings, violating the zero-deployment principle.

## What Changes

- **Opt-in Reverse RDP (`Target Host → Laptop`), disabled by default on both sides**:
  - **Relay Server (Server A)**: Adds `rdp_entry_port` in `config.yaml`, defaulting to `0` (disabled) when omitted. Operators can enable it either in `config.yaml` (e.g. `33890`) or dynamically at runtime via console commands `rdp on` / `rdp off` (which start/stop the listener, persist `rdp_entry_port` to `config.yaml`, and print `mstsc` and firewall commands). `status` displays the RDP entry state. When enabled, the listener binds strictly to the intranet NIC IPv4 routing to `target_ip` (never `0.0.0.0`, never `control_bind`) and shares source-IP filtering, quota, bandwidth limiting, idle auto-shutdown, and on-demand NIC rebinding with port `2200`.
  - **Laptop (`tunnel-laptop.exe` & Orca Plugin)**: Adds `allow_reverse_rdp` (default `false`), exposed in the Orca panel as a live toggle ("Allow Reverse RDP (mstsc)" / "允许目标机远程桌面到本机") that takes effect immediately at runtime without reconnecting (including while online) via a new `stdio-rpc` command `set_allow_reverse_rdp`. Turning it off immediately rejects new `3389` reverse streams and closes active `3389` reverse streams without affecting SSH/forward streams. Turning it on performs a read-only probe of `127.0.0.1:<local_rdp_port>` and warns in the panel if Remote Desktop is not listening ("本机未开启远程桌面（需要 Win11 专业版）").
- **Capability Negotiation & Visible Failure Diagnostics**:
  - `AuthRequest` adds `capabilities` (advertising `"reverse_rdp"`) and `reverse_rdp_enabled`; runtime toggle changes notify Server A via a control message (`reverse_rdp_state`).
  - At the RDP entry listener, Server A distinguishes and logs two distinct rejection reasons without opening a stream: (1) laptop version too old (`"reverse_rdp"` capability absent, preventing legacy laptops from misrouting `3389` to `22`), and (2) laptop has reverse RDP disabled (`reverse_rdp_enabled == false`).
- **Console, Firewall Helper & Audit, and Documentation**:
  - When `rdp_entry_port > 0`, `relay-server.exe` prints `mstsc /v:<entry_bind_ip>:<port>` and includes `SSH-Tunnel-RDP-<port>` (scoped to `-LocalAddress` and `-RemoteAddress`) in the firewall helper, `firewall` audit, and `target <ipv4>` output; when disabled, all RDP rules/output are omitted.
  - Updates `README.md` and `README.zh-CN.md` with reverse RDP setup, prerequisites (Windows 11 Pro/Enterprise + Remote Desktop enabled), Windows account password requirement (Microsoft account password required; PIN / Windows Hello not supported over RDP), lock-screen and first-connect certificate notes, and laptop firewall hardening (disabling `OpenSSH-Server-In-TCP` and `Remote Desktop` inbound rules because `127.0.0.1` loopback is not blocked by Windows Firewall).
- **Explicitly Unchanged**:
  - `allowed_target_ports` default remains `[22, 3306]` (no forward RDP `3389`).
  - No `127.0.0.1:13389` forward mapping and no forward RDP row in the Orca panel.

## Capabilities

### New Capabilities
- `rdp-tunneling`: Opt-in reverse encrypted RDP (`mstsc`) forwarding (`Target Host → Relay Server → Laptop 127.0.0.1:3389`), disabled by default on both sides, with live runtime toggles (`rdp on/off` on Server A, `allowReverseRdp` on Laptop), capability & state diagnostics, scoped NIC/source-IP/firewall controls, and laptop exposure guidance.

### Modified Capabilities
- None (no main specs exist under `openspec/specs/` yet).

## Impact

- **Go packages**: `internal/protocol` (`AuthRequest.Capabilities`, `AuthRequest.ReverseRDPEnabled`, `CapReverseRDP`, `CtrlTypeReverseRDPState`), `internal/config` (`RelayConfig.RDPEntryPort` default `0`, `LaptopConfig.AllowReverseRDP` default `false`, `LaptopConfig.LocalRDPPort` default `3389`), `internal/tunnel` (`RelayServer` dynamic RDP listener `EnableRDPEntry`/`DisableRDPEntry` + capability/state check + rebind; `LaptopClient` live `SetAllowReverseRDP` + active RDP stream tracking + strict reverse port allowlist), `cmd/relay-server/main.go`, `cmd/tunnel-laptop/main.go`.
- **Orca plugin**: `orca-plugin/orca-plugin.json` (`allowReverseRdp` setting), `orca-plugin/src/shared/types.ts`, `orca-plugin/src/shared/i18n.ts`, `orca-plugin/src/worker/index.ts`, `orca-plugin/src/worker/engine.ts`, `orca-plugin/src/panel/main.tsx`, `orca-plugin/tests/worker.test.mjs`.
- **Docs**: `README.md` and `README.zh-CN.md`.
- **Compatibility**: Fully backward-compatible. Both sides keep reverse RDP disabled by default, and older laptops are safely prevented from misrouting RDP traffic to SSH.
