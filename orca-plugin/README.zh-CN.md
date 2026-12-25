# Onsite SSH Tunnel（Orca 插件）

[English](./README.md) | 简体中文

面向现场工程师笔记本的纯 JS Orca IDE 插件（支持简体中文 / English 双语界面），托管 Go 高性能隧道引擎（`tunnel-laptop.exe`），通过 TLS + `yamux` 连接中转服务器 A（`relay-server.exe`）。

## 安装步骤
1. 在 Orca IDE 社区插件市场安装 **Onsite SSH Tunnel**。
2. 前往 [GitHub Releases](https://github.com/wsiscool/onsite-ssh-tunnel/releases) 下载 `tunnel-laptop.exe`（以及放服务器 A 的 `relay-server.exe`）。
3. 将 `tunnel-laptop.exe` 放到 `%USERPROFILE%\.ssh-tunnel\bin\tunnel-laptop.exe`（或在插件设置里配置 `enginePath` 指定自定义路径）。

## 主要功能
- **中英文双语界面与通知**：默认跟随 Orca 语言，面板右上角支持一键切换 `中文 / EN`。
- **底部状态栏实时监控**：显示在线状态与当前目标服务器 B 的 IP（只读，仅在服务器 A 切换）。
- **安全凭据管理**：配对码保存在 Orca 加密密钥库（`secrets:own`），绝不写入明文日志。
- **本地端口映射**：自动暴露 `127.0.0.1:2222`（SFTP/SSH）与 `127.0.0.1:13306`（MySQL）。
- **防误操作提醒**：隧道连接后醒目提醒“当前网线连接的是中转服务器 A，请勿使用直连排查技能，否则可能查到 A 的数据”。
