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

	// Collect physical LAN IPs (excluding control_bind and virtual/TUN interfaces),
	// placing the interface that routes to targetIP first.
	routeSrcIP, _ := winconsole.RouteSourceIPv4(targetIP)
	var lanIPs []string
	if routeSrcIP != "" && routeSrcIP != controlIface.IP {
		lanIPs = append(lanIPs, routeSrcIP)
	}
	for _, iface := range ifaces {
		if iface.IP == controlIface.IP || iface.IP == routeSrcIP || config.IsVirtualInterface(iface.Name) {
			continue
		}
		lanIPs = append(lanIPs, iface.IP)
	}
	if len(lanIPs) == 0 {
		lanIPs = []string{controlIface.IP}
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

	relay, err := tunnel.NewRelayServer(tunnel.RelayOptions{
		ControlAddr:        controlBind,
		EntryAddr:          fmt.Sprintf("0.0.0.0:%d", cfg.EntryPort),
		AllowedTargetPorts: cfg.AllowedTargetPorts,
		TargetController:   targetCtrl,
		IdleTracker:        idleTracker,
		MaxStreams:         cfg.MaxConcurrentStream,
		ReservedSSHStreams: cfg.ReservedSSHStreams,
		MaxBandwidthMBPerS: cfg.MaxBandwidthMBPerS,
		RelayLANIPs:        lanIPs,
		Logger: func(format string, args ...any) {
			log.Printf("[relay] "+format, args...)
		},
		OnSessionChange: updateTitle,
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
	for _, lanIP := range lanIPs {
		fmt.Printf("    ssh -p %d <laptop_user>@%s\n", cfg.EntryPort, lanIP)
	}
	fmt.Println("============================================================")
	printFirewallCommands(ctrlHost, ctrlPort, cfg.EntryPort, targetIP, discoveryActive, cfg.DiscoveryPort)
	fmt.Println("Commands: target <ipv4> | status | help | quit")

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
				fmt.Printf("Target switched to %s (old streams closed, laptop notified).\n", newIP)
				printEntryFirewallUpdate(cfg.EntryPort, newIP)
			case "status":
				online, op, activeTarget := relay.SessionStatus()
				fmt.Printf("Status: laptop_online=%v operator=%q target_ip=%s control_bind=%s\n", online, op, activeTarget, controlBind)
			case "help":
				fmt.Println("Commands: target <ipv4> | status | help | quit")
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

func printFirewallCommands(ctrlIP, ctrlPort string, entryPort int, targetIP string, discoveryActive bool, discoveryPort int) {
	fmt.Println()
	fmt.Println("[Windows Firewall Helper — Run in an Administrator PowerShell; this program does NOT modify firewall rules]")
	fmt.Println("Add rules:")
	fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443' -Direction Inbound -Action Allow -Protocol TCP -LocalAddress %s -LocalPort %s\n", ctrlIP, ctrlPort)
	fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -RemoteAddress %s -LocalPort %d\n", targetIP, entryPort)
	if discoveryActive {
		fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Discovery-7444' -Direction Inbound -Action Allow -Protocol UDP -LocalPort %d\n", discoveryPort)
	}
	fmt.Println("Remove rules after troubleshooting:")
	if discoveryActive {
		fmt.Println("  Remove-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443','SSH-Tunnel-Entry-2200','SSH-Tunnel-Discovery-7444'")
	} else {
		fmt.Println("  Remove-NetFirewallRule -DisplayName 'SSH-Tunnel-Control-7443','SSH-Tunnel-Entry-2200'")
	}
	fmt.Println()
}

func printEntryFirewallUpdate(entryPort int, newTargetIP string) {
	fmt.Println("[Updated Windows Firewall Rule for Port 2200 — Run in Administrator PowerShell]")
	fmt.Printf("  Set-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -RemoteAddress %s\n", newTargetIP)
	fmt.Printf("  # Or if rule does not exist yet:\n")
	fmt.Printf("  New-NetFirewallRule -DisplayName 'SSH-Tunnel-Entry-2200' -Direction Inbound -Action Allow -Protocol TCP -RemoteAddress %s -LocalPort %d\n", newTargetIP, entryPort)
}
