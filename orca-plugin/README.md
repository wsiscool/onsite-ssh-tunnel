# Onsite SSH Tunnel (Orca Plugin)

English | [简体中文](./README.zh-CN.md)

Field laptop client plugin for Orca IDE (English / Simplified Chinese) that supervises the bundled Go engine (`bin/tunnel-laptop.exe`) to connect to Server A (`relay-server.exe`) over TLS + `yamux`.

## Features
- Bilingual UI & notifications (Auto-follows Orca locale, with one-click `EN / 中文` switch in panel and `language` plugin setting).
- Status bar indicator showing live connection state and read-only Server B `target_ip`.
- Secure pairing code storage via Orca `secrets:own`.
- Self-declared operator name persisted in plugin settings (`settings:own`).
- Local loopback forwarding: `127.0.0.1:2222` (SFTP/SSH) and `127.0.0.1:13306` (MySQL).
- Connected-state safety warning reminding engineers not to use direct-link troubleshooting skills while wired to Server A.

## Bundled Binary
- `bin/tunnel-laptop.exe`: unobfuscated, unpacked Go binary built from `cmd/tunnel-laptop` in the `ssh-tunneling` repository. It manages the encrypted TCP tunnel and exports credential-free `%USERPROFILE%\.ssh-tunnel\current-target.json`.
