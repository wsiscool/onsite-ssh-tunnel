# User Guide

English | [简体中文](./USER_GUIDE.zh-CN.md)

This guide walks end users step by step through installing **Onsite SSH Tunnel**, configuring Windows Firewall safely, connecting the tunnel, and using **Forward/Reverse SSH** and **Reverse Remote Desktop (`mstsc`)**.

---

## 1. Roles Overview

| Machine | Software Needed | Role |
| --- | --- | --- |
| **Laptop** | Orca IDE Plugin + `tunnel-laptop.exe` | Your workstation, wired to the Relay Server over a direct link. |
| **Relay Server** | `relay-server.exe` | Bridge host connected to both your Laptop (direct link) and the Target Host's intranet. |
| **Target Host** | **Zero installation** | Internal Windows host accessed using native `ssh`, `mstsc`, OpenSSH, and database services. |

### Prerequisites

| Machine | OS & Network | Required Services / Components |
| --- | --- | --- |
| **Laptop** | Windows 10 / 11 (x64)<br>Reverse `mstsc` requires **Pro / Enterprise** | - **Orca IDE** + Onsite SSH Tunnel plugin + `tunnel-laptop.exe`<br>- **OpenSSH Client** (built into Win10/11, for forward `ssh` / `sftp`)<br>- **OpenSSH Server** (port `22`, required only for **reverse SSH**)<br>- **Remote Desktop** (port `3389`, required only for **reverse `mstsc`**) |
| **Relay Server** | Windows 10 / 11 or Windows Server (x64)<br>**Dual NICs** (direct link to Laptop + intranet reachable to Target Host) | - Only `relay-server.exe` (**OpenSSH is NOT required** on the Relay Server)<br>- **Administrator PowerShell** once to add scoped Windows Firewall rules |
| **Target Host** | Windows 10 / 11 or Windows Server<br>**Zero deployment** (no tunnel software installed) | - **OpenSSH Server** (port `22`, required only for **forward SSH / SFTP** from Laptop)<br>- **MySQL** (port `3306`, required only for **forward DB access** from Laptop)<br>- **OpenSSH Client** (built into Win10 1809+ / Win11, for **reverse `ssh -p 2200`**)<br>- Built-in **`mstsc`** (for **reverse Remote Desktop**) |

---

## 2. First-Time Setup (One-Time Only)

### 2.1 Laptop Setup

1. **Install the Orca Plugin**
   - Open Orca IDE → Plugin Marketplace → install **Onsite SSH Tunnel**.
2. **Place the Background Engine (`tunnel-laptop.exe`)**
   - Open the **SSH Tunnel** panel; if the engine is not yet installed, a setup card appears:
   - Click **Download Engine** and download `tunnel-laptop.exe` from GitHub Releases.
   - Click **Open Engine Folder** (`%USERPROFILE%\.ssh-tunnel\bin`) and drop `tunnel-laptop.exe` into it.
   - Click **Re-check**; the setup card disappears once ready.
   - > **Note**: Do NOT double-click `tunnel-laptop.exe` manually — Orca manages it automatically when you click **Connect Tunnel**.
3. **(Optional, for Reverse SSH) Enable OpenSSH Server on the Laptop**
   - Run once in an Administrator PowerShell:
     ```powershell
     Add-WindowsCapability -Online -Name OpenSSH.Server~~~~0.0.1.0
     Start-Service sshd
     Set-Service -Name sshd -StartupType Automatic
     ```
4. **(Optional, for Reverse RDP / `mstsc`) Enable Remote Desktop on the Laptop**
   - Requires **Windows 11 Pro / Enterprise** (Windows Home does not include the RDP server; Reverse SSH still works on Home).
   - Open **Settings → System → Remote Desktop** and turn **Remote Desktop** on.
5. **Recommended Laptop Firewall Hardening (External Wi-Fi Safety)**
   - The tunnel accesses laptop ports `22` and `3389` strictly via `127.0.0.1` loopback, which Windows Firewall never blocks.
   - You can safely disable inbound firewall rules on the Laptop so ports `22`/`3389` are never exposed on external Wi-Fi:
     ```powershell
     Disable-NetFirewallRule -Name 'OpenSSH-Server-In-TCP' -ErrorAction SilentlyContinue
     Disable-NetFirewallRule -DisplayGroup 'Remote Desktop' -ErrorAction SilentlyContinue
     ```

### 2.2 Relay Server Setup

