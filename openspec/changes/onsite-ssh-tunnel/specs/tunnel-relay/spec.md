# Spec Delta

## Purpose

Defines the high-performance Go bidirectional encrypted TCP tunnel engine (`relay-server.exe` and `tunnel-laptop.exe`) so zero-deployment target servers can reach the laptop's native SSH while the laptop reaches target servers' native SFTP and MySQL services with production-safe resource guardrails.

## ADDED Requirements

### Requirement: Self-contained Go relay and laptop tunnel engine
The system SHALL build standalone Windows Go executables—`relay-server.exe` for Server A and `tunnel-laptop.exe` for the laptop (runnable standalone or managed by the Orca plugin)—with zero external runtimes, no Windows service registration, no system SSH or firewall modifications, and zero software installed on Server B.

#### Scenario: Double-click startup on Server A
- **WHEN** an operator double-clicks `relay-server.exe` on Server A
- **THEN** the console prompts to confirm `control_bind` (if missing or invalid) and `target_ip` (never skipped), then displays the direct-link control address, freshly generated pairing code, and ready-to-run `ssh -p <entry_port> <user>@<lan_ip>` command for Server B

#### Scenario: Clean shutdown on window close or host stop
- **WHEN** the operator closes `relay-server.exe` or `tunnel-laptop.exe` receives `shutdown` or stdin EOF
- **THEN** the process terminates active tunnel streams cleanly, releases all listening sockets, and leaves no background service or registry persistence behind

### Requirement: Configuration persistence and structured host control mode
`relay-server.exe` SHALL load non-secret settings from `config.yaml` while still prompting to confirm `target_ip` on every launch. Standalone `tunnel-laptop.exe` SHALL NOT write pairing codes to `config.yaml`. `tunnel-laptop.exe` SHALL support a `--stdio-rpc` mode accepting `connect`, `disconnect`, `status`, and `shutdown` JSON commands on stdin and emitting structured JSON events on stdout.

#### Scenario: Startup with existing relay-server config still confirms target_ip
- **WHEN** `relay-server.exe` starts and a valid `config.yaml` exists with a previous `target_ip`
- **THEN** it loads saved non-secret settings, presents the previous `target_ip` as the default prompt value, and starts only after the operator confirms or enters a valid `target_ip`

#### Scenario: Orca plugin controls tunnel-laptop via stdio JSON-RPC
- **WHEN** `tunnel-laptop.exe --stdio-rpc` receives `connect`, `status`, `disconnect`, or `shutdown` on stdin
- **THEN** it executes the command and emits structured JSON status and target events on stdout without requiring an interactive console

### Requirement: Encrypted multiplexed control channel with heartbeat and reconnection
`tunnel-laptop.exe` SHALL connect to `relay-server.exe` over TLS + `yamux` with `5s` heartbeat intervals, `10s` timeout, and exponential-backoff reconnection. Reconnection SHALL restore only the tunnel; existing SSH, SFTP, and MySQL connections SHALL close and require client reconnection. After heartbeat-timeout release, `tunnel-laptop.exe` SHALL reconnect with its valid token without re-entering the pairing code.

#### Scenario: Direct Ethernet cable unplugged and reconnected before timeout
- **WHEN** the direct Ethernet link between the laptop and Server A drops and is restored within `10s` while `relay-server.exe` remains running
- **THEN** `tunnel-laptop.exe` reconnects automatically using its valid token and in-memory resume credential, restores forwarding for new connections, and leaves previously open SSH/SFTP/MySQL sessions closed for client reconnection

#### Scenario: Auto-recovery after disconnect longer than 10s when relay is unoccupied
- **WHEN** the direct link stays down longer than `10s` so Server A releases the session and invalidates the old resume credential, and no other laptop has bound Server A
- **THEN** `tunnel-laptop.exe` reconnects automatically using its valid token without prompting for the pairing code, binds as a new session, and receives a fresh 32-byte resume credential

#### Scenario: Reconnect after timeout fails cleanly when slot is already occupied
- **WHEN** the direct link stays down longer than `10s`, another laptop binds `relay-server.exe`, and the original laptop attempts to reconnect
- **THEN** `relay-server.exe` returns `"already bound"` without preempting the new holder, and `tunnel-laptop.exe` notifies the operator clearly without counting the rejection as an auth failure

#### Scenario: Certificate fingerprint mismatch halts automatic reconnection
- **WHEN** `relay-server.exe` restarts with a new ephemeral TLS certificate and `tunnel-laptop.exe` attempts to reconnect using the previous pairing code
- **THEN** fingerprint verification fails before any token is sent, `tunnel-laptop.exe` stops automatic reconnection, and it prompts the operator to enter the new pairing code

