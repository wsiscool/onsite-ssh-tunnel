# Onsite SSH Tunnel（双向加密 SSH 隧道）

[English](./README.md) | 简体中文 | [用户操作手册](./docs/USER_GUIDE.zh-CN.md) | [User Guide](./docs/USER_GUIDE.md)

一款轻量、安全的**双节点双向加密 TCP / SSH 隧道工具**：笔记本通过直连网口（或管理网口）连接**中转服务器（Relay Server）**，即可与内网中的**目标主机（Target Host）**建立双向通信通道，且**目标主机零部署、无需安装任何客户端**。

## 核心功能

- **单条 TLS 1.3 链路承载双向转发**
  - **SSH 正向转发（笔记本 → 目标主机）**：将目标主机上的 SSH / SFTP（`22`）、MySQL（`3306`）等白名单端口映射至笔记本本地回环端口（`127.0.0.1:2222`、`127.0.0.1:13306`）。
  - **SSH 反向转发（目标主机 → 笔记本）**：在中转服务器内网网卡上开放入口端口（`2200`），目标主机无需装任何软件，直接执行 `ssh -p 2200 <laptop_user>@<relay_lan_ip>` 即可反向 SSH 登录到笔记本；另支持**可选的反向 RDP 远程桌面（`mstsc`，`:33890 → 笔记本 127.0.0.1:3389`）**，两端默认关闭。
- **目标主机零部署**：直接复用目标主机原生 OpenSSH 与现有数据库/服务。
- **严格的网络与会话隔离**：
  - 控制端口（`7443`）仅绑定所选直连网卡 IPv4，禁止 `0.0.0.0`。
  - 反向入口端口（`2200`）仅绑定通往 `target_ip` 的内网出口网卡 IP（不暴露在笔记本直连网口），且只放行源 IP 等于当前 `target_ip` 的连接。
  - 每次启动在内存中临时生成 TLS 1.3 证书与 4 位数字配对码（支持按 IP 限流 + 全局累计失败 20 次自动轮换配对码）。
  - 单笔记本独占绑定、并发流配额与总带宽限速、无数据流时自动超时关闭。
- **运行时热切换目标主机**：在中转服务器控制台输入 `target <ipv4>` 即可切换目标，自动清理旧连接并按需重绑 `2200` 网卡，无需重启或重新配对。
- **Orca IDE 插件 + 独立引擎**：支持通过 Orca 社区插件 **Onsite SSH Tunnel**（中英双语界面）一键管理，也可命令行独立运行 `tunnel-laptop.exe`。

---

## 系统架构

```text
+-----------------------+       TLS 1.3 + Yamux (TCP :7443)      +-----------------------+        内网网卡         +-----------------------+
|        笔记本          | <====================================> |      中转服务器        | <---------------------> |       目标主机         |
|                       |             (直连网卡)                  |   (relay-server.exe)  |       (零部署)          |                       |
|  Orca 插件 /           |                                        |                       |                         |  原生 OpenSSH (:22)   |
|  tunnel-laptop.exe    |  [正向转发: 笔记本 -> 目标主机]          |  仅放行端口白名单      |                         |  MySQL / 业务端口     |
|  127.0.0.1:2222  -----+----------------------------------------+-----------------------+-----------------------> |  :22 / :3306          |
|  127.0.0.1:13306 -----+----------------------------------------+-----------------------+-----------------------> |                       |
|                       |                                        |                       |                         |                       |
|  本机 OpenSSH (:22)   |  [反向转发: 目标主机 -> 笔记本]          |  入口端口 <:2200>      |   ssh -p 2200 user@IP   |  原生 ssh 客户端       |
|  <--------------------+----------------------------------------+-----------------------+-------------------------+---                    |
+-----------------------+                                        +-----------------------+                         +-----------------------+
```

### 组件说明