1. Download `relay-server.exe` from [GitHub Releases](https://github.com/wsiscool/onsite-ssh-tunnel/releases/latest) to any folder on the Relay Server.
2. Double-click `relay-server.exe`:
   - **Step 1**: Enter or confirm the **Target Host IPv4** (`target_ip`).
   - **Step 2**: Select the **laptop-facing direct-link NIC** (the NIC routing to the target and virtual NICs are clearly labeled).
3. **Configure Windows Firewall (Important)**
   - If a Windows Defender Firewall popup appears, click **Cancel** (do NOT click **Allow access**, which opens all ports to any IP).
   - After dismissing the popup, type **`firewall`** in the `relay-server.exe` console:
     - If any auto-created `Block` (or broad `Allow`) rules are reported, run the printed `Disable-NetFirewallRule -Name ...` command in an **Administrator PowerShell**.
     - Run the printed `New-NetFirewallRule` commands (`7443`, `2200`, and optionally `33890` for reverse `mstsc`) in an **Administrator PowerShell**.
   - Type **`firewall`** again to confirm `Firewall audit OK`.

---

## 3. Daily Connection

1. **Start Relay Server**: Launch `relay-server.exe`, press Enter to confirm `target_ip` and the direct-link NIC, and note the ephemeral **4-digit pairing code** (e.g. `4829`).
2. **Connect on Laptop**: Open the Orca **SSH Tunnel** panel, enter the Relay Server direct-link address (e.g. `192.168.5.107:7443`) and the 4-digit pairing code, and click **Connect Tunnel**.
3. Wait for the green **Online** badge.

---

## 4. Core Workflows

### 4.1 Forward SSH / SFTP (Laptop → Target Host)
```powershell
# SSH to Target Host
ssh -p 2222 <target_user>@127.0.0.1

# SFTP file transfer to/from Target Host
sftp -P 2222 <target_user>@127.0.0.1
```

### 4.2 Forward Database (Laptop → Target Host MySQL)
```powershell
mysql -h 127.0.0.1 -P 13306 -u <db_user> -p
```

### 4.3 Reverse SSH (Target Host → Laptop)
Run the printed command on the Target Host:
```powershell
ssh -p 2200 <laptop_user>@<RELAY_ENTRY_BIND_IP>
```
> Only connections whose source IP matches the active `target_ip` are accepted.

### 4.4 Reverse Remote Desktop / `mstsc` (Target Host → Laptop)
1. In the Laptop's Orca panel, toggle **Allow Reverse RDP (mstsc)** on (turns green; the Relay Server automatically opens `:33890` with no console command needed).
2. On the Target Host, press `Win + R` and run:
   ```powershell
   mstsc /v:<RELAY_ENTRY_BIND_IP>:33890
   ```
3. Accept the first-time self-signed certificate prompt (expected).
4. Sign in with your Laptop's **Windows account password**:
   - > **Important**: If your Laptop uses a Microsoft account, enter your **Microsoft account password** — **PIN and Windows Hello are not supported over RDP**.
5. While connected, the Laptop's physical screen locks automatically.
6. When finished, close the `mstsc` window or toggle the switch off (disconnecting the tunnel also **auto-resets the switch to off** and closes `:33890` on the Relay Server).

---

## 5. Switching Target Host Without Reconnecting

1. In the `relay-server.exe` console, run:
   ```text
   target <new_target_ipv4>
   ```
2. Old target connections are drained automatically and the Orca panel updates to the new target IP.
3. Run the printed `Set-NetFirewallRule` command in an Administrator PowerShell to update the allowed `RemoteAddress` on port `2200` (and `33890` if used).

---

## 6. Updating `tunnel-laptop.exe`

When a newer Orca plugin requires a matching engine version, an update banner appears automatically:
1. Click **Download Latest** to get the new `tunnel-laptop.exe`.
2. Click **Open Engine Folder** (Orca automatically stops idle engine processes — no Task Manager needed).
3. Overwrite `tunnel-laptop.exe` in that folder and click **Re-check**.

> The footer **Engine Folder** button lets you open `%USERPROFILE%\.ssh-tunnel\bin` anytime.

---

## 7. Troubleshooting (FAQ)

| Symptom | Cause & Fix |
| --- | --- |
| Cannot connect to `7443`, `2200`, or `33890` | Run `firewall` in the `relay-server.exe` console to detect and disable auto-created `Block` rules, and ensure the `SSH-Tunnel-*` rules are added. |
| Panel warns "Remote Desktop is not listening (requires Windows 11 Pro)" | Remote Desktop is disabled on the Laptop or the OS is Windows Home. Enable it in Settings (Pro/Enterprise) or use Reverse SSH (`2200`) on Home. |
| `mstsc` rejects credentials | Use the actual Windows/Microsoft account password, not a PIN. If needed, unlock the Laptop once using the password directly to refresh local credentials. |
| Laptop stays reconnecting after closing Relay Server | Graceful shutdown (`quit` / `Ctrl+C`) switches Laptop to Offline immediately; power loss/kill times out after 30s, or click **Cancel Reconnect** anytime. |
| Relay Server exited after inactivity | Default 2-hour idle auto-shutdown with no active data streams (configurable via `idle_timeout` in `config.yaml`). |
| Cleaning up firewall rules afterward | Run the `Remove-NetFirewallRule -DisplayName ...` command printed by `relay-server.exe` in an Administrator PowerShell. |
