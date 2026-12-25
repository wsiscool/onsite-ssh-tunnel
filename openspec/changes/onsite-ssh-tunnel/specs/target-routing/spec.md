# Spec Delta

## Purpose

Defines how Server A owns, validates, switches, and broadcasts the active target server IP (`target_ip`) and how the laptop maintains the local `%USERPROFILE%\.ssh-tunnel\current-target.json` status file for tunnel troubleshooting workflows.

## ADDED Requirements

### Requirement: Mandatory validated target_ip on Server A startup
`relay-server.exe` SHALL require operator confirmation of `target_ip` on every startup, offering the last saved `target_ip` as the default (confirmable with Enter) without allowing the step to be skipped. `target_ip` SHALL be a valid IPv4 address, SHALL NOT be loopback (`127.0.0.0/8`) or any IPv4 assigned to Server A, and SHALL NOT route through the same NIC as `control_bind`.

#### Scenario: Operator confirms previous target_ip with Enter
- **WHEN** `relay-server.exe` starts with a previous `target_ip` of `10.10.2.88` in `config.yaml` and the operator presses Enter at the confirmation prompt
- **THEN** `relay-server.exe` validates `10.10.2.88` (including NIC separation from `control_bind`) and starts with `target_ip` set to `10.10.2.88`

#### Scenario: Invalid, loopback, Server A own IP, or same-NIC target_ip is rejected
- **WHEN** the operator enters `127.0.0.1`, a Server A local IP, a non-IPv4 string, or an IP routed via the `control_bind` NIC
- **THEN** `relay-server.exe` rejects the value with a clear reason and re-prompts until a valid target on a separate NIC is provided

### Requirement: Server A console-only target switching with clean cutover
Changing `target_ip` at runtime SHALL be permitted only via `target <ip>` in `relay-server.exe`'s console and SHALL NOT require restarting or re-pairing. Before switching, `relay-server.exe` SHALL validate the new IP (including checking it does not route via the `control_bind` NIC); if invalid, it SHALL reject the switch and keep the old target. On valid switch, it SHALL stop new streams, close old-target streams, activate the new target, and emit `TargetChanged{target_ip}`.

#### Scenario: Operator switches target_ip on Server A without re-pairing
- **WHEN** the operator runs `target 10.10.2.95` in `relay-server.exe` while streams to `10.10.2.88` are open
- **THEN** `relay-server.exe` validates `10.10.2.95`, pauses new stream admission, closes all open streams to/from `10.10.2.88`, activates `10.10.2.95`, sends `TargetChanged{target_ip: "10.10.2.95"}` to the connected laptop, and resumes forwarding without dropping the pairing session

#### Scenario: Target switch routed via control_bind NIC is rejected
- **WHEN** the operator runs `target 192.168.5.20` and the OS routes `192.168.5.20` through the same NIC as `control_bind`
- **THEN** `relay-server.exe` rejects the switch with a clear NIC-conflict message and keeps the previous `target_ip` active

#### Scenario: Laptop receives initial target_ip in AuthResponse and cannot modify target
- **WHEN** `tunnel-laptop.exe` completes authentication with `relay-server.exe`
- **THEN** `AuthResponse` provides the current `target_ip`, and neither `tunnel-laptop.exe` nor the Orca plugin exposes any command to change `target_ip`

### Requirement: Periodic credential-free current-target.json lifecycle
`tunnel-laptop.exe` SHALL atomically write `%USERPROFILE%\.ssh-tunnel\current-target.json` containing `schema_version`, `status` (`online`, `reconnecting`, or `offline`), `target_ip`, `relay_ip`, port mappings, `pid`, and UTC `updated_at`, with zero tokens, passwords, or resume credentials. It SHALL refresh this file every `5s` and immediately on status or target changes, and delete it on clean shutdown or stdin EOF.

#### Scenario: Active tunnel refreshes current-target.json every 5s and on target change
- **WHEN** `tunnel-laptop.exe` is online and receives `TargetChanged{target_ip: "10.10.2.95"}`
- **THEN** it immediately atomically writes `%USERPROFILE%\.ssh-tunnel\current-target.json` with `status: "online"`, `target_ip: "10.10.2.95"`, current `pid`, and UTC `updated_at`, and continues refreshing `updated_at` every `5s`

#### Scenario: Clean shutdown or stdin EOF deletes current-target.json
- **WHEN** `tunnel-laptop.exe` receives `shutdown`, Ctrl+C, or stdin EOF in `--stdio-rpc` mode
- **THEN** it closes active connections and deletes `%USERPROFILE%\.ssh-tunnel\current-target.json` before exiting

#### Scenario: Stale state file after hard kill expires after 15s
- **WHEN** `tunnel-laptop.exe` is forcefully terminated leaving `current-target.json` on disk
- **THEN** consumers treat the file as disconnected once `updated_at` is older than `15s`
