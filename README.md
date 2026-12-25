# Onsite SSH Tunneling

English | [简体中文](./README.zh-CN.md)

Two-node encrypted bidirectional TCP tunnel for enclosed cleanroom onsite troubleshooting, built as three deliverables:

1. **`relay-server.exe`** (`dist/share/`, Go single-file): runs on signal-zone **Server A** (wired to laptop + plant intranet).
2. **`onsite-ssh-tunnel`** (`dist/share/onsite-ssh-tunnel/`, shareable Orca IDE plugin bundling `bin/tunnel-laptop.exe`): runs on the field engineer's **Laptop**.
3. **`relay-manager.exe`** (`dist/admin/`, private to the administrator): Ed25519-authenticated read-only inventory scanner.
4. **`skills/wd-onsite-tunnel/`** (private to the administrator, excluded from `dist/share/`): tunnel-only troubleshooting & confirmed upload skill.

Target servers (**Server B**) remain **zero-deployment** and reuse native Windows OpenSSH (`22`) and MySQL 8 (`3306`).

---

## Build

```powershell
# 1. Generate administrator Ed25519 key pair (keep private key strictly offline/private)
go run ./cmd/relay-manager keygen --out C:\secure\admin-ed25519.key

# 2. Build shareable & admin bundles with public key embedded into relay-server.exe
.\scripts\build.ps1 -AdminPublicKey "<BASE64_PUBLIC_KEY>"

# Or build without discovery key (builds cleanly with a warning that discovery is disabled):
.\scripts\build.ps1
```

Outputs:
- `dist\share\relay-server.exe` + `dist\share\onsite-ssh-tunnel\` — safe to share with colleagues (verified to exclude `relay-manager.exe`, `wd-onsite-tunnel`, and private keys).
- `dist\admin\relay-manager.exe` — keep private for administrator inventory scans.

---

## Usage

### 1. Server A (`relay-server.exe`)
1. Double-click `relay-server.exe` on Server A.
2. Confirm the **direct-link (laptop-facing)** `control_bind` IPv4 (never `0.0.0.0`, and must not be the same NIC that routes to `target_ip`).
3. Confirm **`target_ip`** (Server B IPv4) on every launch (press Enter to confirm the previous value).
4. Note the freshly generated ephemeral pairing code (`WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX`) and the Server B `ssh -p 2200` command.
5. Switch target at runtime without re-pairing via `target <new_ipv4>` in Server A's console.

### 2. Windows Firewall on Server A (Manual Admin Rules)
`relay-server.exe` **never modifies Windows Firewall automatically**. On Windows Server, Windows Firewall may silently drop inbound TCP `7443` or `2200` without prompting. Copy and run the exact PowerShell commands printed by `relay-server.exe` in an **Administrator PowerShell**:

```powershell
# Add inbound rules (addresses filled automatically by relay-server.exe on startup)
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <CONTROL_BIND_IP> -LocalPort 7443
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -RemoteAddress <TARGET_IP> -LocalPort 2200
# Only when discovery is enabled:
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Discovery-7444' -Direction Inbound -Action Allow -Protocol UDP -LocalPort 7444

# Update port 2200 rule after running `target <new_ip>` on Server A:
Set-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -RemoteAddress <NEW_TARGET_IP>

# Remove rules after troubleshooting:
Remove-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443','SSH-Tunnel-Entry-2200','SSH-Tunnel-Discovery-7444'
```

### 3. Laptop (`onsite-ssh-tunnel` Orca Plugin)
1. Load/install `dist\share\onsite-ssh-tunnel\` in Orca IDE.
2. Open the **SSH Tunnel** panel, enter your `Operator Name` (saved in plugin settings, self-declared display only), Server A direct-link address (`<IP>:7443`), and the ephemeral pairing code (`WD-...`, stored in Orca `secrets:own`).
3. Click **Connect**. Local loopback endpoints are mapped automatically:
   - `127.0.0.1:2222` → Server B `:22` (SFTP / SSH)
   - `127.0.0.1:13306` → Server B `:3306` (MySQL 8)
4. While connected, **do not use the direct-link troubleshooting skill (`wd-onsite-readonly`)**, as the Ethernet cable is connected to Server A.

### 4. Administrator Tunnel Skill (`wd-onsite-tunnel`)
- Copy `skills\wd-onsite-tunnel\` to your local administrator skills directory (e.g. `%USERPROFILE%\.agents\skills\wd-onsite-tunnel\`).
- **Requirement**: `wd-onsite-tunnel` reads account credentials at runtime from your machine's existing local `wd-onsite-readonly` connection guide while ignoring its direct-link IP/ports. If that local guide is missing, the skill stops and prompts you.
- Whenever your Ethernet cable is connected to Server A, **always use `$wd-onsite-tunnel`** (never `$wd-onsite-readonly`).

### 5. Private Administrator Inventory (`relay-manager.exe`)
```powershell
# Same-subnet UDP broadcast
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key

# Cross-subnet explicit targets or rate-limited CIDR scan
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --targets 10.10.2.15,10.10.2.42
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --cidr 10.10.2.0/24 --rate 50
```

> **Clock Skew Note**: `relay-server.exe` enforces a ±5-minute timestamp window on Ed25519 discovery probes to prevent replay attacks. If a plant server's system clock drifts more than 5 minutes from the administrator's machine, `relay-manager.exe` will not receive a response from that server (Server A logs the clock-skew rejection locally).