### Requirement: Reverse SSH entry restricted to active target_ip
`relay-server.exe` SHALL listen on an intranet entry TCP port (default `2200`), accept connections only whose source IPv4 equals the current `target_ip`, allow multiple concurrent SSH connections from that same Server B, and forward each stream to `127.0.0.1:22` (configurable) on the laptop. Connections from any other source IP SHALL be closed immediately with the actual source IP logged.

#### Scenario: Multiple SSH sessions from active Server B succeed
- **WHEN** `target_ip` is `10.10.2.88` and an engineer opens two concurrent `ssh -p 2200 <laptop_user>@<server_a_lan_ip>` terminals from `10.10.2.88`
- **THEN** `relay-server.exe` forwards both streams transparently to `127.0.0.1:22` on the laptop

#### Scenario: Connection from non-target IP is rejected and logged
- **WHEN** `target_ip` is `10.10.2.88` and a TCP connection arrives at `Server A:2200` from `10.10.2.99`
- **THEN** `relay-server.exe` closes the connection immediately and logs `10.10.2.99` to help diagnose wrong-host attempts or multi-NIC routing on Server B

#### Scenario: Entry connection attempted while laptop is offline
- **WHEN** Server B connects to `Server A:2200` while no laptop session is attached to `relay-server.exe`
- **THEN** `relay-server.exe` immediately closes the connection and logs the rejected attempt

### Requirement: Relay-controlled forward TCP port mapping
`tunnel-laptop.exe` SHALL listen on local loopback ports (default `127.0.0.1:2222 -> 22` and `127.0.0.1:13306 -> 3306`) and open forward streams carrying only `target_port` (never `target_ip`). `relay-server.exe` SHALL resolve the destination exclusively to its current `target_ip` and allow forwarding only to ports listed in `allowed_target_ports` (default `22` and `3306`).

#### Scenario: Laptop SFTP and MySQL clients reach active Server B
- **WHEN** `relay-server.exe` has `target_ip` set to `10.10.2.88` and the laptop connects to `127.0.0.1:2222` or `127.0.0.1:13306`
- **THEN** `tunnel-laptop.exe` requests forwarding for port `22` or `3306`, and `relay-server.exe` dials `10.10.2.88:22` or `10.10.2.88:3306` transparently

#### Scenario: Disallowed target port is rejected by relay-server
- **WHEN** a forward stream requests a `target_port` not listed in `allowed_target_ports` (e.g., `3389` under default settings)
- **THEN** `relay-server.exe` rejects the stream with a disallowed-port error without dialing Server B

### Requirement: Production-safe concurrency reservation, bandwidth cap, and TCP keepalive
`relay-server.exe` SHALL enforce a total concurrent data-stream cap (default `32`), reserving `4` slots for reverse B-to-laptop SSH streams so forward streams are capped at `28`. It SHALL enforce a total data bandwidth cap (default `20 MB/s`, `0` unlimited) in small chunks while exempting control and heartbeat traffic, and SHALL enable TCP keepalive on all forwarded sockets.

#### Scenario: Forward streams cannot starve reserved SSH slots
- **WHEN** `28` forward data streams are already active on `relay-server.exe`
- **THEN** a `29th` forward stream is rejected cleanly, while up to `4` reverse SSH connections from Server B to `Server A:2200` are still accepted

#### Scenario: Large file transfer respects bandwidth cap without blocking interactive SSH
- **WHEN** `max_bandwidth_mb_per_sec` is set to `20` and a large SFTP transfer runs alongside an interactive SSH session
- **THEN** aggregate forwarded throughput stays within `20 MB/s`, chunked throttling prevents stalling the interactive SSH stream, and control heartbeats remain unthrottled

### Requirement: Copy-ready Windows Firewall helper commands without auto-modification
`relay-server.exe` SHALL NOT modify Windows Firewall rules automatically. On startup, it SHALL print copy-ready administrator PowerShell commands to add and remove fixed-name inbound rules populated with actual addresses: TCP `7443` scoped to local `control_bind`, TCP `2200` scoped to remote `target_ip`, and UDP `7444` only when discovery is enabled. After `target <ip>` switches Server B, it SHALL reprint the updated TCP `2200` rule command.

#### Scenario: Startup prints firewall commands matching active listeners
- **WHEN** `relay-server.exe` starts with `control_bind` `192.168.5.107:7443`, `target_ip` `10.10.2.88`, and discovery disabled
- **THEN** the console displays copy-ready add/remove PowerShell commands with fixed rule names and an administrator-privilege notice for TCP `7443` (local `192.168.5.107`) and TCP `2200` (remote `10.10.2.88`), and omits any UDP `7444` command

#### Scenario: Switching target_ip prints updated port 2200 firewall command
- **WHEN** the operator runs `target 10.10.2.95` in `relay-server.exe`
- **THEN** `relay-server.exe` prints the updated PowerShell command to scope the fixed-name TCP `2200` inbound rule to remote address `10.10.2.95` without modifying the firewall itself