| 组件 | 路径 | 职责 |
| --- | --- | --- |
| **`relay-server.exe`** | `dist/share/` & Releases | 运行在中转服务器上：终止 TLS 1.3 隧道、校验目标路由与源 IP 白名单、监听内网 `:2200` 反向入口。 |
| **`onsite-ssh-tunnel`** | `orca-plugin/`（Orca 社区市场） | 纯 JS Orca IDE 插件：提供连接配置、状态监控、版本检测及 `tunnel-laptop.exe` 进程托管。 |
| **`tunnel-laptop.exe`** | `dist/share/` & Releases | 后台 Go 隧道引擎：由 Orca 插件自动拉起，也可独立运行。 |
| **`relay-manager.exe`** | `dist/admin/`（管理员私享） | 可选的 Ed25519 签名只读扫描器，用于盘点内网中在线的 `relay-server.exe`。 |

---

## 使用指南

### 1. 启动中转服务器（`relay-server.exe`）

1. 在中转服务器上运行 `relay-server.exe`。
2. 确认**目标主机 IPv4**（`target_ip`，每次启动必填；回车可复用上次值）。
3. 选择**笔记本直连网卡**（`control_bind`，不可与通往 `target_ip` 的内网网卡相同）。
4. 记下本次启动临时生成的 **4 位数字配对码**（如 `4829`）以及控制台打印的 `ssh -p 2200` 命令。
5. 运行中常用控制台命令：
   - `target <ipv4>` — 运行中切换目标主机（自动断开旧流、跨网卡时自动重绑 `2200` 及 RDP 入口、通知笔记本更新）。
   - `rdp on` / `rdp off` — 运行时开启或关闭反向 RDP 入口（默认 `:33890`）并自动保存到 `config.yaml`。
   - `firewall` — 重新检测 Windows 防火墙规则。
   - `status` — 查看当前在线状态、目标 IP、监听地址、RDP 状态及当前配对码。
   - `quit` — 正常退出（会通知笔记本立刻切回未连接状态）。

### 2. 配置中转服务器 Windows 防火墙

`relay-server.exe` **绝不自动修改 Windows 防火墙**。

> **重要提示**：首次启动若弹出 Windows Defender 防火墙提示框，请点**「取消」**（默认关闭比点「允许访问」放开全部端口更安全）。注意点击「取消」会自动生成程序级 `Block` 规则（`TCP/UDP Query User{...}`），且 `Block` 优先于 `Allow` 会挡住隧道。处理弹窗后，在 `relay-server.exe` 控制台输入 **`firewall`** 重新检测，按输出的 `Disable-NetFirewallRule` 命令禁用自动生成的 `Block`（或宽放行）规则，再在**管理员 PowerShell** 中执行下方精确放行命令：

```powershell
# 添加入站放行规则（实际地址由 relay-server.exe 启动时自动填好）
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <CONTROL_BIND_IP> -LocalPort 7443
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <TARGET_IP> -LocalPort 2200
# 仅在启用反向 RDP（rdp on / rdp_entry_port: 33890）时需要：
New-NetFirewallRule -DisplayName 'SSH-Tunnel-RDP-33890' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <TARGET_IP> -LocalPort 33890
# 仅在启用 discovery 时需要：
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Discovery-7444' -Direction Inbound -Action Allow -Protocol UDP -LocalPort 7444

# 执行 target <新IP> 切换目标后更新 2200 规则：
Set-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <NEW_TARGET_IP>

# 使用完毕后清理规则：
Remove-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443','SSH-Tunnel-Entry-2200','SSH-Tunnel-Discovery-7444'
```

### 3. 笔记本端连接（Orca 插件）

