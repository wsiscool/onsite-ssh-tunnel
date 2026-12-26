package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"ssh-tunneling/internal/config"
	"ssh-tunneling/internal/protocol"
	"ssh-tunneling/internal/routing"
	"ssh-tunneling/internal/tunnel"
)

// version can be overridden at build time via -ldflags "-X main.version=0.1.7".
var version = "0.1.7"

func main() {
	showVersion := flag.Bool("version", false, "print engine version and exit")
	stdioRPC := flag.Bool("stdio-rpc", false, "run in JSON-RPC mode over stdin/stdout (for Orca plugin hosting)")
	cfgPathFlag := flag.String("config", "", "path to config.yaml (standalone mode)")
	statePathFlag := flag.String("state-file", "", "override current-target.json path")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	statePath := strings.TrimSpace(*statePathFlag)
	if statePath == "" {
		var err error
		statePath, err = routing.DefaultStatePath()
		if err != nil {
			log.Fatalf("Failed to resolve state file path: %v", err)
		}
	}

	if *stdioRPC {
		runStdioRPC(statePath)
		return
	}
	runStandalone(strings.TrimSpace(*cfgPathFlag), statePath)
}

func runStdioRPC(statePath string) {
	var outMu sync.Mutex
	emit := func(ev protocol.RPCEvent) {
		outMu.Lock()
		defer outMu.Unlock()
		_ = protocol.WriteJSONLine(os.Stdout, ev)
	}

	var (
		clientMu sync.Mutex
		client   *tunnel.LaptopClient
	)

	stopClient := func() {
		clientMu.Lock()
		c := client
		client = nil
		clientMu.Unlock()
		if c != nil {
			c.Stop()
		}
	}
	defer stopClient()

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 256*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var cmd protocol.RPCCommand
		if err := json.Unmarshal([]byte(line), &cmd); err != nil {
			emit(protocol.RPCEvent{Type: "error", Error: fmt.Sprintf("invalid JSON command: %v", err)})
			continue
		}
		switch strings.ToLower(cmd.Method) {
		case "connect":
			stopClient()
			fwds := cmd.Forwards
			if len(fwds) == 0 {
				fwds = config.DefaultLaptopConfig().Forwards
			}
			c, err := tunnel.NewLaptopClient(tunnel.LaptopOptions{
				RelayAddress:    cmd.RelayAddress,
				PairingCode:     cmd.PairingCode,
				Operator:        cmd.Operator,
				LocalSSHPort:    cmd.LocalSSHPort,
				LocalRDPPort:    cmd.LocalRDPPort,
				AllowReverseRDP: false, // Always starts disabled on each new connection
				Forwards:        fwds,
				StateWriter:     routing.NewStateWriter(statePath),
				OnEvent:         emit,
			})
			if err != nil {
				emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: false, Error: err.Error()})
				continue
			}
			if err := c.Start(); err != nil {
				emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: false, Error: err.Error()})
				continue
			}
			clientMu.Lock()
			client = c
			clientMu.Unlock()
			emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: true})

		case "set_allow_reverse_rdp":
			clientMu.Lock()
			c := client
			clientMu.Unlock()
			if c != nil {
				c.SetAllowReverseRDP(cmd.AllowReverseRDP)
			}
			emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: true})

		case "disconnect":
			stopClient()
			emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: true, Status: routing.StatusOffline})

		case "status":
			clientMu.Lock()
			c := client
			clientMu.Unlock()
			if c == nil {
				emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: true, Status: routing.StatusOffline})
			} else {
				st, target, relayIP := c.Status()
				emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: true, Status: st, TargetIP: target, RelayIP: relayIP})
			}

		case "shutdown":
			stopClient()
			emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: true, Status: routing.StatusOffline})
			return

		default:
			emit(protocol.RPCEvent{Type: "response", ID: cmd.ID, OK: false, Error: fmt.Sprintf("unsupported method %q", cmd.Method)})
		}
	}
	// Stdin EOF: defer stopClient() cleans up connections and removes current-target.json.
}

