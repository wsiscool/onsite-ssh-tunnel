# Design

## Context

See `proposal.md` for motivation and scope. Currently:
- `RelayServer` (`internal/tunnel/relay.go`) manages a single intranet reverse entry listener (`entryLn`, default port `2200`) bound strictly to the intranet NIC routing to `target_ip`, and rebinds it on demand during `SwitchTarget` via `ResolveEntryBindIP`.
- `LaptopClient.handleReverseStream` (`internal/tunnel/laptop.go`) reads `StreamHeader`, checks `Dir == "reverse"`, and currently dials `127.0.0.1:<LocalSSHPort>` unconditionally without inspecting `hdr.LocalPort`. Therefore, an older laptop binary would misroute a `local_port: 3389` reverse stream straight to `127.0.0.1:22` unless the Relay Server checks laptop capability first.

## Goals / Non-Goals

**Goals:**
- Support opt-in reverse RDP (`Target Host → Relay Server → Laptop 127.0.0.1:3389`), disabled by default on both Relay Server and Laptop.
- Support live runtime toggling on both sides (`rdp on` / `rdp off` on Relay Server; `allowReverseRdp` live toggle on Laptop/Orca without reconnecting).
- Make failure reasons immediately diagnosable on both sides (legacy laptop vs laptop switch off on Server A; local port `3389` not listening hint on Laptop).
- Keep reverse RDP under the exact same NIC-binding, source-IP, quota, bandwidth, idle-shutdown, target-cutover, and firewall-audit invariants as reverse SSH (`:2200`).

**Non-Goals:**
- **Forward RDP (`Laptop → Target Host`)**: Explicitly excluded. Target hosts are single-session Windows 11 workstations; forward RDP would lock or kick the onsite operator's local session and require changing target host settings, violating the zero-deployment requirement. `allowed_target_ports` default remains `[22, 3306]`, and no `13389` mapping or forward RDP panel row is added.
- UDP transport for RDP (standard TCP `3389` works natively with `mstsc`).
- Automatic modification of Windows Remote Desktop settings or Windows Firewall on either host.

## Decisions

### 1. Double Opt-In by Default & Runtime Toggles on Both Sides
- **Decision**:
  - **Relay Server (A)**: `RelayConfig.RDPEntryPort int` (`rdp_entry_port`) defaults to `0` (disabled). Operators can set `rdp_entry_port: 33890` in `config.yaml` or run `rdp on` / `rdp off` in the console at runtime. `rdp on` starts the listener on `<entryBindIP>:33890` (or the configured non-zero port), persists `rdp_entry_port` to `config.yaml`, and prints `mstsc /v:` and `New-NetFirewallRule` commands. `rdp off` closes the RDP entry listener and active RDP streams, persists `rdp_entry_port: 0`, and prints the `Remove-NetFirewallRule` hint. `status` displays whether RDP entry is enabled, its bind address, and the bound laptop's RDP switch state.
  - **Laptop**: `allow_reverse_rdp` always starts as `false` on every new connection / engine launch and is **not persisted across sessions** (reset to `false` on connect/disconnect). The Orca panel renders a live toggle ("Allow Reverse RDP (mstsc)" / "允许目标机远程桌面到本机") with a subtle note ("Auto-resets to off on disconnect" / "断开后自动关闭"), usable while online, immediately sending `stdio-rpc` command `set_allow_reverse_rdp` (`{ allow_reverse_rdp: bool }`) without reconnecting. On transient auto-reconnect, `AuthRequest.ReverseRDPEnabled` sends the **current runtime** toggle value rather than the initial launch value.
- **Rationale**: Allows operators to enable reverse RDP only for the brief window they need it and turn it off immediately afterward without dropping their active SSH/SFTP/MySQL session.

### 2. Live Cutoff of Active RDP Streams on Laptop
- **Decision**: `LaptopClient` tracks open reverse RDP connections (`activeRDPConns map[io.Closer]struct{}` protected by `mu`) separately from SSH/forward streams. Calling `SetAllowReverseRDP(false)` atomically updates the atomic/mutex-guarded flag, closes every connection in `activeRDPConns`, and sends `ControlMessage{Type: "reverse_rdp_state", Enabled: false}` on the control stream to Server A.
- **Rationale**: Ensures turning the switch off immediately terminates any active `mstsc` session while leaving SSH/SFTP/MySQL untouched.

