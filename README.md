# Onsite SSH Tunnel

English | [简体中文](./README.zh-CN.md) | [User Guide](./docs/USER_GUIDE.md) | [用户操作手册](./docs/USER_GUIDE.zh-CN.md)

A lightweight, encrypted, **bidirectional TCP/SSH tunnel** built for isolated networks where a laptop connects to a **Relay Server** over a direct link (or management interface) and needs two-way access to an internal **Target Host** — with **zero software installed on the Target Host**.

## Key Features

- **Bidirectional Tunneling over a Single TLS 1.3 Link**
  - **Forward (Laptop → Target)**: Maps Target Host services (SSH/SFTP `:22`, MySQL `:3306`, or custom allowed ports) onto laptop loopback ports (`127.0.0.1:2222`, `127.0.0.1:13306`).
  - **Reverse (Target → Laptop)**: Exposes a scoped entry port (`:2200`) on the Relay Server's intranet NIC so the Target Host can `ssh -p 2200 <laptop_user>@<relay_lan_ip>` directly back into the laptop without installing any agent on the Target Host. Also supports **opt-in Reverse RDP (`mstsc`, `:33890 → Laptop 127.0.0.1:3389`)**, disabled by default on both ends.
- **Zero Deployment on Target Host**: Reuses native OS OpenSSH and existing services on the Target Host.
- **Strict Network & Session Isolation**:
  - Control channel (`:7443`) binds strictly to the selected direct-link IPv4 (never `0.0.0.0`).
  - Reverse entry port (`:2200`) binds strictly to the intranet NIC IP routing to the active `target_ip` (never exposed on the direct-link NIC) and only accepts connections whose source IP equals `target_ip`.
  - Ephemeral TLS 1.3 certificate + 4-digit pairing code generated per launch (auto-rotates after 20 cumulative invalid attempts; per-IP rate limiting enabled).
  - Exclusive single-laptop binding, stream concurrency & bandwidth limits, and idle auto-shutdown.
- **Dynamic Target Switching**: Switch the active Target Host at runtime via `target <ipv4>` on the Relay Server console without restarting or re-pairing.
- **Orca IDE Plugin + Standalone Engine**: Manage connections from the **Onsite SSH Tunnel** Orca plugin (EN / 简体中文) or run `tunnel-laptop.exe` standalone.

---

## Architecture

```text
+-----------------------+       TLS 1.3 + Yamux (TCP :7443)      +-----------------------+      Intranet NIC       +-----------------------+
|        Laptop         | <====================================> |     Relay Server      | <---------------------> |      Target Host      |
|                       |          (Direct-Link NIC)             |   (relay-server.exe)  |   (Zero Deployment)     |                       |
|  Orca Plugin /        |                                        |                       |                         |  Native OpenSSH (:22) |
|  tunnel-laptop.exe    |  [Forward: Laptop -> Target]           |  Allowed ports only   |                         |  MySQL / Services     |
|  127.0.0.1:2222  -----+----------------------------------------+-----------------------+-----------------------> |  :22 / :3306          |
|  127.0.0.1:13306 -----+----------------------------------------+-----------------------+-----------------------> |                       |
|                       |                                        |                       |                         |                       |
|  Local OpenSSH (:22)  |  [Reverse: Target -> Laptop]           |  Entry <:2200>        |   ssh -p 2200 user@IP   |  Native ssh client    |
|  <--------------------+----------------------------------------+-----------------------+-------------------------+---                    |
+-----------------------+                                        +-----------------------+                         +-----------------------+
```

### Components

| Component | Location | Role |
| --- | --- | --- |
| **`relay-server.exe`** | `dist/share/` & Releases | Runs on the Relay Server; terminates the TLS 1.3 tunnel, enforces target routing & source-IP checks, and manages the `:2200` reverse entry. |
| **`onsite-ssh-tunnel`** | `orca-plugin/` (Orca Marketplace) | Pure-JS Orca IDE plugin for configuring, connecting, monitoring, and managing `tunnel-laptop.exe`. |
| **`tunnel-laptop.exe`** | `dist/share/` & Releases | Background Go tunnel engine launched automatically by the Orca plugin (or run standalone via CLI). |
| **`relay-manager.exe`** | `dist/admin/` (Admin only) | Optional Ed25519-authenticated read-only scanner for listing active `relay-server.exe` instances on the network. |

---

## Usage

### 1. Start the Relay Server (`relay-server.exe`)

1. Launch `relay-server.exe` on the Relay Server.
2. Confirm the **Target Host IPv4** (`target_ip`, required on every launch; press Enter to confirm the previous value).
3. Select the **direct-link NIC** (`control_bind`, laptop-facing IPv4; must be different from the NIC routing to `target_ip`).
4. Note the ephemeral **4-digit pairing code** (e.g. `4829`) and the printed `ssh -p 2200` command.
5. Useful console commands while running:
   - `target <ipv4>` — switch Target Host on the fly (drains old streams, rebinds `:2200` / RDP entry if NIC changes, notifies laptop).
   - `rdp on` / `rdp off` — enable or disable the optional reverse RDP entry (`:33890`) at runtime and persist to `config.yaml`.
   - `firewall` — re-audit Windows Firewall rules.
   - `status` — show current session, target, bind addresses, RDP status, and active pairing code.
   - `quit` — gracefully shut down (notifies the laptop to return to Offline immediately).

### 2. Configure Windows Firewall on the Relay Server

`relay-server.exe` **never modifies Windows Firewall automatically**.

