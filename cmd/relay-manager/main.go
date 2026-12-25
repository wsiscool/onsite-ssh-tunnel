package main

import (
	"context"
	"flag"
	"fmt"
	"os"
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
	runScan(os.Args[1:])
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
	keyFile := fs.String("key-file", "", "path to administrator Ed25519 private key file (required)")
	port := fs.Int("port", config.DefaultDiscoveryPort, "UDP discovery port")
	targetsStr := fs.String("targets", "", "comma-separated target IPv4 addresses")
	cidr := fs.String("cidr", "", "IPv4 CIDR range for rate-limited scan (e.g. 10.10.2.0/24)")
	rate := fs.Int("rate", 50, "maximum probe packets per second")
	timeout := fs.Duration("timeout", 2*time.Second, "response wait timeout")
	_ = fs.Parse(args)

	if strings.TrimSpace(*keyFile) == "" {
		fmt.Fprintln(os.Stderr, "Error: --key-file is required. Run `relay-manager keygen` to generate an Ed25519 key pair.")
		fs.Usage()
		os.Exit(2)
	}
	priv, err := discovery.LoadPrivateKeyFile(*keyFile)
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
