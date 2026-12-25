# Onsite SSH Tunnel (Orca Plugin)

English | [简体中文](./README.zh-CN.md)

Pure-JS Orca IDE plugin (English / Simplified Chinese) that supervises the Go tunnel engine (`tunnel-laptop.exe`) to connect to Server A (`relay-server.exe`) over TLS + `yamux`.

## Setup
1. Install **Onsite SSH Tunnel** from Orca Community Plugins.
2. Download `tunnel-laptop.exe` (and `relay-server.exe` for Server A) from [GitHub Releases](https://github.com/wsiscool/onsite-ssh-tunnel/releases).
3. Place `tunnel-laptop.exe` at `%USERPROFILE%\.ssh-tunnel\bin\tunnel-laptop.exe` (or set `enginePath` in plugin settings).

## Features
- Bilingual UI & notifications (Auto-follows Orca locale, with one-click `EN / 中文` toggle).
- Status bar indicator showing live connection state and read-only Server B `target_ip`.
- Secure pairing code storage via Orca `secrets:own`.
- Local loopback forwarding: `127.0.0.1:2222` (SFTP/SSH) and `127.0.0.1:13306` (MySQL).
- Connected-state warning reminding engineers not to use direct-link troubleshooting skills while wired to Server A.
