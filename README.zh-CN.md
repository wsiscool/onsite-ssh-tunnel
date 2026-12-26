# Onsite SSH Tunneling（现场双向 SSH 隧道）

[English](./README.md) | 简体中文

面向封闭无尘车间现场实施的双节点加密 TCP 隧道工具，包含以下组件：

1. **`relay-server.exe`**（`dist/share/`，Go 单文件控制台程序）：运行在有信号区的**中转服务器 A**（同时接笔记本直连网线与产线内网）。
2. **`onsite-ssh-tunnel`**（`dist/share/onsite-ssh-tunnel/`，纯 JS Orca IDE 插件，支持社区市场上架）+ **`tunnel-laptop.exe`**（`dist/share/tunnel-laptop.exe` / GitHub Releases）：运行在现场工程师的**笔记本**上。
3. **`relay-manager.exe`**（`dist/admin/`，管理员私享）：基于 Ed25519 签名的只读盘点扫描工具，用于快速查看全车间在线的 `relay-server.exe`。

无信号区的目标产线服务器（**服务器 B**）**零部署、零安装**，直接复用系统原生 Windows OpenSSH（`22`）与 MySQL 8（`3306`）。

---

## 构建与打包

```powershell
# 1. 生成管理员 Ed25519 密钥对（私钥仅本机保管，严禁提交 Git 或分享）
go run ./cmd/relay-manager keygen --out C:\secure\admin-ed25519.key

# 2. 注入管理员公钥构建分享包与管理包
.\scripts\build.ps1 -AdminPublicKey "<BASE64_PUBLIC_KEY>"

# 若不传 -AdminPublicKey 也可正常构建（会打印明确警告：discovery 默认禁用）
.\scripts\build.ps1
```

构建产物：
- `dist\share\relay-server.exe` + `dist\share\onsite-ssh-tunnel\` — 可直接分享给同事（构建脚本自动校验不含 `relay-manager` 或任何私钥）。
- `dist\admin\relay-manager.exe` — 管理员私享盘点工具。

---

## 使用说明

### 1. 中转服务器 A（`relay-server.exe`）
1. 在服务器 A 上双击运行 `relay-server.exe`。
2. 选择或确认**连接笔记本的直连网卡** `control_bind`（禁止 `0.0.0.0`，且不可与访问服务器 B 所走网卡相同）。
3. 每次启动必须确认**目标服务器 B 的 IPv4**（`target_ip`，回车可确认上次记录的值，不可跳过）。
4. 记下本次启动临时生成的 4 位数字配对码（如 `4829`）以及在服务器 B 上执行的 `ssh -p 2200` 命令。
5. 运行中切换目标服务器 B：直接在服务器 A 控制台输入 `target <新IPv4>`，无需重启或重新配对。

### 2. 服务器 A Windows 防火墙（手动放行）
`relay-server.exe` **绝不自动修改 Windows 防火墙**，且入口端口 `2200` 仅绑定在通往目标机 B 的产线网卡 IP 上（不监听 `0.0.0.0`，笔记本直连网口不暴露 `2200`；执行 `target <新IP>` 跨网卡时自动重绑）。

> **重要提醒：遇到 Windows 防火墙弹窗请点「取消」，然后在控制台输入 `firewall` 检测！**
> 首次启动 `relay-server.exe` 时若弹出 Windows Defender 防火墙提示框，请点**「取消」**（默认关闭比点「允许访问」放开全部端口更安全）。注意：点「取消」会自动生成程序级 `Block` 规则（`TCP/UDP Query User{...}`），由于 `Block` 优先于 `Allow`，会挡住隧道。处理弹窗后，请在 `relay-server.exe` 控制台输入 **`firewall`** 重新检测，按提示用 `Disable-NetFirewallRule` 禁用自动生成的 `Block`（或宽放行）规则，再执行下方的 `SSH-Tunnel-*` 放行命令。

请直接复制启动时控制台打印的命令，在**管理员 PowerShell** 中执行：

```powershell
# 添加放行规则（实际地址由 relay-server.exe 启动时自动填好）
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <CONTROL_BIND_IP> -LocalPort 7443
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <TARGET_IP> -LocalPort 2200
# 仅在 discovery 启用时添加：
New-NetFirewallRule -DisplayName 'SSH-Tunnel-Discovery-7444' -Direction Inbound -Action Allow -Protocol UDP -LocalPort 7444

# 在服务器 A 执行 target <新IP> 后更新 2200 来源限制：
Set-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -LocalAddress <ENTRY_BIND_IP> -RemoteAddress <NEW_TARGET_IP>

# 排查结束后删除规则：
Remove-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443','SSH-Tunnel-Entry-2200','SSH-Tunnel-Discovery-7444'
```

### 3. 笔记本（`onsite-ssh-tunnel` Orca 插件）
1. 在 Orca IDE 社区插件市场安装 **Onsite SSH Tunnel**（或本地加载 `dist\share\onsite-ssh-tunnel\`）。
2. 从 [GitHub Releases](https://github.com/wsiscool/onsite-ssh-tunnel/releases) 下载 `tunnel-laptop.exe`，放到 `%USERPROFILE%\.ssh-tunnel\bin\tunnel-laptop.exe`（或在插件设置中配置 `enginePath` 自定义路径）。
3. 打开 **SSH Tunnel** 面板（右上角支持一键切换 **中文 / EN**），填写操作人姓名（存入插件设置，仅作显示）、服务器 A 直连地址（`<IP>:7443`）与配对码（存入 Orca `secrets:own`）。
3. 点击 **连接** 后，本地自动映射端口：
   - `127.0.0.1:2222` → 服务器 B `:22`（SFTP / SSH）
   - `127.0.0.1:13306` → 服务器 B `:3306`（MySQL 8）
4. 连接成功后，**请勿使用直连排查技能**，因为此时网线插在中转服务器 A 上，直连排查可能误查到服务器 A 的数据。

### 4. 管理员只读盘点（`relay-manager.exe`）
```powershell
# 同网段 UDP 广播盘点
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key

# 跨网段指定 IP 或限速 CIDR 扫描
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --targets 10.10.2.15,10.10.2.42
.\dist\admin\relay-manager.exe --key-file C:\secure\admin-ed25519.key --cidr 10.10.2.0/24 --rate 50
```

> **时钟偏差提示**：`relay-server.exe` 对 Ed25519 探测包校验 ±5 分钟时间窗以防重放攻击。如果现场服务器系统时间偏差超过 5 分钟，`relay-manager.exe` 将无法扫到该服务器（服务器 A 仅在本地记录时钟偏差日志）。
