# 用户使用操作手册

[English](./USER_GUIDE.md) | 简体中文

本手册面向直接使用 **Onsite SSH Tunnel** 的用户，按步骤说明如何安装、配置防火墙、建立隧道，以及使用 **SSH 正向 / 反向** 与 **反向远程桌面（`mstsc`）**。

---

## 1. 角色说明

| 角色 | 运行什么 | 说明 |
| --- | --- | --- |
| **笔记本（Laptop）** | Orca IDE 插件 + `tunnel-laptop.exe` | 你的操作电脑，通过网线直连中转服务器。 |
| **中转服务器（Relay Server）** | `relay-server.exe` | 同时连接笔记本直连网线和目标主机所在内网的跳板机。 |
| **目标主机（Target Host）** | **无需安装任何软件** | 内网中被访问的 Windows 主机，直接使用系统自带 `ssh`、`mstsc`、OpenSSH 和数据库。 |

### 前置环境要求

| 机器 | 系统与网络要求 | 需要的系统服务 / 组件 |
| --- | --- | --- |
| **笔记本** | Windows 10 / 11（64 位）<br>反向 `mstsc` 需 **专业版 / 企业版** | - **Orca IDE** + Onsite SSH Tunnel 插件 + `tunnel-laptop.exe`<br>- **OpenSSH Client**（Win10/11 默认自带，用于正向 `ssh` / `sftp`）<br>- **OpenSSH Server**（`22` 端口，仅在使用**反向 SSH** 时需要）<br>- **远程桌面服务**（`3389` 端口，仅在使用**反向 `mstsc`** 时需要） |
| **中转服务器** | Windows 10 / 11 或 Windows Server（64 位）<br>**双网卡**（分别连笔记本和目标内网，且与目标机双向互通） | - 仅需放入 `relay-server.exe`（**不需要安装 OpenSSH**）<br>- 首次配置防火墙规则时需**管理员 PowerShell** 权限 |
| **目标主机** | Windows 10 / 11 或 Windows Server<br>**零部署**（不装本工具任何程序） | - **OpenSSH Server**（`22` 端口，仅在笔记本**正向 SSH / SFTP** 连目标机时需要）<br>- **MySQL**（`3306` 端口，仅在笔记本**正向连数据库**时需要）<br>- **OpenSSH Client**（Win10 1809+ / Win11 默认自带，用于**反向 `ssh -p 2200`**）<br>- 系统自带 **`mstsc`**（用于**反向远程桌面**） |

---

## 2. 首次使用准备（只需做一次）

### 2.1 笔记本端准备

1. **安装 Orca 插件**
   - 打开 Orca IDE → 插件市场 → 搜索安装 **Onsite SSH Tunnel**。
2. **放置后台引擎 `tunnel-laptop.exe`**
   - 打开右侧 **SSH Tunnel** 面板，首次打开会提示未检测到引擎：
   - 点击 **「下载引擎」**，在 GitHub Releases 页面下载最新版 `tunnel-laptop.exe`。
   - 点击 **「打开存放目录」**（自动打开 `%USERPROFILE%\.ssh-tunnel\bin`），把下载好的 `tunnel-laptop.exe` 放进去。
   - 点击 **「重新检测」**，警告卡片消失即表示引擎就绪。
   - > **注意**：不要手动双击运行 `tunnel-laptop.exe`，点击「连接隧道」时插件会自动在后台托管它。
3. **（如需反向 SSH）开启笔记本 OpenSSH Server**
   - 在管理员 PowerShell 中执行一次：
     ```powershell
     Add-WindowsCapability -Online -Name OpenSSH.Server~~~~0.0.1.0
     Start-Service sshd
     Set-Service -Name sshd -StartupType Automatic
     ```
4. **（如需反向远程桌面 `mstsc`）开启笔记本远程桌面**
   - 需笔记本系统为 **Windows 11 专业版 / 企业版**（家庭版不支持被 `mstsc` 远程，但反向 SSH 可正常使用）。
   - 打开 **设置 → 系统 → 远程桌面**，打开「远程桌面」开关。
5. **安全加固建议（推荐）**
   - 隧道仅通过本机回环 `127.0.0.1` 访问笔记本的 `22` 和 `3389` 端口，而 Windows 防火墙**不会拦截回环流量**。
   - 建议在笔记本的管理员 PowerShell 中禁用对外入站规则，避免连接外部 Wi-Fi 时暴露端口：
     ```powershell
     Disable-NetFirewallRule -Name 'OpenSSH-Server-In-TCP' -ErrorAction SilentlyContinue
     Disable-NetFirewallRule -DisplayGroup 'Remote Desktop' -ErrorAction SilentlyContinue
     ```

### 2.2 中转服务器准备

