# Spec Delta: rdp-tunneling

## Purpose

Provides opt-in reverse encrypted Windows Remote Desktop (`mstsc` / RDP) forwarding from the active Target Host through the Relay Server to the Laptop's loopback `127.0.0.1:3389`, disabled by default on both ends, with live runtime toggles, clear failure diagnostics, strict NIC/source-IP isolation, and laptop firewall exposure guidance.

## ADDED Requirements

### Requirement: Reverse RDP disabled by default and controllable on Relay Server
The Relay Server SHALL default `rdp_entry_port` to `0` (disabled) when omitted. Operators SHALL be able to enable or disable it via `config.yaml` or runtime console commands `rdp on` and `rdp off` (persisting to `config.yaml` and updating `status`). When enabled, the listener SHALL bind strictly to the intranet NIC IPv4 routing to `target_ip` (never `0.0.0.0` or `control_bind`) and SHALL accept only connections from `target_ip`.

#### Scenario: Default configuration disables reverse RDP
- **WHEN** `relay-server.exe` starts with no `rdp_entry_port` configured (or `rdp_entry_port: 0`)
- **THEN** no RDP entry listener is opened, no `mstsc` command is printed, and `SSH-Tunnel-RDP-*` is omitted from the firewall helper and `firewall` audit

#### Scenario: Runtime rdp on and rdp off toggle listener and persist config
- **WHEN** the operator runs `rdp on` in the Relay Server console
- **THEN** the Relay Server binds `<entry_bind_ip>:33890` (or configured port), saves `rdp_entry_port` to `config.yaml`, prints `mstsc /v:<entry_bind_ip>:<port>` and the `SSH-Tunnel-RDP-<port>` firewall rule, and reports RDP enabled in `status`
- **AND** when the operator runs `rdp off`, the Relay Server closes the RDP entry listener and active RDP streams, saves `rdp_entry_port: 0`, and reports RDP disabled in `status`

#### Scenario: Reverse RDP connection from non-target source IP is rejected
- **WHEN** `rdp_entry_port` is enabled and a host whose source IPv4 differs from `target_ip` connects to `rdp_entry_port`
- **THEN** the Relay Server immediately closes the connection and logs the rejected source IPv4

### Requirement: Reverse RDP listener shares resource controls and rebinds on target switch
When `rdp_entry_port` is enabled, reverse RDP streams SHALL share the Relay Server's stream concurrency quota (with post-acquire `target_ip` re-check), bandwidth limiter, TCP keepalive, and idle auto-shutdown tracker with port `2200`. On `target <new_ipv4>`, open reverse RDP streams SHALL be drained and the listener SHALL rebind on demand if the route NIC changes.

#### Scenario: Target switches to another intranet NIC with reverse RDP enabled
- **WHEN** `target <new_ipv4>` resolves to a different intranet NIC IPv4 than the bound RDP entry listener
- **THEN** existing reverse RDP streams are closed, the old RDP entry listener is closed, a new listener is bound on `<new_bind_ip>:<rdp_entry_port>`, and the console prints the updated `mstsc /v:` command and `Set-NetFirewallRule` update for `SSH-Tunnel-RDP-<port>`

#### Scenario: Active reverse RDP stream prevents idle auto-shutdown
- **WHEN** a reverse RDP stream remains open with no SSH or forward streams active
- **THEN** the Relay Server treats the tunnel as active and does not trigger idle auto-shutdown until all data streams close

### Requirement: Laptop live reverse RDP toggle and strict reverse local-port allowlist
The Laptop client SHALL reset `allow_reverse_rdp` to `false` on every new connection (never persisted; panel notes "Auto-resets to off on disconnect" / "断开后自动关闭"). Toggling SHALL apply immediately via `set_allow_reverse_rdp` without reconnecting, closing active `3389` streams when turned off. The Laptop toggle is authoritative: even if Server A's state is stale, Laptop SHALL reject `3389` when off and reject any port other than `22` or enabled `3389`.

#### Scenario: Turning allow_reverse_rdp off at runtime closes active RDP stream
- **WHEN** a reverse RDP session is active and the laptop operator turns `allowReverseRdp` off via the Orca panel or `set_allow_reverse_rdp`
- **THEN** the active `3389` reverse stream is closed immediately, subsequent `3389` reverse streams are rejected, and any active SSH or forward streams remain unaffected

