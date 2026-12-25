# Proposal

## Why

During onsite deployment in enclosed cleanrooms, new production line Windows servers located in signal-dead zones cannot access the internet, while the field engineer's laptop needs internet access for AI-assisted troubleshooting. Because production servers share a bidirectional intranet, relaying bidirectional TCP traffic through a signal-zone server directly wired to the laptop enables zero-deployment access from a single explicitly chosen target server back to the laptop's SSH and from the laptop back to that target server's native SFTP (`22`) and MySQL (`3306`) services—with strict Server A target authority, cryptographic pairing, a shareable Orca plugin for field engineers, a private Ed25519-authenticated inventory tool for the administrator, and a dedicated tunnel-only troubleshooting skill.

## What Changes

- Build a three-deliverable architecture plus a dedicated tunnel troubleshooting skill from one repository, prioritizing Go runtime performance, security boundaries, and long-running stability:
  1. **`relay-server.exe`** (Go single-file Windows console executable for Server A):
     - Mandatory startup confirmation of `control_bind` (direct-link IPv4 only, forbidding `0.0.0.0` and rejecting any NIC that routes to `target_ip`) and `target_ip` (validated remote IPv4, never loopback, Server A's own IP, or routed via `control_bind`'s NIC, confirmable via Enter from previous value but never skipped).
     - Copy-ready Windows Firewall add/remove PowerShell commands printed on startup (and updated on `target <ip>`) with fixed rule names and administrator-privilege notice, without auto-modifying the firewall.
     - Strict source-IP filtering on entry port `2200` (accepting only connections from `target_ip`, allowing multiple concurrent SSH sessions from that Server B, logging rejected source IPs) and Server A-controlled forward routing (`target_port` only, restricted to `allowed_target_ports` defaulting to `22` and `3306`).
     - Runtime target switching exclusively via Server A console `target <ip>` (re-checking NIC separation) with clean cutover (pause new streams, close old streams, activate new target, emit `TargetChanged{target_ip}` without re-pairing).
     - Ephemeral per-launch TLS certificate and random pairing token combined into composite pairing code `WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX` (8 base32 token chars + 16 base32 chars for top 80 bits of cert SHA-256), never persisted on disk; single-operator exclusive binding with 32-byte in-memory resume credential (invalidated on heartbeat timeout, with automatic token reconnect if unoccupied); per-source auth rate limiting (5 failures/min -> 1 min block, excluding expired credentials and `"already bound"`); `5s`/`10s` heartbeat; `32` total data streams with `4` reserved for reverse SSH (`28` max forward); `20 MB/s` chunked data cap (exempting control/heartbeat); TCP keepalive; `2h` data-activity idle auto-shutdown.
     - Opt-out read-only discovery responder authenticated with an Ed25519 `admin_public_key` (injectable via `build.ps1 -AdminPublicKey`, overridable via `config.yaml`, auto-disabled when unset, with startup status banner), ±5-minute timestamp window, nonce deduplication, and response rate limiting.
  2. **Orca Plugin (`onsite-ssh-tunnel`)** (shareable with field colleagues, bundling Go engine `tunnel-laptop.exe`):
     - Orca `trusted-worker` + Preact panel + status bar UI supervising `bin/tunnel-laptop.exe --stdio-rpc` (`connect`, `disconnect`, `status`, `shutdown`), persisting self-declared `operator` name in plugin settings and pairing codes via `secrets:own`, displaying `target_ip` as read-only, showing a connected-state warning against using direct-link troubleshooting skills, periodically refreshing `%USERPROFILE%\.ssh-tunnel\current-target.json` every `5s` (`15s` expiry, deleted on clean exit/stdin EOF), and strictly excluding `relay-manager.exe` and `wd-onsite-tunnel`.
  3. **`relay-manager.exe`** (Go single-file Windows executable, private to the administrator and excluded from `dist/share/`):
     - Provides `keygen` to create Ed25519 key pairs and reads the private key exclusively via `--key-file` (never compiled into binaries or committed to Git) to perform authenticated LAN broadcast or rate-limited `--targets`/`--cidr` read-only scans.
  4. **Dedicated Administrator Tunnel Skill (`skills/wd-onsite-tunnel/`, local/internal-only, excluded from Git via `/skills/`)**:
     - Private administrator-only tunnel troubleshooting skill (excluded from Git, `dist/share/`, and the Orca plugin, leaving `wd-onsite-readonly` untouched), gated strictly on valid non-expired `online` `current-target.json` (never falling back to direct-link IPs), re-checking `target_ip` and same-connection `SELECT @@hostname` before every action (continuing SFTP-only log reads when MySQL is unreachable), using `HostKeyAlias=<target_ip>` with isolated `%USERPROFILE%\.ssh-tunnel\known_hosts`, tagging conclusions `[隧道排查 | <target_ip> | <hostname>]` (or `主机名未知`), enforcing read-only SQL, and requiring single-use explicit confirmation with pre-transfer state re-check for SFTP uploads.