1. 在 Orca 社区插件市场安装 **Onsite SSH Tunnel**（或本地加载 `dist/share/onsite-ssh-tunnel/`）。
2. 从 [GitHub Releases](https://github.com/wsiscool/onsite-ssh-tunnel/releases/latest) 下载 `tunnel-laptop.exe`，放入 `%USERPROFILE%\.ssh-tunnel\bin\tunnel-laptop.exe`（插件内置「下载引擎」「打开存放目录」按钮，并会自动校验引擎版本）。
3. 打开 **SSH Tunnel** 面板，填写中转服务器直连地址（`<CONTROL_BIND_IP>:7443`）与 4 位数字配对码，点击**「连接隧道」**。

### 4. 使用 SSH 正向与反向通道

隧道连接成功后即可双向使用：

- **SSH 正向通道（笔记本 → 目标主机）**：
  ```powershell
  # 从笔记本 SSH 登录目标主机
  ssh -p 2222 <target_user>@127.0.0.1

  # 从笔记本 SFTP 读写/传输目标主机文件
  sftp -P 2222 <target_user>@127.0.0.1

  # 从笔记本直连目标主机 MySQL
  mysql -h 127.0.0.1 -P 13306 -u <db_user> -p
  ```
- **SSH 反向通道（目标主机 → 笔记本）**：
  在目标主机上执行 `relay-server.exe` 打印的命令（需笔记本已开启本机 OpenSSH Server `22` 端口）：
  ```powershell
  ssh -p 2200 <laptop_user>@<RELAY_ENTRY_BIND_IP>
  ```
  仅来源 IP 等于当前 `target_ip` 的连接会被放行，其他主机访问 `2200` 会被立即拒绝。

- **可选：反向远程桌面 `mstsc`（目标主机 → 笔记本，直接在 Orca 插件一键开关）**：
  1. 在中转服务器上按启动提示提前放行一次 `SSH-Tunnel-RDP-33890` 防火墙规则。
  2. 在笔记本 Orca 插件面板中打开 **「允许目标机远程桌面到本机」** 开关——中转服务器会自动联动开启 `:33890` 监听；关闭开关或断开隧道时自动关闭端口（无需在中转机敲 `rdp on`，且**断开后自动关闭**）。
  3. 在目标主机上运行远程桌面连接：
     ```powershell
     mstsc /v:<RELAY_ENTRY_BIND_IP>:33890
     ```
  - **前置条件与注意事项**：
    - 笔记本需要 **Windows 11 专业版 / 企业版** 并在系统设置中开启「远程桌面」（Windows 家庭版不支持被 `mstsc` 远程，但反向 SSH `2200` 仍可正常使用）。
    - 在目标主机上使用 `mstsc` 登录时，需要填写笔记本的 **Windows 账户密码**；如果笔记本登录的是微软账户，必须填写**微软账户密码**（**PIN 码和 Windows Hello 不可用**）。
    - 远程桌面期间，笔记本本机屏幕会自动锁屏；目标主机首次连接时弹出证书提示属正常现象。
  - **笔记本暴露面加固（外部 Wi-Fi 安全建议）**：
    - 隧道仅通过 `127.0.0.1` 回环访问笔记本的 `sshd`（`22`）和远程桌面（`3389`），而 Windows 防火墙**不会拦截回环流量**。建议在笔记本上**禁用** `OpenSSH-Server-In-TCP` 和 `Remote Desktop` 入站防火墙规则，避免笔记本连接外部 Wi-Fi 时对外暴露 `22`/`3389` 端口。

---

## 可选：管理员只读盘点扫描（`relay-manager.exe`）

通过 Ed25519 公私钥机制（公钥内嵌至 `relay-server.exe`，私钥仅管理员离线保管）只读扫描在线的中转服务器：

```powershell
# 同网段 UDP 广播扫描
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key

# 指定目标 IP 或限速 CIDR 网段扫描
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --targets 10.10.2.15,10.10.2.42
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --cidr 10.10.2.0/24 --rate 50
```

> **时钟偏差说明**：探测协议校验 ±5 分钟时间窗以防重放攻击。若目标中转机系统时钟与扫描机偏差超过 5 分钟，将不会响应探测（仅在中转机本地记录日志）。

---

## 从源码构建

需要 Go 1.22+ 与 Node.js 20+。

```powershell
# 可选：生成管理员 Ed25519 密钥对
go run ./cmd/relay-manager keygen --out C:\secure\admin-ed25519.key

# 嵌入公钥构建
.\scripts\build.ps1 -AdminPublicKey "<BASE64_PUBLIC_KEY>"

# 或不启用 discovery 直接构建
.\scripts\build.ps1
```

构建产物：
- `dist/share/relay-server.exe`、`dist/share/tunnel-laptop.exe`、`dist/share/onsite-ssh-tunnel/`
- `dist/admin/relay-manager.exe`
