# Design

## Context

See `proposal.md` for motivation and field workflow. This project targets Windows 10/11 and Windows Server 2019+ in restricted cleanroom intranets with three binaries/packages and a dedicated tunnel troubleshooting skill:
1. `relay-server.exe` (Go, Server A): double-click intranet relay and sole authority over `target_ip`.
2. `onsite-ssh-tunnel` (Orca IDE plugin, Laptop, shareable with colleagues): TypeScript/Preact UI + `trusted-worker` supervising embedded Go `tunnel-laptop.exe` via `--stdio-rpc`.
3. `relay-manager.exe` (Go, private to the administrator): standalone Ed25519-authenticated read-only inventory scanner excluded from `dist/share/`.
4. `skills/wd-onsite-tunnel/`: credential-free administrator-only tunnel troubleshooting skill kept locally for internal distribution (excluded from Git via `/skills/`, `dist/share/`, and Orca plugin), leaving `wd-onsite-readonly` untouched.

Target servers (Server B) remain strictly zero-deployment, reusing native Windows OpenSSH (`22`) and MySQL 8 (`3306`).

## Goals / Non-Goals

**Goals:**
- Maximize forwarding throughput, stability, and protocol consistency by keeping the entire network data plane in Go (`TLS + hashicorp/yamux`) across `relay-server.exe` and `tunnel-laptop.exe`.
- Enforce strict Server A ownership of `target_ip`, source-IP entry filtering, and `allowed_target_ports` allowlisting so neither Server B nor the laptop can redirect traffic arbitrarily.
- Provide cryptographic pairing (`WD-...` embedding an 80-bit TLS certificate fingerprint prefix) with ephemeral per-launch certificates/tokens and fast same-laptop reconnection via an in-memory resume credential.
- Provide a clean Orca IDE experience (status bar + read-only target panel + `secrets:own`) while keeping `relay-manager.exe` and Ed25519 private keys completely separate.
- Guarantee zero accidental fallback to Server A's direct-link IP by separating `wd-onsite-tunnel` from `wd-onsite-readonly` and gating every step on fresh `current-target.json`.

**Non-Goals:**
- Re-implementing SSH or SFTP servers (both sides reuse native OpenSSH / MySQL).
- Automatic target detection or laptop-side target switching.
- Modifying Windows Firewall rules, Windows services, registry entries, or `sshd_config` automatically.
- Providing IP routing, VPN, or SOCKS5 internet access to plant servers.
- Remote kill/control of relay instances from `relay-manager.exe` (strictly read-only).
- Modifying `wd-onsite-readonly` or committing onsite credentials/private keys to Git.

## Decisions

### 1. Go data plane (`TLS + yamux`) + Orca plugin shell over `--stdio-rpc`
- **Choice**: Both `relay-server.exe` and `tunnel-laptop.exe` are written in Go and communicate over one persistent TLS + `hashicorp/yamux` TCP connection with `5s` heartbeat intervals and a `10s` heartbeat timeout. The Orca plugin (`trusted-worker`) spawns `bin/tunnel-laptop.exe --stdio-rpc` and sends newline-delimited JSON-RPC commands (`connect`, `disconnect`, `status`, `shutdown`), receiving structured JSON state/target events on stdout.
- **Rationale**: Native Go concurrency delivers predictable low memory (~15 MB), zero WebSocket overhead, and a single protocol implementation. On disconnect or Orca unload, the worker sends `shutdown` and waits up to a timeout before force-killing; `tunnel-laptop.exe` also treats stdin EOF as a clean shutdown trigger so it deletes `current-target.json` and exits cleanly if the host crashes.
- **Alternatives considered**:
  - Pure TypeScript/Node.js tunnel client over WebSocket: duplicates multiplexing logic across two languages and introduces Node.js event-loop jitter under heavy SFTP transfers.

### 2. Ephemeral TLS + composite pairing code + in-memory resume credential
- **Choice**: Every launch of `relay-server.exe` generates a fresh in-memory ECDSA P-256 self-signed TLS certificate and an 8-character base32 random token (never written to disk). The displayed pairing code is `WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX` (8 base32 token chars + 16 base32 chars encoding the first 80 bits of the certificate SHA-256). `tunnel-laptop.exe` verifies the 80-bit fingerprint during TLS handshake BEFORE transmitting the token; on mismatch, auto-reconnect halts immediately and prompts for a new pairing code.
- **Session exclusivity & reconnection**: Upon first successful authentication, `relay-server.exe` issues a 32-byte random `resume_credential` held strictly in memory by both peers. A second laptop without that credential is rejected with `"already bound"` without disrupting the active session. When the original laptop reconnects before the `10s` heartbeat timeout, presenting both the valid token and `resume_credential` immediately takes over the old session. Explicit disconnect releases the binding immediately; abnormal drops release it after the `10s` heartbeat timeout and invalidate the old `resume_credential`. After timeout release, the laptop still reconnects automatically using its valid token (without re-entering the pairing code): if Server A is unoccupied, it binds as a new session and receives a fresh `resume_credential`; if another laptop has already bound Server A, it receives `"already bound"` and notifies the user without preempting. Reconnection restores only the control tunnel; existing SSH/SFTP/MySQL TCP connections terminate and must be re-established by clients.
- **Auth rate limiting, `operator`, & `control_bind`**: `relay-server.exe` blocks any source IP for `1 minute` after `5` failed auth attempts within `1 minute`; expired `resume_credential` and `"already bound"` rejections do NOT count as auth failures. `operator` is entered once on the laptop (saved in Orca plugin settings or standalone `config.yaml`) and sent via `AuthRequest`, defaulting to `unknown` without blocking if omitted (self-declared, never used as authentication identity). `control_bind` must be a selected local direct-link IPv4 interface (`0.0.0.0` is forbidden) and MUST NOT be the same NIC that the OS routes through to reach `target_ip`; if missing, absent, or conflicting, Server A re-prompts and refuses to start if none is valid. Standalone `tunnel-laptop.exe` never writes pairing codes to `config.yaml`; the Orca plugin stores them only in `secrets:own`.