- Add scoped `.gitignore` rules protecting `/demo/`, `/skills/`, `/dist/`, root/cmd `config.yaml`, `current-target.json`, admin private keys, and plugin dev-only folders while tracking `orca-plugin/.orca/types/`, `orca-plugin/dist/`, `orca-plugin/panel/`, `orca-plugin/bin/`, and `openspec/config.yaml`.

## Capabilities

### New Capabilities

- `tunnel-relay`: High-performance Go TLS + `yamux` bidirectional TCP relay (`relay-server.exe` and `tunnel-laptop.exe` engine) with `5s`/`10s` heartbeats, reconnect semantics, Server A-enforced source-IP and port allowlists, reserved SSH concurrency slots, chunked bandwidth cap, TCP keepalive, and `--stdio-rpc` control.
- `target-routing`: Server A startup confirmation and validation of `target_ip`, Server A console-only `target <ip>` clean cutover, read-only target propagation (`AuthResponse` and `TargetChanged`), and periodic `5s`/`15s`-expiring `%USERPROFILE%\.ssh-tunnel\current-target.json` lifecycle.
- `operator-isolation`: Ephemeral TLS + composite `WD-...` pairing code verification, direct-link-only `control_bind`, single-operator exclusive binding with 32-byte in-memory resume credential, per-source auth failure rate limiting, and `2h` data-activity idle auto-shutdown.
- `orca-plugin`: Shareable Orca IDE plugin (`trusted-worker` + status bar + read-only target panel UI) supervising embedded `tunnel-laptop.exe` via `--stdio-rpc`, storing pairing codes in `secrets:own`, and excluding all admin scan code and binaries.
- `relay-discovery`: Private read-only administrator inventory (`relay-manager.exe` with `keygen` and `--key-file`) using Ed25519-signed probes with ±5-minute window, nonce deduplication, response rate limiting, and opt-out/no-key auto-disable on `relay-server.exe`.
- `tunnel-troubleshooting-skill`: Dedicated `wd-onsite-tunnel` skill under `skills/wd-onsite-tunnel/` strictly gated on active `current-target.json`, isolated SFTP `HostKeyAlias` verification, read-only MySQL inspection, tagged reporting, and single-use confirmed SFTP uploads.

### Modified Capabilities

## Impact

- **Go core**: `go.mod`, shared packages (`config`, `protocol`, `tunnel`, `routing`, `discovery`, `winconsole`), and three Windows binaries (`cmd/relay-server`, `cmd/tunnel-laptop`, `cmd/relay-manager`).
- **Orca plugin**: TypeScript/Preact plugin package (`orca-plugin/`) following Orca manifest v2 (`trusted-worker`) that bundles `tunnel-laptop.exe` in `bin/` and excludes `relay-manager.exe` and private keys.
- **Skill**: Credential-free administrator-only `skills/wd-onsite-tunnel/` skill files kept locally/internally (excluded from Git via `/skills/`, `dist/share/`, and Orca plugin); existing `wd-onsite-readonly` remains untouched.
- **Build & distribution**: Unpacked, unobfuscated Go binaries (`scripts/build.ps1`) producing separated `dist/share/` (`relay-server.exe` + Orca plugin) and `dist/admin/` (`relay-manager.exe`).
- **Repository hygiene**: Scoped `.gitignore` excluding `demo/`, `dist/`, runtime configs, state files, and admin private keys while keeping `openspec/config.yaml` tracked.
