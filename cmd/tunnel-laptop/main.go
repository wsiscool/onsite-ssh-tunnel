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

func main() {
	stdioRPC := flag.Bool("stdio-rpc", false, "run in JSON-RPC mode over stdin/stdout (for Orca plugin hosting)")
	cfgPathFlag := flag.String("config", "", "path to config.yaml (standalone mode)")
	statePathFlag := flag.String("state-file", "", "override current-target.json path")
	flag.Parse()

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
				RelayAddress: cmd.RelayAddress,
				PairingCode:  cmd.PairingCode,
				Operator:     cmd.Operator,
				LocalSSHPort: cmd.LocalSSHPort,
				Forwards:     fwds,
				StateWriter:  routing.NewStateWriter(statePath),
				OnEvent:      emit,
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
	fmt.Println("=== SSH-Tunnel Laptop Client (Standalone) ===")
	fmt.Println("Tip: If you use the Orca plugin, close this window and place tunnel-laptop.exe into")
	fmt.Printf("     %%USERPROFILE%%\\.ssh-tunnel\\bin\\ — do NOT run it manually.\n")
	fmt.Println()

	if strings.TrimSpace(cfg.RelayAddress) == "" {
		fmt.Print("Enter Server A direct-link address (e.g. 192.168.5.107:7443): ")
		if !reader.Scan() {
			return
		}
		cfg.RelayAddress = strings.TrimSpace(reader.Text())
	} else {
		fmt.Printf("Server A direct-link address [%s] (Enter to keep): ", cfg.RelayAddress)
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
		fmt.Print("Enter operator name (optional, saved in config.yaml): ")
		if reader.Scan() {
			cfg.Operator = strings.TrimSpace(reader.Text())
		}
	}
	// Persist only non-secret settings (NEVER pairing code).
	_ = config.SaveLaptopConfig(cfgPath, cfg)

	fmt.Print("Enter ephemeral pairing code (WD-XXXX-...): ")
	if !reader.Scan() {
		return
	}
	pairingCode := strings.TrimSpace(reader.Text())

	client, err := tunnel.NewLaptopClient(tunnel.LaptopOptions{
		RelayAddress: cfg.RelayAddress,
		PairingCode:  pairingCode,
		Operator:     cfg.Operator,
		LocalSSHPort: cfg.LocalSSHPort,
		Forwards:     cfg.Forwards,
		StateWriter:  routing.NewStateWriter(statePath),
		OnEvent: func(ev protocol.RPCEvent) {
			switch ev.Type {
			case "state":
				if ev.Error != "" {
					log.Printf("[laptop] status=%s code=%s err=%s", ev.Status, ev.Code, ev.Error)
				} else {
					log.Printf("[laptop] status=%s target_ip=%s (read-only; switch on Server A)", ev.Status, ev.TargetIP)
				}
			case "target_changed":
				log.Printf("[laptop] target changed by Server A -> %s", ev.TargetIP)
			}
		},
	})
	if err != nil {
		log.Fatalf("Invalid settings: %v", err)
	}
	if err := client.Start(); err != nil {
		log.Fatalf("Failed to start laptop client: %v", err)
	}
	defer client.Stop()

	fmt.Println("Mapped local loopback ports:")
	for _, f := range cfg.Forwards {
		fmt.Printf("  127.0.0.1:%d -> Server B:%d\n", f.LocalPort, f.TargetPort)
	}
	fmt.Println("Commands: status | help | quit  (target_ip is read-only; switch on Server A)")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	doneCh := make(chan struct{})

	go func() {
		defer close(doneCh)
		for reader.Scan() {
			switch strings.ToLower(strings.TrimSpace(reader.Text())) {
			case "":
			case "status":
				st, target, relayIP := client.Status()
				fmt.Printf("status=%s target_ip=%s relay_ip=%s\n", st, target, relayIP)
			case "help":
				fmt.Println("Commands: status | help | quit")
			case "quit", "exit":
				return
			default:
				fmt.Println("Unknown command. Type 'help'.")
			}
		}
	}()

	select {
	case <-sigCh:
		log.Println("Shutting down on signal...")
	case <-doneCh:
	}
}