### 3. Server A target ownership, stream framing, and production guardrails
- **Target authority**: `relay-server.exe` requires confirming `target_ip` on every startup (defaulting to the last saved value on Enter, never skippable) and validates it as a non-loopback IPv4 not belonging to any of Server A's own interfaces. Runtime changes occur exclusively via `target <ip>` in Server A's console: Server A pauses new stream admission, closes all open reverse and forward streams for the old target, activates the new validated `target_ip`, and emits `TargetChanged{target_ip}` without re-pairing.
- **Control stream (first yamux stream)**:
  - Handshake: `AuthRequest{token, resume_credential, operator, version}` -> `AuthResponse{ok, error, resume_credential, target_ip, relay_hostname, relay_lan_ips, entry_port}`.
  - Events (relay -> laptop): `TargetChanged{target_ip}`.
- **Data streams**:
  - Reverse entry (`Server A:2200`): Accepts connections ONLY where `remote_ip == target_ip` (allowing multiple concurrent SSH sessions from Server B); all other source IPs are closed immediately and logged with their actual source IP. Stream header: `{"dir":"reverse","local_port":22}\n` + raw bidirectional copy.
  - Forward stream (`Laptop 127.0.0.1:2222 / 13306`): Stream header carries ONLY `{"dir":"forward","target_port":22}\n` (never `target_ip`). Server A verifies `target_port` is in `allowed_target_ports` (default `[22, 3306]`), dials `<current_target_ip>:<target_port>`, replies `{"ok":true}\n` (or error), and proxies raw bytes.
- **Resource & idle guardrails on Server A**:
  - Total concurrent data streams default to `32`, reserving `4` slots for reverse B-to-laptop SSH streams (`max_forward_streams = 28`).
  - Total data bandwidth cap defaults to `20 MB/s` (`0` unlimited), applied in small chunks across data streams so bulk SFTP transfers do not stall interactive SSH; control and heartbeat traffic are exempt.
  - TCP keepalive is enabled on all forwarded sockets to reclaim dead connections promptly.
  - `idle_timeout` defaults to `2h` (configurable) and tracks open entry/forward data streams only (starting at launch or when the last data stream closes; control sessions, heartbeats, and discovery do not reset it).

### 4. Periodic `current-target.json` & dedicated `wd-onsite-tunnel` skill
- **State file**: `tunnel-laptop.exe` atomically writes `%USERPROFILE%\.ssh-tunnel\current-target.json` with `schema_version`, `status` (`online`/`reconnecting`/`offline`), `target_ip`, `relay_ip`, `ports`, `pid`, and UTC `updated_at` (zero tokens, passwords, or resume credentials). It refreshes every `5s` and immediately on status/target change; consumers treat `updated_at > 15s` as disconnected. Clean shutdown and stdin EOF delete the file; hard-kill leftovers expire via the `15s` rule.
- **Dedicated administrator skill (`skills/wd-onsite-tunnel/`)**: Intended solely for the administrator (excluded from `dist/share/` and Orca plugin), keeping `wd-onsite-readonly` untouched for direct cable work. `wd-onsite-tunnel` runs only when `current-target.json` exists, is `online`, and is `<= 15s` old (never falling back to direct-link IPs), requires the local `wd-onsite-readonly` guide for account credentials (stopping if missing), and records `target_ip` and (when MySQL is reachable) `hostname` at task start. Before every MySQL business query, it executes `SELECT @@hostname` inside the same MySQL connection; if MySQL is unreachable, it continues SFTP-only log reading using `HostKeyAlias=<target_ip>` and `%USERPROFILE%\.ssh-tunnel\known_hosts`, tagging conclusions `[隧道排查 | <target_ip> | 主机名未知]` and noting DB unavailability. For SFTP uploads, it re-checks `current-target.json` and `target_ip` again after user approval and immediately before transfer. Any `target_ip` or `hostname` change halts execution, discards changed-target data, voids pending upload approvals, and requires explicit user confirmation before recording the new target.