> **Important**: If a Windows Defender Firewall popup appears on launch, click **Cancel** (fail-closed is safer than clicking **Allow access**, which opens all ports from any IP). Clicking **Cancel** creates automatic per-program `Block` rules (`TCP/UDP Query User{...}`) that override `Allow` rules. After dismissing the popup, type **`firewall`** in the `relay-server.exe` console to detect any `Block` (or broad `Allow`) rules, disable them with the printed `Disable-NetFirewallRule` command, and then add the scoped `SSH-Tunnel-*` rules in an **Administrator PowerShell**:

```powershell
# Add inbound rules (addresses are pre-filled by relay-server.exe on startup)
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <CONTROL_BIND_IP> -LocalPort 7443
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <TARGET_IP> -LocalPort 2200
# Only when reverse RDP (`rdp on` / `rdp_entry_port: 33890`) is enabled:
New-NetFirewallRule -DisplayName 'SSH-Tunnel-RDP-33890' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <TARGET_IP> -LocalPort 33890
# Only when discovery is enabled:
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Discovery-7444' -Direction Inbound -Action Allow -Protocol UDP -LocalPort 7444

# Update port 2200 rule after running `target <new_ip>`:
Set-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <NEW_TARGET_IP>

# Remove rules when finished:
Remove-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443','SSH-Tunnel-Entry-2200','SSH-Tunnel-Discovery-7444'
```

### 3. Connect from the Laptop (Orca Plugin)

1. Install **Onsite SSH Tunnel** from the Orca Community Plugin Marketplace (or load `dist/share/onsite-ssh-tunnel/` locally).
2. Download `tunnel-laptop.exe` from [GitHub Releases](https://github.com/wsiscool/onsite-ssh-tunnel/releases/latest) and place it in `%USERPROFILE%\.ssh-tunnel\bin\tunnel-laptop.exe` (the plugin provides direct **Download Engine** and **Open Engine Folder** buttons and checks engine version compatibility automatically).
3. Open the **SSH Tunnel** panel, enter the Relay Server direct-link address (`<CONTROL_BIND_IP>:7443`) and the 4-digit pairing code, then click **Connect Tunnel**.

### 4. Using Forward & Reverse SSH

Once connected:

- **Forward SSH / SFTP (Laptop → Target Host)**:
  ```powershell
  # SSH into Target Host from Laptop
  ssh -p 2222 <target_user>@127.0.0.1

  # SFTP to Target Host from Laptop
  sftp -P 2222 <target_user>@127.0.0.1

  # MySQL on Target Host from Laptop
  mysql -h 127.0.0.1 -P 13306 -u <db_user> -p
  ```
- **Reverse SSH (Target Host → Laptop)**:
  Run the command printed by `relay-server.exe` on the Target Host (requires OpenSSH Server running on the Laptop on port `22`):
  ```powershell
  ssh -p 2200 <laptop_user>@<RELAY_ENTRY_BIND_IP>
  ```
  Only connections originating from the active `target_ip` are accepted; all other source IPs are rejected immediately.

- **Optional Reverse RDP / `mstsc` (Target Host → Laptop, controlled directly from the Orca plugin toggle)**:
  1. Ensure the `SSH-Tunnel-RDP-33890` firewall rule printed by `relay-server.exe` has been added once on the Relay Server.
  2. On the Laptop (Orca plugin panel), toggle **Allow Reverse RDP (mstsc)** on — the Relay Server automatically opens `:33890` when toggled on and closes it when toggled off or disconnected (no console command needed; **auto-resets to off on disconnect**).
  3. On the Target Host, connect with Windows Remote Desktop:
     ```powershell
     mstsc /v:<RELAY_ENTRY_BIND_IP>:33890
     ```
  - **Prerequisites & Notes**:
    - The Laptop must run **Windows 11 Pro / Enterprise** with **Remote Desktop** enabled (Windows Home does not include the RDP server; reverse SSH `:2200` still works on Home).
    - Signing in via `mstsc` requires the Laptop's **Windows account password** (if using a Microsoft account, enter your **Microsoft account password** — PIN and Windows Hello are not supported over RDP).
    - While an `mstsc` session is active, the Laptop's physical screen locks automatically; the first `mstsc` connection on the Target Host prompts a self-signed certificate warning, which is normal.
  - **Laptop Firewall Hardening (External Wi-Fi Safety)**:
    - Because `tunnel-laptop.exe` only dials `127.0.0.1:22` and `127.0.0.1:3389` (Windows Firewall never blocks loopback traffic), you can safely **disable** the `OpenSSH-Server-In-TCP` and `Remote Desktop` inbound firewall rules on the Laptop so ports `22` and `3389` are never exposed on external Wi-Fi networks.

---

## Optional: Read-Only Discovery Scanner (`relay-manager.exe`)

Administrators can discover active `relay-server.exe` instances using an Ed25519 key pair (public key embedded into `relay-server.exe`; private key kept strictly offline):

```powershell
# Same-subnet UDP broadcast
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key

# Explicit targets or rate-limited CIDR scan
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --targets 10.10.2.15,10.10.2.42
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --cidr 10.10.2.0/24 --rate 50
```

> **Clock Skew Note**: Discovery probes enforce a ±5-minute timestamp window to prevent replay attacks. Hosts whose system clock drifts beyond 5 minutes will not respond (logged locally on the Relay Server).

---

## Build from Source

Requires Go 1.22+ and Node.js 20+.

```powershell
# Optional: generate an Ed25519 key pair for discovery
go run ./cmd/relay-manager keygen --out C:\secure\admin-ed25519.key

# Build with discovery public key embedded
.\scripts\build.ps1 -AdminPublicKey "<BASE64_PUBLIC_KEY>"

# Or build without discovery
.\scripts\build.ps1
```

Build outputs:
- `dist/share/relay-server.exe`, `dist/share/tunnel-laptop.exe`, `dist/share/onsite-ssh-tunnel/`
- `dist/admin/relay-manager.exe`
