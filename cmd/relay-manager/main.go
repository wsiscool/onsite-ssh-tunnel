package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ssh-tunneling/internal/config"
	"ssh-tunneling/internal/discovery"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "keygen" {
		runKeygen(os.Args[2:])
		return
	}
	if len(os.Args) == 1 {
		runInteractive()
		return
	}
	runScan(os.Args[1:])
}

func resolveDefaultKeyFile(exeDir, envKeyPath, fallbackPath string) string {
	candidates := []string{}
	if exeDir != "" {
		candidates = append(candidates, filepath.Join(exeDir, "admin-ed25519.key"))
	}
	if s := strings.TrimSpace(envKeyPath); s != "" {
		candidates = append(candidates, s)
	}
	if fallbackPath != "" {
		candidates = append(candidates, fallbackPath)
	}
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func autoLocateKeyFile() string {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	return resolveDefaultKeyFile(exeDir, os.Getenv("SSH_TUNNEL_ADMIN_KEY_FILE"), `C:\secure\admin-ed25519.key`)
}

func runInteractive() {
	fmt.Println("=== 现场中转服务器盘点工具 / Relay Server Read-Only Scanner ===")
	keyPath := autoLocateKeyFile()
	if keyPath == "" {
		fmt.Fprintln(os.Stderr, "\n未找到管理员私钥 / Admin private key not found.")
		fmt.Fprintln(os.Stderr, "请将 admin-ed25519.key 放在本程序同目录或 C:\\secure\\admin-ed25519.key")
		fmt.Fprint(os.Stderr, "按回车退出 / Press Enter to exit...")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(1)
	}

	priv, err := discovery.LoadPrivateKeyFile(keyPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "\n加载私钥失败 / Failed to load key (%s): %v\n", keyPath, err)
		fmt.Fprint(os.Stderr, "按回车退出 / Press Enter to exit...")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		os.Exit(1)
	}

	fmt.Printf("已加载私钥 / Key loaded: %s\n", keyPath)

	doScan := func(cidr string, targets []string) {
		mode := "同网段广播 / Subnet broadcast"
		if cidr != "" {
			mode = "网段扫描 / CIDR " + cidr
		} else if len(targets) > 0 {
			mode = "指定 IP / Targets " + strings.Join(targets, ",")
		}
		fmt.Printf("\n[%s] 正在扫描 / Scanning (%s)...\n", time.Now().Format("15:04:05"), mode)
		items, err := discovery.Scan(context.Background(), discovery.ScanOptions{
			PrivateKey: priv,
			Port:       config.DefaultDiscoveryPort,
			Targets:    targets,
			CIDR:       cidr,
			RatePerSec: 50,
			Timeout:    2 * time.Second,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "扫描失败 / Scan failed: %v\n", err)
			return
		}
		discovery.FormatTable(os.Stdout, items)
		fmt.Printf("共发现 %d 台在线中转服务器 / Found %d active relay server(s).\n", len(items), len(items))
	}

	// Auto-scan immediately on launch.
	doScan("", nil)

	scanner := bufio.NewScanner(os.Stdin)
	for {
		fmt.Println("\n操作 / Actions: [回车] 重新广播扫描 | 输入网段(如 192.168.32.0/24) 或 IP(逗号分隔) | [q] 退出")
		fmt.Print("> ")
		if !scanner.Scan() {
			return
		}
		input := strings.TrimSpace(scanner.Text())
		switch strings.ToLower(input) {
		case "":
			doScan("", nil)
		case "q", "quit", "exit":
			return
		default:
			if strings.Contains(input, "/") {
				doScan(input, nil)
			} else {
				var targets []string
				for _, part := range strings.Split(input, ",") {
					if s := strings.TrimSpace(part); s != "" {
						targets = append(targets, s)
					}
				}
				doScan("", targets)
			}
		}
	}
}

func runKeygen(args []string) {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	outFile := fs.String("out", "admin-ed25519.key", "output path for Ed25519 private key file")
	_ = fs.Parse(args)

	pub, priv, err := discovery.GenerateKeyPair()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if err := writeKeyFileExclusive(*outFile, priv+"\n"); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing private key to %s: %v\n", *outFile, err)
		os.Exit(1)
	}
	fmt.Printf("Private key saved to: %s (keep private; never commit to Git or share)\n", *outFile)
	fmt.Printf("Admin Public Key (pass to build.ps1 -AdminPublicKey or relay-server config.yaml):\n%s\n", pub)
}

func writeKeyFileExclusive(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(content)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func runScan(args []string) {
	fs := flag.NewFlagSet("relay-manager", flag.ExitOnError)
	keyFile := fs.String("key-file", "", "path to administrator Ed25519 private key file (auto-detected if omitted)")
	port := fs.Int("port", config.DefaultDiscoveryPort, "UDP discovery port")
	targetsStr := fs.String("targets", "", "comma-separated target IPv4 addresses")
	cidr := fs.String("cidr", "", "IPv4 CIDR range for rate-limited scan (e.g. 10.10.2.0/24)")
	rate := fs.Int("rate", 50, "maximum probe packets per second")
	timeout := fs.Duration("timeout", 2*time.Second, "response wait timeout")
	_ = fs.Parse(args)

	resolvedKey := strings.TrimSpace(*keyFile)
	if resolvedKey == "" {
		resolvedKey = autoLocateKeyFile()
	}
	if resolvedKey == "" {
		fmt.Fprintln(os.Stderr, "Error: --key-file is required (or place admin-ed25519.key next to relay-manager.exe or at C:\\secure\\admin-ed25519.key).")
		fs.Usage()
		os.Exit(2)
	}
	priv, err := discovery.LoadPrivateKeyFile(resolvedKey)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	var targets []string
	if strings.TrimSpace(*targetsStr) != "" {
		for _, part := range strings.Split(*targetsStr, ",") {
			if s := strings.TrimSpace(part); s != "" {
				targets = append(targets, s)
			}
		}
	}

	items, err := discovery.Scan(context.Background(), discovery.ScanOptions{
		PrivateKey: priv,
		Port:       *port,
		Targets:    targets,
		CIDR:       *cidr,
		RatePerSec: *rate,
		Timeout:    *timeout,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Scan failed: %v\n", err)
		os.Exit(1)
	}
	discovery.FormatTable(os.Stdout, items)
}