1. 从 [GitHub Releases](https://github.com/wsiscool/onsite-ssh-tunnel/releases/latest) 下载 `relay-server.exe` 放到任意目录。
2. 双击运行 `relay-server.exe`：
   - **第 1 步**：输入或回车确认**目标主机 IPv4**（`target_ip`）。
   - **第 2 步**：选择**连接笔记本的直连网卡**（程序会自动标注 `← 去往目标机的网卡，不要选` 和 `[虚拟网卡]`）。
3. **处理 Windows 防火墙（关键步骤）**
   - 若系统弹出「Windows Defender 防火墙」安全警报，请务必点击 **「取消」**（不要点「允许访问」，否则会放开全部端口和任意来源 IP）。
   - 处理弹窗后，在 `relay-server.exe` 控制台输入 **`firewall`** 回车：
     - 如果提示检测到弹窗自动生成的 `Block` 规则，复制控制台给出的 `Disable-NetFirewallRule -Name ...` 命令，在**管理员 PowerShell** 中执行。
     - 复制控制台打印的 `New-NetFirewallRule` 命令（`7443`、`2200`，以及如需使用反向远程桌面时的 `33890`），在**管理员 PowerShell** 中执行。
   - 再在控制台输入 **`firewall`**，看到 `防火墙检测通过 / Firewall audit OK` 即配置完成。

---

## 3. 日常连接步骤

1. **启动中转服务器**：双击 `relay-server.exe`，回车确认目标主机 IP 与直连网卡，记下屏幕显示的 **4 位数字配对码**（如 `4829`）。
2. **笔记本连接**：打开 Orca **SSH Tunnel** 面板，填写：
   - **中转服务器直连地址**：例如 `192.168.5.107:7443`（记住一次后下次自动带出）。
   - **4 位数字配对码**：填写刚刚看到的 4 位数字。
3. 点击 **「连接隧道」**，右上角变为绿色 **「已连接」** 即可使用。

---

## 4. 四种核心用法

### 4.1 正向 SSH / SFTP（在笔记本访问目标主机）
连接成功后，面板会列出本地映射端口（可一键复制）：
```powershell
# SSH 登录目标主机
ssh -p 2222 <目标主机用户名>@127.0.0.1

# SFTP 上传/下载目标主机文件
sftp -P 2222 <目标主机用户名>@127.0.0.1
```

### 4.2 正向数据库（在笔记本访问目标主机 MySQL）
```powershell
mysql -h 127.0.0.1 -P 13306 -u <数据库用户名> -p
```

### 4.3 反向 SSH（在目标主机登录笔记本）
在目标主机打开 PowerShell / 终端，运行中转服务器屏幕打印的命令：
```powershell
ssh -p 2200 <笔记本用户名>@<中转机内网IP>
```
> 只有当前选定的目标主机 IP 可以连接 `2200`，其他内网机器访问会被立即拒绝。

### 4.4 反向远程桌面 `mstsc`（在目标主机图形化操作笔记本）
1. 在笔记本 Orca 面板中，打开 **「允许目标机远程桌面到本机」** 开关（变为绿色高亮；中转服务器会自动开启 `:33890` 监听，无需敲任何命令）。
2. 在目标主机按 `Win + R`，输入中转服务器屏幕打印的命令并回车：
   ```powershell
   mstsc /v:<中转机内网IP>:33890
   ```
3. 首次连接弹出证书警告，点 **「是」** 继续（正常现象）。
4. 输入笔记本的 **Windows 账户密码** 登录：
   - > **重要**：如果笔记本登录的是微软账户，必须输入**微软账户密码**；**PIN 码和 Windows Hello 无法用于远程桌面登录**。
5. 远程桌面连接期间，笔记本本机屏幕会自动锁屏（防止旁人误触）。
6. 用完后直接关闭目标机上的远程桌面窗口，或在笔记本面板关掉开关（断开隧道后也会**自动关闭**，中转机自动停用 `33890`）。

---

## 5. 运行中切换目标主机

不需要重启 `relay-server.exe`，也不需要笔记本重新配对：
1. 在中转服务器控制台输入：
   ```text
   target <新目标主机IP>
   ```
2. 旧目标主机的所有连接会被自动断开，笔记本面板上的当前目标 IP 自动刷新。
3. 复制控制台打印的 `Set-NetFirewallRule` 命令，在管理员 PowerShell 中执行，将 `2200`（及 `33890`）的允许来源更新为新目标主机 IP。

---

## 6. 引擎更新方法

当 Orca 插件升级到新版本后，如果检测到本地 `tunnel-laptop.exe` 版本过旧，面板会自动弹出更新卡片：
1. 点击 **「下载新版引擎」** 下载最新 `tunnel-laptop.exe`。
2. 点击 **「打开存放目录」**（插件会自动停止未在线的后台引擎进程，**无需打开任务管理器手动结束进程**）。
3. 将新下载的 `tunnel-laptop.exe` 直接覆盖放入该目录。
4. 点击 **「重新检测」** 即可连接。

> 面板底部始终提供 **「引擎目录」** 按钮，随时可一键打开存放目录。

---

## 7. 常见问题排查（FAQ）

| 现象 | 原因与解决方法 |
| --- | --- |
| 连不上 `7443`，或目标机连不上 `2200` / `33890` | 在中转服务器控制台输入 `firewall`，检查是否有弹窗生成的 `Block` 规则（按提示 `Disable-NetFirewallRule` 禁用），以及 `SSH-Tunnel-*` 规则是否已添加。 |
| 打开反向远程桌面开关后提示「本机未开启远程桌面（需要 Win11 专业版）」 | 笔记本未开启远程桌面，或系统是 Windows 家庭版。专业版请在「设置 → 系统 → 远程桌面」开启；家庭版请使用反向 SSH（`2200`）。 |
| `mstsc` 登录一直提示凭据不正确 | 确认输入的是笔记本的 **Windows/微软账户密码**，不要输入 PIN 码。若仍不认，先在笔记本本机用密码（非 PIN）解锁一次登录缓存。 |
| 关闭中转服务器后，笔记本还在重连 | 正常关闭（`quit` / `Ctrl+C`）会秒退回未连接；断电/强杀会在 30 秒内自动停止重连，也可直接点 **「取消重连」** 立即返回。 |
| 放了一段时间中转服务器自己退出了 | 默认连续 2 小时无任何数据流时自动安全关闭（可在 `config.yaml` 调整 `idle_timeout`），重新双击启动即可。 |
| 使用结束后如何清理中转机防火墙规则 | 在管理员 PowerShell 中运行中转服务器打印的 `Remove-NetFirewallRule -DisplayName ...` 命令即可一键清理。 |
