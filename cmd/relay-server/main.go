package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ssh-tunneling/internal/config"
	"ssh-tunneling/internal/discovery"
	"ssh-tunneling/internal/routing"
	"ssh-tunneling/internal/tunnel"
	"ssh-tunneling/internal/winconsole"
)

// buildAdminPublicKey is optionally injected at build time via:
// -ldflags "-X main.buildAdminPublicKey=<base64-ed25519-pub>"
var buildAdminPublicKey = ""

func fatalInteractive(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "\n错误 / ERROR: "+format+"\n", args...)
	fmt.Fprint(os.Stderr, "按回车退出 / Press Enter to exit...")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	os.Exit(1)
}

func main() {
	cfgPathFlag := flag.String("config", "", "path to config.yaml (defaults to executable directory)")
	flag.Parse()

	cfgPath := strings.TrimSpace(*cfgPathFlag)
	if cfgPath == "" {
		exe, err := os.Executable()
		if err == nil {
			cfgPath = filepath.Join(filepath.Dir(exe), "config.yaml")
		} else {
			cfgPath = "config.yaml"
		}
	}

	cfg, _, err := config.LoadRelayConfig(cfgPath)
	if err != nil {
		fatalInteractive("Failed to load config: %v", err)
	}

	ifaces, err := winconsole.ListIPv4Interfaces()
	if err != nil {
		fatalInteractive("Failed to enumerate network interfaces: %v", err)
	}
	allLocalIPs, err := winconsole.AllLocalIPv4s()
	if err != nil {
		fatalInteractive("Failed to list local IPv4 addresses: %v", err)
	}

	fmt.Println("=== 现场 SSH 中转服务器 / Onsite SSH Tunnel Relay Server ===")
	fmt.Println()

	// 1 & 2. Mandatory target_ip confirmation first, then direct-link control_bind NIC selection.
	controlBind, controlIface, targetIP, err := config.PromptStartupControlAndTarget(os.Stdin, os.Stdout, cfg.ControlBind, cfg.TargetIP, allLocalIPs, ifaces, winconsole.RouteSourceIPv4)
	if err != nil {
		fatalInteractive("启动中止 / Startup aborted: %v", err)
	}

	cfg.ControlBind = controlBind
	cfg.TargetIP = targetIP
	if err := config.SaveRelayConfig(cfgPath, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not save %s: %v\n", cfgPath, err)
	}

	idleTimeout, err := cfg.ParseIdleTimeout()
	if err != nil {
		fatalInteractive("Invalid idle_timeout: %v", err)
	}

	// Resolve the exact intranet NIC IP that routes to targetIP for the entry listener.
	// Never bind 0.0.0.0:2200 so the laptop-facing direct-link NIC never exposes port 2200.
	routeSrcIP, err := winconsole.RouteSourceIPv4(targetIP)
	if err != nil || routeSrcIP == "" {
		fatalInteractive("无法解析到目标机 %s 的出口网卡 IP，拒绝回退到 0.0.0.0 / Failed to resolve route IP to %s: %v", targetIP, targetIP, err)
	}
	if routeSrcIP == controlIface.IP {
		fatalInteractive("到目标机 %s 的路由与直连网卡 %s 相同，拒绝绑定 / Route to %s uses direct-link NIC %s", targetIP, controlIface.IP, targetIP, controlIface.IP)
	}
	lanIPs := []string{routeSrcIP}
	for _, iface := range ifaces {
		if iface.IP == controlIface.IP || iface.IP == routeSrcIP || config.IsVirtualInterface(iface.Name) {
			continue
		}
		lanIPs = append(lanIPs, iface.IP)
	}

	targetCtrl := routing.NewTargetController(targetIP, allLocalIPs, ifaces, controlIface, winconsole.RouteSourceIPv4)

	shutdownCh := make(chan string, 1)
	idleTracker := routing.NewIdleTracker(idleTimeout, func() {
		select {
		case shutdownCh <- fmt.Sprintf("idle timeout (%s with no open data streams)", idleTimeout):
		default:
		}
	})
	defer idleTracker.Stop()

	updateTitle := func(online bool, op string) {
		state := "Waiting"
		if online {
			state = "Online (" + op + ")"
		}
		_ = winconsole.SetTitle(fmt.Sprintf("[SSH-Tunnel Relay] %s | Target: %s", state, targetCtrl.Current()))
	}

	autoRDPPort := cfg.RDPEntryPort
	if autoRDPPort <= 0 {
		autoRDPPort = config.DefaultRDPEntryPort
	}

	relay, err := tunnel.NewRelayServer(tunnel.RelayOptions{
		ControlAddr:        controlBind,
		EntryAddr:          fmt.Sprintf("%s:%d", routeSrcIP, cfg.EntryPort),
		AutoRDPEntryPort:   autoRDPPort,
		AllowedTargetPorts: cfg.AllowedTargetPorts,
		TargetController:   targetCtrl,
		IdleTracker:        idleTracker,
		MaxStreams:         cfg.MaxConcurrentStream,
		ReservedSSHStreams: cfg.ReservedSSHStreams,
		MaxBandwidthMBPerS: cfg.MaxBandwidthMBPerS,
		RelayLANIPs:        lanIPs,
		ResolveEntryBindIP: winconsole.RouteSourceIPv4,
		Logger: func(format string, args ...any) {
			log.Printf("[relay] "+format, args...)
		},
		OnSessionChange: updateTitle,
		OnRDPAutoChange: func(enabled bool, addr string) {
			if enabled {
				fmt.Printf("\n[反向远程桌面已开启 / Reverse RDP Enabled] On Server B, run: mstsc /v:%s\n", addr)
			} else {
				fmt.Println("\n[反向远程桌面已关闭 / Reverse RDP Disabled] Port closed automatically.")
			}
		},
		OnPairingCodeRotated: func(newCode string, totalFailures int) {
			fmt.Printf("\n[安全提醒 / SECURITY] 累计认证失败达 %d 次，配对码已自动轮换为 / Pairing code rotated after %d failures: %s\n\n", totalFailures, totalFailures, newCode)
		},
	})
	if err != nil {
		fatalInteractive("Failed to initialize relay: %v", err)
	}
	if err := relay.Start(); err != nil {
		fatalInteractive("Failed to start relay: %v", err)
	}
	defer relay.Close()

	// Optional Ed25519-authenticated discovery responder.
	startTime := time.Now()
	effectivePubKey := cfg.EffectiveAdminPublicKey(buildAdminPublicKey)
	discoveryActive := false
	var discResp *discovery.Responder
	if cfg.IsDiscoveryEnabled() && effectivePubKey != "" {
		hostname, _ := os.Hostname()
		discResp, err = discovery.NewResponder(effectivePubKey, func() discovery.DiscoverResponse {
			online, op, activeTarget := relay.SessionStatus()
			return discovery.DiscoverResponse{
				Hostname:     hostname,
				LANIP:        lanIPs[0],
				Operator:     op,
				EntryPort:    cfg.EntryPort,
				UptimeSec:    int64(time.Since(startTime).Seconds()),
				LaptopOnline: online,
				ActiveTarget: activeTarget,
			}
		}, func(format string, args ...any) {
			log.Printf("[discovery] "+format, args...)
		})
		if err != nil {
			log.Printf("[discovery] disabled (invalid admin_public_key: %v)", err)
		} else if err := discResp.Start(fmt.Sprintf(":%d", cfg.DiscoveryPort)); err != nil {
			log.Printf("[discovery] disabled (UDP bind failed: %v)", err)
		} else {
			discoveryActive = true
			defer discResp.Close()
		}
	}

	updateTitle(false, "")
	ctrlHost, ctrlPort, _ := net.SplitHostPort(controlBind)

	fmt.Println()
	fmt.Println("============================================================")
	fmt.Printf("  Control Bind (Direct Link) : %s\n", controlBind)
	fmt.Printf("  Entry Bind (Intranet Only) : %s\n", relay.EntryAddr())
	if rdpAddr := relay.RDPEntryAddr(); rdpAddr != "" {
		fmt.Printf("  RDP Entry (Intranet Only)  : %s\n", rdpAddr)
	} else {
		fmt.Printf("  RDP Entry (Reverse mstsc)  : AUTO (port %d, controlled by laptop Orca toggle)\n", autoRDPPort)
	}
	fmt.Printf("  Pairing Code (Ephemeral)   : %s\n", relay.PairingCode())
	fmt.Printf("  Active Target (Server B)   : %s\n", targetIP)
	fmt.Printf("  Allowed Target Ports       : %v\n", cfg.AllowedTargetPorts)
	fmt.Printf("  Idle Auto-Shutdown         : %s (data streams only)\n", idleTimeout)
	if discoveryActive {
		fmt.Printf("  Discovery (UDP %d)       : ENABLED\n", cfg.DiscoveryPort)
	} else {
		fmt.Printf("  Discovery                  : DISABLED\n")
	}
	fmt.Println("------------------------------------------------------------")
	fmt.Println("  On Server B, run:")
	fmt.Printf("    ssh -p %d <laptop_user>@%s\n", cfg.EntryPort, relay.EntryBindIP())
	fmt.Printf("    mstsc /v:%s:%d  (after toggling Reverse RDP ON in laptop Orca panel)\n", relay.EntryBindIP(), autoRDPPort)
	fmt.Println("============================================================")

	// Read-only Windows Firewall audit helper (can be re-run anytime via `firewall` command).
	exePath, _ := os.Executable()
	currentExpectedRules := func() []string {
		rules := []string{"SSH-Tunnel-Control-7443", "SSH-Tunnel-Entry-2200"}
		if p := relay.RDPEntryPort(); p > 0 {
			rules = append(rules, fmt.Sprintf("SSH-Tunnel-RDP-%d", p))
		}
		if discoveryActive {
			rules = append(rules, "SSH-Tunnel-Discovery-7444")
		}
		return rules
	}
	runFirewallAudit := func(showOK bool) {
		res := winconsole.AuditWindowsFirewall(exePath, currentExpectedRules())
		if fwWarn := winconsole.FormatFirewallAuditWarning(res); fwWarn != "" {
			fmt.Print(fwWarn)
			if showOK && len(res.MissingExpectedRules) > 0 {
				printFirewallCommands(ctrlHost, ctrlPort, relay.EntryBindIP(), cfg.EntryPort, relay.RDPEntryPort(), targetCtrl.Current(), discoveryActive, cfg.DiscoveryPort)
			}
			return
		}
		if showOK {
			fmt.Println("[防火墙检测通过 / Firewall audit OK] 未发现冲突规则，所有必需的 SSH-Tunnel-* 规则均已启用。")
		}
	}

	runFirewallAudit(false)
	printFirewallCommands(ctrlHost, ctrlPort, relay.EntryBindIP(), cfg.EntryPort, autoRDPPort, targetIP, discoveryActive, cfg.DiscoveryPort)
	fmt.Println("提示 / Tip: 如刚才弹出 Windows 防火墙窗口，请点「取消」，处理后输入 firewall 重新检测。")
	fmt.Println("            If a Windows Firewall popup appeared, click Cancel, then type 'firewall' to re-audit.")
	fmt.Println("Commands: target <ipv4> | rdp on|off | firewall | status | help | quit")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	// Interactive console command loop.
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			fields := strings.Fields(line)
			switch strings.ToLower(fields[0]) {
			case "target":
				if len(fields) != 2 {
					fmt.Println("Usage: target <ipv4>")
					continue
				}
				newIP := fields[1]
				if err := relay.SwitchTarget(newIP); err != nil {
					fmt.Printf("Target switch rejected: %v (keeping %s)\n", err, targetCtrl.Current())
					continue
				}
				cfg.TargetIP = newIP
				_ = config.SaveRelayConfig(cfgPath, cfg)
				online, op, _ := relay.SessionStatus()
				updateTitle(online, op)
				newEntryIP := relay.EntryBindIP()
				rdpPort := relay.RDPEntryPort()
				fmt.Printf("Target switched to %s (old streams closed, laptop notified; entry bound on %s:%d).\n", newIP, newEntryIP, cfg.EntryPort)
				fmt.Printf("On Server B, run: ssh -p %d <laptop_user>@%s\n", cfg.EntryPort, newEntryIP)
				if rdpPort > 0 {
					fmt.Printf("                  mstsc /v:%s:%d\n", newEntryIP, rdpPort)
				}
				printEntryFirewallUpdate(newEntryIP, cfg.EntryPort, rdpPort, newIP)
			case "rdp":
				if len(fields) != 2 {
					fmt.Println("Usage: rdp on | rdp off")
					continue
				}
				switch strings.ToLower(fields[1]) {
				case "on":
					port := cfg.RDPEntryPort
					if port <= 0 {
						port = config.DefaultRDPEntryPort
					}
					if err := relay.EnableRDPEntry(port); err != nil {
						fmt.Printf("Failed to enable reverse RDP: %v\n", err)
						continue
					}
					cfg.RDPEntryPort = port
					_ = config.SaveRelayConfig(cfgPath, cfg)
					entryIP := relay.EntryBindIP()
					curTarget := targetCtrl.Current()
					fmt.Printf("Reverse RDP enabled on %s:%d (saved to config.yaml).\n", entryIP, port)
					fmt.Printf("On Server B, run: mstsc /v:%s:%d\n", entryIP, port)
					fmt.Println("[Windows Firewall Rule for Reverse RDP — Run in Administrator PowerShell]")
					fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-RDP-%d' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress %s -RemoteAddress %s -LocalPort %d\n", port, entryIP, curTarget, port)
				case "off":
					prevPort := relay.RDPEntryPort()
					_ = relay.DisableRDPEntry()
					cfg.RDPEntryPort = 0
					_ = config.SaveRelayConfig(cfgPath, cfg)
					fmt.Println("Reverse RDP disabled (saved rdp_entry_port=0 to config.yaml; active RDP streams closed).")
					if prevPort > 0 {
						fmt.Printf("Optional cleanup in Administrator PowerShell:\n  Remove-NetFirewallRule -DisplayName 'SSH-Tunnel-RDP-%d'\n", prevPort)
					}
				default:
					fmt.Println("Usage: rdp on | rdp off")
				}
			case "firewall":
				runFirewallAudit(true)
			case "status":
				online, op, activeTarget := relay.SessionStatus()
				rdpCap, rdpLaptopOn := relay.RDPSessionState()
				rdpState := "DISABLED"
				if rdpAddr := relay.RDPEntryAddr(); rdpAddr != "" {
					rdpState = fmt.Sprintf("ENABLED (%s, laptop_cap=%v, laptop_switch=%v)", rdpAddr, rdpCap, rdpLaptopOn)
				}
				fmt.Printf("Status: laptop_online=%v operator=%q target_ip=%s control_bind=%s entry_bind=%s rdp=%s pairing_code=%s\n", online, op, activeTarget, controlBind, relay.EntryAddr(), rdpState, relay.PairingCode())
			case "help":
				fmt.Println("Commands: target <ipv4> | rdp on|off | firewall | status | help | quit")
			case "quit", "exit":
				select {
				case shutdownCh <- "operator requested quit":
				default:
				}
				return
			default:
				fmt.Printf("Unknown command %q. Type 'help'.\n", fields[0])
			}
		}
	}()

	select {
	case sig := <-sigCh:
		log.Printf("Shutting down on signal %v...", sig)
	case reason := <-shutdownCh:
		log.Printf("Shutting down: %s", reason)
	}
}