### 3. Capability Negotiation & Runtime State Sync for Clear Diagnostics
- **Decision**:
  - Extend `protocol.AuthRequest` with:
    - `Capabilities []string `json:"capabilities,omitempty"`` (new laptops include `CapReverseRDP = "reverse_rdp"`)
    - `ReverseRDPEnabled bool `json:"reverse_rdp_enabled,omitempty"``
  - Extend `protocol.ControlMessage` with `CtrlTypeReverseRDPState = "reverse_rdp_state"` and `Enabled *bool `json:"enabled,omitempty"``.
  - On Server A, `handleEntryConn(conn, localPort=3389)` checks the bound session before opening a Yamux stream:
    1. If `!activeCaps[CapReverseRDP]` → close `conn`, log `"entry rejected from %s: laptop version too old, reverse RDP unsupported / 笔记本版本过旧，不支持远程桌面"`.
    2. Else if `!activeReverseRDPEnabled` → close `conn`, log `"entry rejected from %s: laptop has reverse RDP disabled / 笔记本未开启远程桌面开关"`.
- **Rationale**: Prevents legacy laptops from misrouting `3389` to `22` and eliminates silent/mysterious `mstsc` failures by logging the exact reason on Server A. **Authority boundary**: The Laptop's own `allowReverseRDP` switch is always the final enforcement point; Server A's `activeReverseRDPEnabled` is used for early rejection and diagnostic logging only. Even if Server A's state is momentarily stale (e.g., an in-flight toggle), `LaptopClient.handleReverseStream` still strictly rejects `local_port: 3389` whenever the laptop switch is off.

### 4. Read-Only Local RDP Port Probe on Laptop
- **Decision**: When the user enables `allowReverseRdp` in the Orca plugin (and on `getState` when `allowReverseRdp` is true), the worker runs a short read-only TCP connect probe (`net.createConnection` with 300ms timeout) to `127.0.0.1:3389` (immediately destroying the socket on connect). If connection is refused/timed out, `snapshot.localRdpReady = false` and the panel displays a non-blocking amber hint: `"本机未开启远程桌面（需要 Win11 专业版）"` / `"Remote Desktop is not listening on this laptop (requires Windows 11 Pro)"`.
- **Rationale**: Immediately tells Windows Home users or users who forgot to enable Remote Desktop why `mstsc` won't connect, without modifying any OS settings.

### 5. Shared Reverse Entry Listener Management in `RelayServer`
- **Decision**: `RelayServer` manages `entryLn` (`2200 → 22`) and optional `rdpEntryLn` (`rdp_entry_port → 3389`) under `entryMu`, sharing `entryBindIP`, `acceptEntryLoop(ln, localPort)`, `handleEntryConn(conn, localPort)`, `AcquireReverse`, post-acquire `target_ip` re-check, `IdleTracker`, `BandwidthLimiter`, and `rebindEntryIfNeeded(newBindIP)`. `RelayServer` exposes `EnableRDPEntry(port int) error` and `DisableRDPEntry() error` for runtime `rdp on` / `rdp off`. Active reverse RDP connections on Server A are tracked in a small set so `DisableRDPEntry()` closes them cleanly without disturbing SSH/forward streams.

### 6. Laptop Exposure Hardening
- **Decision**: Document in `README.md` and `README.zh-CN.md` that `tunnel-laptop.exe` only dials `127.0.0.1:22` and `127.0.0.1:3389`, and Windows Firewall does not block loopback traffic, so users can disable `OpenSSH-Server-In-TCP` and `Remote Desktop` inbound rules on the laptop to avoid exposing `22`/`3389` on external Wi-Fi. Optionally, `tunnel-laptop.exe` in standalone mode can run a read-only check on startup and print a tip if those inbound rules are enabled.

## Risks / Trade-offs

- **[Windows 11 Home Edition lacks RDP Server]** → Reverse RDP requires Windows 11 Pro/Enterprise with Remote Desktop enabled on the laptop. Mitigation: Read-only `127.0.0.1:3389` probe surfaces a clear warning in the Orca panel when enabled; reverse SSH (`2200`) remains unaffected.
- **[Microsoft account password vs PIN / Windows Hello]** → `mstsc` rejects PIN and Windows Hello and requires the actual Windows/Microsoft account password. Mitigation: Documented prominently in `README.md` and `README.zh-CN.md`.
- **[Laptop local screen locks during reverse RDP]** → Connecting via `mstsc` locks the laptop's physical display (which also prevents passers-by from touching the unattended laptop in the signal zone). Mitigation: Documented in README.
- **[First `mstsc` certificate warning on Target Host]** → Normal self-signed RDP certificate prompt on Target Host. Mitigation: Documented in README.