### 5. Private Ed25519-authenticated discovery (`relay-manager.exe`)
- **Choice**: `relay-server.exe` holds only an Ed25519 `admin_public_key` (injectable at build time via `scripts/build.ps1 -AdminPublicKey` using `-ldflags -X`, overridable via `config.yaml`) and disables discovery automatically if no public key is set or `discovery_enabled: false`, printing whether discovery is enabled on startup. Probes on UDP `7444` carry `{magic, version, timestamp, nonce, signature}`; Server A verifies the Ed25519 signature, ±5-minute timestamp window, and nonce uniqueness (bounded replay cache) and applies response rate limiting before replying with sanitized metadata. Invalid probes get zero response; excessive clock skew is logged locally on Server A only. `relay-manager.exe` provides `keygen` and reads the private key exclusively via `--key-file`.
- **Rationale**: Eliminates shared-secret extraction risks from reverse-engineering `relay-server.exe`; private keys never enter binaries, Git, or `dist/share/`.

### 6. Project Layout
```text
D:\coding\ssh-tunneling\
├── .gitignore                          # Scoped rules for /demo/, /dist/, configs, state, private keys
├── go.mod / go.sum
├── cmd/
│   ├── relay-server/main.go            # Server A console executable
│   ├── tunnel-laptop/main.go           # Laptop Go engine (standalone + --stdio-rpc)
│   └── relay-manager/main.go           # Private admin CLI (scan + keygen)
├── internal/
│   ├── config/                         # YAML load/save + mandatory target_ip & control_bind prompts
│   ├── protocol/                       # Ephemeral TLS, WD-... pairing code, framing, stdio JSON-RPC
│   ├── tunnel/                         # yamux, resume credential, auth rate-limit, reserved slots, chunked cap
│   ├── routing/                        # Server A target_ip cutover + laptop current-target.json 5s updater
│   ├── discovery/                      # Ed25519 UDP responder (replay/skew/rate-limit) + manager scanner
│   └── winconsole/                     # Windows console title helper & NIC IPv4 enumeration
├── orca-plugin/                        # Shareable Orca plugin (manifest v2, trusted-worker + Preact UI)
│   ├── orca-plugin.json
│   ├── package.json
│   ├── src/
│   │   ├── worker/                     # Supervises bin/tunnel-laptop.exe --stdio-rpc, uses secrets:own
│   │   └── panel/                      # Connect/disconnect, read-only target display, port status
│   └── bin/                            # Build copies tunnel-laptop.exe here (never relay-manager.exe)
├── skills/
│   └── wd-onsite-tunnel/               # Local-only (gitignored) administrator tunnel skill
└── scripts/
    └── build.ps1                       # Produces dist/share/ and dist/admin/ separately
```

## Risks / Trade-offs

- **[Source IP identifies the machine, not the person]** → Any user logged into Server B (`target_ip`) can reach the laptop's SSH login prompt via `Server A:2200`, though they must still pass the laptop's native Windows OpenSSH authentication (password/key). Mitigation: keep strong laptop SSH credentials/keys and close `relay-server.exe` when finished.
- **[Windows Firewall silently blocking port `7443` or `2200` on Server A]** → Windows Firewall may silently drop inbound connections on `7443` or `2200` without showing an interactive prompt on Windows Server. Mitigation: the program never auto-modifies firewall rules; `relay-server.exe` prints copy-ready administrator PowerShell add/remove commands with fixed rule names populated with actual `control_bind` / `target_ip` (and UDP `7444` only when discovery is enabled), reprinting the `2200` command after `target <ip>`, and `README.md` documents the full procedure.
- **[Clock skew breaking Ed25519 discovery scans]** → Production servers without NTP may drift beyond ±5 minutes, causing `relay-server.exe` to silently drop probes (logging clock skew locally). Mitigation: document this clearly in `README.md`.
- **[AV/EDR false positive on unsigned Go binaries]** → Never pack with UPX or obfuscate; keep build flags clean (`-trimpath` plus `-ldflags -X` only when injecting `admin_public_key`), support optional Authenticode signing in `scripts/build.ps1`, and recommend IT allowlisting.
- **[IDS alert during multi-subnet `--cidr` scan]** → Default `relay-manager.exe` to single-packet same-subnet broadcast; enforce rate limiting (`--rate`) on `--cidr`; provide `--targets` for known server IPs; allow `discovery_enabled: false`.
- **[Orphaned `tunnel-laptop.exe` or stale `current-target.json` on hard kill]** → `--stdio-rpc` monitors stdin EOF for clean shutdown and deletes `current-target.json`; if forcefully killed, the `15s` `updated_at` expiry rule ensures `wd-onsite-tunnel` refuses to operate on stale state.
- **[`demo/` folder contains real onsite credentials]** → Add scoped `/demo/` and private key exclusions to `.gitignore` before committing anything.