func printFirewallCommands(ctrlIP, ctrlPort, entryIP string, entryPort, rdpEntryPort int, targetIP string, discoveryActive bool, discoveryPort int) {
	fmt.Println()
	fmt.Println("[Windows Firewall Helper — Run in an Administrator PowerShell; this program does NOT modify firewall rules]")
	fmt.Println("[注意: 弹窗请点「取消」（默认关闭比放开全部端口安全），然后输入 firewall 检测并按提示禁用自动生成的 Block 规则，再执行下方 SSH-Tunnel-* 命令]")
	fmt.Println("[Note: Click 'Cancel' on Windows Firewall popups (fail-closed is safer), then run 'firewall' here to detect/disable auto-created Block rules before adding SSH-Tunnel-* rules]")
	fmt.Println("Add rules:")
	fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress %s -LocalPort %s\n", ctrlIP, ctrlPort)
	fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress %s -RemoteAddress %s -LocalPort %d\n", entryIP, targetIP, entryPort)
	removeNames := []string{"'SSH-Tunnel-Control-7443'", "'SSH-Tunnel-Entry-2200'"}
	if rdpEntryPort > 0 {
		fmt.Printf("  # Optional (only needed when using reverse mstsc from Server B):\n")
		fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-RDP-%d' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress %s -RemoteAddress %s -LocalPort %d\n", rdpEntryPort, entryIP, targetIP, rdpEntryPort)
		removeNames = append(removeNames, fmt.Sprintf("'SSH-Tunnel-RDP-%d'", rdpEntryPort))
	}
	if discoveryActive {
		fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Discovery-7444' -Direction Inbound -Action Allow -Protocol UDP -LocalPort %d\n", discoveryPort)
		removeNames = append(removeNames, "'SSH-Tunnel-Discovery-7444'")
	}
	fmt.Println("Remove rules after troubleshooting:")
	fmt.Printf("  Remove-NetFirewallRule -DisplayName %s\n", strings.Join(removeNames, ","))
	fmt.Println()
}

func printEntryFirewallUpdate(entryIP string, entryPort, rdpEntryPort int, newTargetIP string) {
	fmt.Println("[Updated Windows Firewall Rules — Run in Administrator PowerShell]")
	fmt.Printf("  Set-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -LocalAddress %s -RemoteAddress %s\n", entryIP, newTargetIP)
	fmt.Printf("  # Or if rule does not exist yet:\n")
	fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress %s -RemoteAddress %s -LocalPort %d\n", entryIP, newTargetIP, entryPort)
	if rdpEntryPort > 0 {
		fmt.Printf("  Set-NetFirewallRule -DisplayName 'SSH-Tunnel-RDP-%d' -LocalAddress %s -RemoteAddress %s\n", rdpEntryPort, entryIP, newTargetIP)
	}
}