func runStandalone(cfgPath, statePath string) {
	if cfgPath == "" {
		exe, err := os.Executable()
		if err == nil {
			cfgPath = filepath.Join(filepath.Dir(exe), "config.yaml")
		} else {
			cfgPath = "config.yaml"
		}
	}

	cfg, _, err := config.LoadLaptopConfig(cfgPath)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	reader := bufio.NewScanner(os.Stdin)
	fmt.Println("=== 现场 SSH 隧道笔记本客户端（独立模式） / Onsite SSH Tunnel Laptop Client (Standalone) ===")
	fmt.Println("提示 / Tip: 如果你使用 Orca 插件，请关闭此窗口，将 tunnel-laptop.exe 放入以下目录，无需手动运行：")
	fmt.Printf("            %%USERPROFILE%%\\.ssh-tunnel\\bin\\ — do NOT run manually when using the Orca plugin.\n")
	fmt.Println()

	if strings.TrimSpace(cfg.RelayAddress) == "" {
		fmt.Print("请输入中转服务器直连地址 / Enter relay server direct-link address (e.g. 192.168.5.107:7443): ")
		if !reader.Scan() {
			return
		}
		cfg.RelayAddress = strings.TrimSpace(reader.Text())
	} else {
		fmt.Printf("中转服务器直连地址 / Relay server address [%s]（回车保持 / Enter to keep）: ", cfg.RelayAddress)
		if reader.Scan() {
			if v := strings.TrimSpace(reader.Text()); v != "" {
				cfg.RelayAddress = v
			}
		}
	}
	if !strings.Contains(cfg.RelayAddress, ":") {
		cfg.RelayAddress = fmt.Sprintf("%s:%d", cfg.RelayAddress, config.DefaultControlPort)
	}

	if strings.TrimSpace(cfg.Operator) == "" {
		fmt.Print("请输入操作人姓名（选填） / Enter operator name (optional, saved in config.yaml): ")
		if reader.Scan() {
			cfg.Operator = strings.TrimSpace(reader.Text())
		}
	}
	// Persist only non-secret settings (NEVER pairing code).
	_ = config.SaveLaptopConfig(cfgPath, cfg)

	fmt.Print("请输入 4 位数字配对码 / Enter 4-digit pairing code (e.g. 4829): ")
	if !reader.Scan() {
		return
	}
	pairingCode := strings.TrimSpace(reader.Text())

	client, err := tunnel.NewLaptopClient(tunnel.LaptopOptions{
		RelayAddress:    cfg.RelayAddress,
		PairingCode:     pairingCode,
		Operator:        cfg.Operator,
		LocalSSHPort:    cfg.LocalSSHPort,
		LocalRDPPort:    cfg.LocalRDPPort,
		AllowReverseRDP: false, // Always starts disabled; toggle via `rdp on` / `rdp off`
		Forwards:        cfg.Forwards,
		StateWriter:     routing.NewStateWriter(statePath),
		OnEvent: func(ev protocol.RPCEvent) {
			switch ev.Type {
			case "state":
				if ev.Error != "" {
					log.Printf("[laptop] 状态/status=%s code=%s 错误/err=%s", ev.Status, ev.Code, ev.Error)
				} else {
					log.Printf("[laptop] 状态/status=%s 当前目标/target_ip=%s（只读，在中转服务器切换）", ev.Status, ev.TargetIP)
				}
			case "target_changed":
				log.Printf("[laptop] 中转服务器已切换目标 / Target changed -> %s", ev.TargetIP)
			}
		},
	})
	if err != nil {
		log.Fatalf("配置无效 / Invalid settings: %v", err)
	}
	if err := client.Start(); err != nil {
		log.Fatalf("启动失败 / Failed to start laptop client: %v", err)
	}
	defer client.Stop()

	fmt.Println("本地映射端口 / Mapped local loopback ports:")
	for _, f := range cfg.Forwards {
		fmt.Printf("  127.0.0.1:%d -> 目标服务器 / Target:%d\n", f.LocalPort, f.TargetPort)
	}
	fmt.Println("命令 / Commands: rdp on|off | status | help | quit（目标 IP 为只读，请在服务端控制台切换）")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	doneCh := make(chan struct{})

	go func() {
		defer close(doneCh)
		for reader.Scan() {
			switch strings.ToLower(strings.TrimSpace(reader.Text())) {
			case "":
			case "rdp on":
				client.SetAllowReverseRDP(true)
				fmt.Println("已开启反向 RDP（断开后自动关闭） / Reverse RDP enabled (auto-resets on disconnect).")
			case "rdp off":
				client.SetAllowReverseRDP(false)
				fmt.Println("已关闭反向 RDP 并断开现有远程桌面 / Reverse RDP disabled (active RDP streams closed).")
			case "status":
				st, target, relayIP := client.Status()
				fmt.Printf("状态/status=%s 目标/target_ip=%s 中转/relay_ip=%s allow_reverse_rdp=%v\n", st, target, relayIP, client.AllowReverseRDP())
			case "help":
				fmt.Println("命令 / Commands: rdp on|off | status | help | quit")
			case "quit", "exit":
				return
			default:
				fmt.Println("未知命令 / Unknown command. 输入 'help' 查看帮助。")
			}
		}
	}()

	select {
	case <-sigCh:
		log.Println("收到退出信号，正在关闭 / Shutting down on signal...")
	case <-doneCh:
	}
}
