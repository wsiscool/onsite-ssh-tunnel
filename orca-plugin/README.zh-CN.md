# Onsite SSH Tunnel（Orca 插件）

[English](./README.md) | 简体中文

面向现场工程师笔记本的 Orca IDE 插件（支持简体中文 / English 双语界面），托管内嵌的高性能 Go 隧道引擎（`bin/tunnel-laptop.exe`），通过 TLS + `yamux` 连接中转服务器 A（`relay-server.exe`）。

## 主要功能
- **中英文双语界面与通知**：默认跟随 Orca 语言，支持在面板右上角一键切换 `中文 / EN`，或在插件设置中固定语言。
- **底部状态栏实时监控**：直观显示在线状态与当前目标服务器 B 的 IP（只读，仅在服务器 A 切换）。
- **安全凭据管理**：配对码保存在 Orca 加密密钥库（`secrets:own`），绝不写入明文日志或状态文件。
- **本地端口映射**：自动暴露 `127.0.0.1:2222`（SFTP/SSH）与 `127.0.0.1:13306`（MySQL）。
- **防误操作提醒**：隧道连接后醒目提醒“当前网线连接的是中转服务器 A，请勿使用直连排查技能，否则可能查到 A 的数据”。

## 内嵌二进制说明
- `bin/tunnel-laptop.exe`：由本仓库 `cmd/tunnel-laptop` 源码直接编译的未加壳、未混淆 Go 二进制文件，负责加密多路复用转发并维护不含任何凭据的 `%USERPROFILE%\.ssh-tunnel\current-target.json`。
