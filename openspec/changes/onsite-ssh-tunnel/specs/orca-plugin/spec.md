# Spec Delta

## Purpose

Defines the shareable Orca IDE plugin (`onsite-ssh-tunnel`) that embeds and supervises the Go `tunnel-laptop.exe` engine so field engineers can control the laptop tunnel from Orca's status bar and panel UI without exposing private administrator scanning capabilities.

## ADDED Requirements

### Requirement: Orca trusted-worker lifecycle management of embedded Go engine
The Orca plugin SHALL run in `trusted-worker` mode, bundle `tunnel-laptop.exe` inside the plugin package, spawn it in `--stdio-rpc` mode on demand, and monitor its health. On disconnect or plugin unload, the worker SHALL send the `shutdown` JSON-RPC command and wait up to a shutdown timeout before forcefully terminating the child process.

#### Scenario: Connect and graceful shutdown from Orca panel
- **WHEN** a field engineer enters the Server A direct-link IP and pairing code in the Orca panel and clicks Connect, and later clicks Disconnect or closes Orca
- **THEN** the plugin worker spawns `bin/tunnel-laptop.exe --stdio-rpc` on Connect, sends `shutdown` on Disconnect/unload, and force-kills the child only if it fails to exit within the timeout

### Requirement: Read-only target display, operator setting, and direct-skill warning
The Orca plugin SHALL contribute a status bar indicator showing connection state and current `target_ip` and a main panel allowing the engineer to enter/save their `operator` name in plugin settings, connect/disconnect, inspect status, and view mapped local ports (`127.0.0.1:2222`, `127.0.0.1:13306`) with read-only `target_ip`. While connected, the panel SHALL display a warning against using direct-link troubleshooting skills, without modifying `wd-onsite-readonly`.

#### Scenario: Server A target switch updates Orca status bar and panel
- **WHEN** the operator switches `target_ip` to `10.10.2.95` on Server A and `tunnel-laptop.exe` emits a `TargetChanged` event
- **THEN** the Orca status bar and panel immediately update to display `10.10.2.95` as the read-only active target

#### Scenario: Connected panel displays warning against direct troubleshooting skill
- **WHEN** the Orca plugin tunnel enters the connected (`online`) state
- **THEN** the panel prominently displays: "当前网线连接的是中转服务器，请勿使用直连排查技能，否则可能查到中转服务器的数据" (and its English equivalent in English locale)

#### Scenario: Operator name is saved in plugin settings and sent on connect
- **WHEN** the engineer enters an operator name in the Orca panel and connects
- **THEN** the plugin saves the name in plugin settings, passes it to `tunnel-laptop.exe` for `AuthRequest`, and pre-fills it on future launches

#### Scenario: Fingerprint mismatch prompts for new pairing code in Orca panel
- **WHEN** `tunnel-laptop.exe` reports a TLS fingerprint mismatch after Server A restarts
- **THEN** the Orca panel stops showing reconnecting state and prompts the engineer to enter the new pairing code

### Requirement: Secure credential storage and zero admin-scan exposure
The Orca plugin SHALL store the pairing code using Orca's `secrets:own` capability (never writing pairing codes to plaintext logs or state files) and SHALL NOT bundle `relay-manager.exe`, any Ed25519 private key, or any intranet relay-scanning UI or commands.

#### Scenario: Shared plugin package excludes admin inventory tools
- **WHEN** the Orca plugin package is built for distribution to field colleagues
- **THEN** the package contains only the plugin UI, worker bundle, and `bin/tunnel-laptop.exe`, with no `relay-manager.exe`, no private key, and no scan command exposed
