# Spec Delta

## Purpose

Defines multi-operator isolation, ephemeral cryptographic pairing, session exclusivity, authentication rate limiting, and idle auto-shutdown so multiple engineers on the same production intranet cannot cross-connect or leave forgotten relays running.

## ADDED Requirements

### Requirement: Ephemeral TLS certificate and composite pairing code
On every launch, `relay-server.exe` SHALL generate a fresh in-memory TLS certificate and random pairing token, never saving them to disk. The pairing code SHALL use format `WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX`, combining an 8-character base32 random token with 16 base32 characters encoding the first 80 bits of the certificate's SHA-256 fingerprint. `tunnel-laptop.exe` SHALL verify the certificate fingerprint before sending the token.

#### Scenario: Valid pairing code verifies fingerprint before authentication
- **WHEN** `tunnel-laptop.exe` connects to `relay-server.exe` with the displayed `WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX` pairing code
- **THEN** it checks the server's TLS certificate SHA-256 prefix against the 80-bit fingerprint in the pairing code and sends the 8-character token only after the fingerprint matches

#### Scenario: Invalid token rejected and source rate-limited after 5 failures
- **WHEN** the same source IP fails token authentication `5` times within `1 minute`
- **THEN** `relay-server.exe` rejects all further control authentication attempts from that source IP for `1 minute` and logs the rate-limit event without revealing the valid token

### Requirement: Mandatory direct-link control_bind validation and NIC separation
`relay-server.exe` SHALL bind its control listener exclusively to a selected local direct-link IPv4 address (`control_bind`) and SHALL forbid `0.0.0.0`. If `control_bind` is unset, absent from local NICs, or belongs to the same NIC that the OS uses to route to `target_ip`, `relay-server.exe` SHALL reject it, prompt the operator to select the laptop-facing NIC, and refuse to start if none is valid.

#### Scenario: Control listener rejects 0.0.0.0 or missing NIC address
- **WHEN** `config.yaml` specifies `control_bind` as `0.0.0.0:7443` or an IPv4 address not present on any local interface
- **THEN** `relay-server.exe` refuses to bind it, prompts the operator to select an existing direct-link IPv4 interface, and exits with an error if no valid interface is selected

#### Scenario: Control bind on same NIC as route to target_ip is rejected
- **WHEN** the operator selects a `control_bind` IPv4 whose NIC is the same interface the OS routes through to reach `target_ip`
- **THEN** `relay-server.exe` rejects the selection and prompts the operator to choose the direct-link NIC connected to the laptop instead

### Requirement: Single-operator exclusive binding with in-memory resume credential
A running `relay-server.exe` SHALL allow at most one bound laptop session at a time, rejecting any second laptop with `"already bound"` without disturbing the active session. On initial auth, it SHALL issue a 32-byte in-memory resume credential for fast same-laptop takeover before timeout. Heartbeat-timeout release SHALL invalidate the old resume credential; neither expired credentials nor `"already bound"` rejections SHALL count toward auth failure rate limits.

#### Scenario: Second laptop is rejected with already bound
- **WHEN** Laptop 1 holds an active session on `relay-server.exe` and Laptop 2 authenticates with the pairing token but without Laptop 1's resume credential
- **THEN** `relay-server.exe` rejects Laptop 2 with `"already bound"`, keeps Laptop 1's session intact, and does not increment the auth failure rate-limit counter

#### Scenario: Disconnected laptop reclaims session before timeout with resume credential
- **WHEN** Laptop 1 disconnects abnormally and reconnects within `10s` presenting both the valid pairing token and its 32-byte in-memory resume credential
- **THEN** `relay-server.exe` immediately replaces the stale control session with Laptop 1's new connection

#### Scenario: Timeout-released session invalidates old credential and allows clean rebind
- **WHEN** Laptop 1 stays disconnected past the `10s` heartbeat timeout and later reconnects with the valid token and its now-expired resume credential while no other laptop is bound
- **THEN** `relay-server.exe` ignores the expired credential without counting an auth failure, binds Laptop 1 as a new session, and issues a new 32-byte resume credential

#### Scenario: Explicit disconnect releases exclusive lock immediately
- **WHEN** Laptop 1 explicitly disconnects from `relay-server.exe`
- **THEN** `relay-server.exe` immediately releases the exclusive binding and invalidates the old resume credential so a subsequent authenticated laptop can bind

### Requirement: Self-declared operator name propagated from laptop
The laptop client SHALL let the operator enter an `operator` name once and persist it (Orca plugin settings for the plugin, `config.yaml` for standalone `tunnel-laptop.exe`) and send it to Server A in `AuthRequest`. If omitted, `relay-server.exe` SHALL display `unknown` without blocking connection and SHALL use the value in logs, window title, and discovery responses. This value is self-declared and SHALL NOT be treated as an authentication identity.

#### Scenario: Laptop sends saved operator name during handshake
- **WHEN** the operator configures `operator` as `zhangsan` on the laptop and connects to `relay-server.exe`
- **THEN** `AuthRequest` transmits `zhangsan`, and `relay-server.exe` displays `zhangsan` in its logs, console window title, and discovery responses

#### Scenario: Omitted operator name defaults to unknown without blocking
- **WHEN** the operator leaves the `operator` field blank on the laptop and connects with a valid pairing code
- **THEN** `relay-server.exe` accepts the connection normally and displays `unknown` in logs, window title, and discovery responses

### Requirement: Data-activity idle auto-shutdown and visible window status
`relay-server.exe` SHALL display the operator identifier and connection state in its console window title and SHALL automatically shut down after `idle_timeout` (default `2h`, configurable) with no open entry or forward data streams. The idle timer SHALL start at launch or when the last data stream closes; control sessions, heartbeats, and discovery probes SHALL NOT reset it.

#### Scenario: Idle control session without data streams triggers auto-shutdown
- **WHEN** `idle_timeout` is `2h` and a laptop stays connected with heartbeats running but zero entry or forward data streams are open for `2h`
- **THEN** `relay-server.exe` logs the idle shutdown reason, closes all listeners, and exits cleanly