#### Scenario: Reverse stream with disallowed local port is rejected
- **WHEN** the Laptop client receives a reverse stream with `local_port: 445`
- **THEN** the Laptop client refuses to dial any local port and closes the stream immediately

### Requirement: Clear diagnostics for legacy laptops, disabled switch, and missing local RDP service
The Laptop client SHALL advertise `"reverse_rdp"` in `AuthRequest.Capabilities` and send its current runtime `reverse_rdp_enabled` in `AuthRequest` (including on reconnects) and `reverse_rdp_state` control messages. Server A uses `reverse_rdp_enabled` for diagnostics (logging "laptop version too old" vs "laptop has reverse RDP disabled"), while the Laptop toggle remains authoritative. Enabling the toggle SHALL probe `127.0.0.1:<local_rdp_port>` (read-only) and warn if not listening.

#### Scenario: Runtime switch state survives transient disconnect and reconnect
- **WHEN** the laptop operator enables `allow_reverse_rdp` while connected, the link drops briefly, and the laptop automatically reconnects
- **THEN** the reconnect `AuthRequest` sends the current runtime `reverse_rdp_enabled: true` and Server A preserves the enabled state

#### Scenario: Legacy laptop without reverse_rdp capability does not receive RDP stream
- **WHEN** an older laptop connects without `"reverse_rdp"` in `AuthRequest.Capabilities` and `target_ip` connects to `rdp_entry_port`
- **THEN** the Relay Server closes the RDP entry connection without opening a Yamux stream and logs that the laptop version is too old for reverse RDP

#### Scenario: Capable laptop with reverse RDP switch off is diagnosed clearly on Relay Server
- **WHEN** a capable laptop connects with `reverse_rdp_enabled: false` (or disables it at runtime) and `target_ip` connects to `rdp_entry_port`
- **THEN** the Relay Server closes the RDP entry connection without opening a Yamux stream and logs that the laptop has reverse RDP disabled

#### Scenario: Laptop warns when local RDP service is not listening
- **WHEN** the user enables "Allow Reverse RDP" in the Orca panel while nothing listens on `127.0.0.1:3389`
- **THEN** the panel displays a clear hint stating that local Remote Desktop is not enabled (requires Windows 11 Pro)

### Requirement: Firewall helper and audit integration for reverse RDP
When `rdp_entry_port > 0`, the Relay Server SHALL print `mstsc /v:<entry_bind_ip>:<rdp_entry_port>` and SHALL include `SSH-Tunnel-RDP-<port>` (scoped to `-LocalAddress <entry_bind_ip>` and `-RemoteAddress <target_ip>`) in the startup firewall helper, `firewall` audit, `rdp on` output, `target <ipv4>` output, and cleanup commands.

#### Scenario: Firewall audit checks SSH-Tunnel-RDP rule only when enabled
- **WHEN** `rdp_entry_port` is enabled (via `config.yaml` or `rdp on`) and `SSH-Tunnel-RDP-33890` is missing in Windows Firewall
- **THEN** the `firewall` audit warns that `SSH-Tunnel-RDP-33890` is missing and prints the scoped `New-NetFirewallRule` and `Remove-NetFirewallRule` commands including `SSH-Tunnel-RDP-33890`

### Requirement: Documentation for reverse RDP prerequisites, login credentials, and laptop exposure
Both `README.md` and `README.zh-CN.md` SHALL document Windows 11 Pro/Enterprise + Remote Desktop prerequisites, Windows account password login (Microsoft account password required; PIN and Windows Hello unavailable over RDP), laptop screen locking during RDP, expected first-connect certificate prompts, and laptop firewall hardening (disabling `OpenSSH-Server-In-TCP` and `Remote Desktop` inbound rules since `127.0.0.1` loopback is not blocked by Windows Firewall).

#### Scenario: User follows README to harden laptop on external Wi-Fi
- **WHEN** the user disables `OpenSSH-Server-In-TCP` and `Remote Desktop` inbound firewall rules on the laptop as documented in README
- **THEN** external Wi-Fi hosts cannot reach laptop ports `22` or `3389`, while reverse SSH and reverse RDP through `tunnel-laptop.exe` continue working via `127.0.0.1`
