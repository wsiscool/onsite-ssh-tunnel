package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	"ssh-tunneling/internal/winconsole"
)

const (
	DefaultControlPort          = 7443
	DefaultEntryPort            = 2200
	DefaultDiscoveryPort        = 7444
	DefaultLocalSSHPort         = 2222
	DefaultLocalMySQLPort       = 13306
	DefaultLaptopSSHPort        = 22
	DefaultIdleTimeout          = 2 * time.Hour
	DefaultMaxConcurrentStreams = 32
	DefaultReservedSSHStreams   = 4
	DefaultMaxBandwidthMBPerSec = 20
)

// PortForward maps a local loopback port on the laptop to a remote port on Server B.
type PortForward struct {
	LocalPort  int `yaml:"local_port" json:"local_port"`
	TargetPort int `yaml:"target_port" json:"target_port"`
}

// RelayConfig holds non-secret configuration persisted for relay-server.exe.
// Ephemeral TLS certificates and pairing tokens are NEVER stored here.
type RelayConfig struct {
	ControlBind         string `yaml:"control_bind"`
	TargetIP            string `yaml:"target_ip"`
	EntryPort           int    `yaml:"entry_port"`
	AllowedTargetPorts  []int  `yaml:"allowed_target_ports"`
	IdleTimeout         string `yaml:"idle_timeout"`
	MaxConcurrentStream int    `yaml:"max_concurrent_streams"`
	ReservedSSHStreams  int    `yaml:"reserved_ssh_streams"`
	MaxBandwidthMBPerS  int    `yaml:"max_bandwidth_mb_per_sec"`
	DiscoveryEnabled    *bool  `yaml:"discovery_enabled"`
	DiscoveryPort       int    `yaml:"discovery_port"`
	AdminPublicKey      string `yaml:"admin_public_key"`
}

// LaptopConfig holds non-secret configuration persisted for standalone tunnel-laptop.exe.
// Pairing codes and resume credentials are NEVER stored here.
type LaptopConfig struct {
	RelayAddress string        `yaml:"relay_address"`
	Operator     string        `yaml:"operator"`
	LocalSSHPort int           `yaml:"local_ssh_port"`
	Forwards     []PortForward `yaml:"forwards"`
}

func boolPtr(v bool) *bool { return &v }

// DefaultRelayConfig returns defaults for relay-server.exe.
func DefaultRelayConfig() RelayConfig {
	return RelayConfig{
		EntryPort:           DefaultEntryPort,
		AllowedTargetPorts:  []int{22, 3306},
		IdleTimeout:         DefaultIdleTimeout.String(),
		MaxConcurrentStream: DefaultMaxConcurrentStreams,
		ReservedSSHStreams:  DefaultReservedSSHStreams,
		MaxBandwidthMBPerS:  DefaultMaxBandwidthMBPerSec,
		DiscoveryEnabled:    boolPtr(true),
		DiscoveryPort:       DefaultDiscoveryPort,
	}
}

// DefaultLaptopConfig returns defaults for tunnel-laptop.exe.
func DefaultLaptopConfig() LaptopConfig {
	return LaptopConfig{
		LocalSSHPort: DefaultLaptopSSHPort,
		Forwards: []PortForward{
			{LocalPort: DefaultLocalSSHPort, TargetPort: 22},
			{LocalPort: DefaultLocalMySQLPort, TargetPort: 3306},
		},
	}
}

// ParseIdleTimeout parses RelayConfig.IdleTimeout with fallback to DefaultIdleTimeout.
func (c RelayConfig) ParseIdleTimeout() (time.Duration, error) {
	if strings.TrimSpace(c.IdleTimeout) == "" {
		return DefaultIdleTimeout, nil
	}
	d, err := time.ParseDuration(c.IdleTimeout)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid idle_timeout %q", c.IdleTimeout)
	}
	return d, nil
}

// IsDiscoveryEnabled returns true when discovery_enabled is unset or true.
func (c RelayConfig) IsDiscoveryEnabled() bool {
	if c.DiscoveryEnabled == nil {
		return true
	}
	return *c.DiscoveryEnabled
}

// EffectiveAdminPublicKey returns config.yaml override if present, else the build-time key.
func (c RelayConfig) EffectiveAdminPublicKey(buildTimeKey string) string {
	if k := strings.TrimSpace(c.AdminPublicKey); k != "" {
		return k
	}
	return strings.TrimSpace(buildTimeKey)
}

// LoadRelayConfig loads RelayConfig from path, applying defaults for omitted fields.
func LoadRelayConfig(path string) (RelayConfig, bool, error) {
	cfg := DefaultRelayConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, false, nil
		}
		return cfg, false, fmt.Errorf("read relay config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, true, fmt.Errorf("parse relay config: %w", err)
	}
	if cfg.EntryPort <= 0 {
		cfg.EntryPort = DefaultEntryPort
	}
	if len(cfg.AllowedTargetPorts) == 0 {
		cfg.AllowedTargetPorts = []int{22, 3306}
	}
	if strings.TrimSpace(cfg.IdleTimeout) == "" {
		cfg.IdleTimeout = DefaultIdleTimeout.String()
	}
	if cfg.MaxConcurrentStream <= 0 {
		cfg.MaxConcurrentStream = DefaultMaxConcurrentStreams
	}
	if cfg.ReservedSSHStreams <= 0 || cfg.ReservedSSHStreams >= cfg.MaxConcurrentStream {
		cfg.ReservedSSHStreams = DefaultReservedSSHStreams
	}
	if cfg.MaxBandwidthMBPerS < 0 {
		cfg.MaxBandwidthMBPerS = DefaultMaxBandwidthMBPerSec
	}
	if cfg.DiscoveryPort <= 0 {
		cfg.DiscoveryPort = DefaultDiscoveryPort
	}
	if cfg.DiscoveryEnabled == nil {
		cfg.DiscoveryEnabled = boolPtr(true)
	}
	return cfg, true, nil
}

// SaveRelayConfig atomically saves RelayConfig to path.
func SaveRelayConfig(path string, cfg RelayConfig) error {
	return writeYAMLAtomic(path, cfg)
}

// LoadLaptopConfig loads LaptopConfig from path, applying defaults.
func LoadLaptopConfig(path string) (LaptopConfig, bool, error) {
	cfg := DefaultLaptopConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, false, nil
		}
		return cfg, false, fmt.Errorf("read laptop config: %w", err)
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, true, fmt.Errorf("parse laptop config: %w", err)
	}
	if cfg.LocalSSHPort <= 0 {
		cfg.LocalSSHPort = DefaultLaptopSSHPort
	}
	if len(cfg.Forwards) == 0 {
		cfg.Forwards = DefaultLaptopConfig().Forwards
	}
	return cfg, true, nil
}

// SaveLaptopConfig atomically saves LaptopConfig (never containing pairing codes).
func SaveLaptopConfig(path string, cfg LaptopConfig) error {
	return writeYAMLAtomic(path, cfg)
}

func writeYAMLAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}

// RouteResolver resolves which local IPv4 address routes to a given target IP.
type RouteResolver func(targetIP string) (string, error)

// ParseHostPort ensures control_bind has a valid IPv4 host and port.
func ParseControlBind(bind string) (string, int, error) {
	bind = strings.TrimSpace(bind)
	if bind == "" {
		return "", 0, errors.New("control_bind is empty")
	}
	host, portStr, err := net.SplitHostPort(bind)
	if err != nil {
		// Allow bare IPv4 and default to 7443.
		if ip := net.ParseIP(bind); ip != nil && ip.To4() != nil {
			return ip.To4().String(), DefaultControlPort, nil
		}
		return "", 0, fmt.Errorf("invalid control_bind %q: %w", bind, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return "", 0, fmt.Errorf("control_bind host %q must be an IPv4 address", host)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("invalid control_bind port %q", portStr)
	}
	return ip.To4().String(), port, nil
}

// ValidateControlBind verifies control_bind is not 0.0.0.0 and exists on a local interface.
func ValidateControlBind(bind string, ifaces []winconsole.NetInterface) (string, int, winconsole.NetInterface, error) {
	ip, port, err := ParseControlBind(bind)
	if err != nil {
		return "", 0, winconsole.NetInterface{}, err
	}
	if ip == "0.0.0.0" {
		return "", 0, winconsole.NetInterface{}, errors.New("control_bind 0.0.0.0 is forbidden; select a specific direct-link IPv4 interface")
	}
	iface, ok := winconsole.InterfaceForIP(ifaces, ip)
	if !ok {
		return "", 0, winconsole.NetInterface{}, fmt.Errorf("control_bind IP %s does not exist on any active local interface", ip)
	}
	return ip, port, iface, nil
}

// ValidateTargetIP validates that targetIP is a valid non-loopback IPv4, not owned by Server A,
// and not routed via the same NIC as controlBindIface.
func ValidateTargetIP(targetIP string, allLocalIPs []string, ifaces []winconsole.NetInterface, controlBindIface winconsole.NetInterface, resolveRoute RouteResolver) error {
	targetIP = strings.TrimSpace(targetIP)
	ip := net.ParseIP(targetIP)
	if ip == nil || ip.To4() == nil {
		return fmt.Errorf("target_ip %q must be a valid IPv4 address", targetIP)
	}
	v4 := ip.To4()
	if v4.IsLoopback() || v4.IsUnspecified() {
		return fmt.Errorf("target_ip %s cannot be a loopback or unspecified address", targetIP)
	}
	for _, local := range allLocalIPs {
		if local == v4.String() {
			return fmt.Errorf("target_ip %s cannot be one of Server A's own IP addresses", targetIP)
		}
	}
	if resolveRoute != nil && controlBindIface.IP != "" {
		routeSrcIP, err := resolveRoute(v4.String())
		if err == nil && routeSrcIP != "" {
			if routeSrcIP == controlBindIface.IP {
				return fmt.Errorf("target_ip %s routes through control_bind NIC (%s / %s); choose the laptop-facing NIC for control_bind or verify target_ip", v4.String(), controlBindIface.Name, controlBindIface.IP)
			}
			if routeIface, ok := winconsole.InterfaceForIP(ifaces, routeSrcIP); ok && routeIface.Index == controlBindIface.Index && controlBindIface.Index != 0 {
				return fmt.Errorf("target_ip %s routes through the same NIC (%s) as control_bind; choose the laptop-facing NIC for control_bind", v4.String(), controlBindIface.Name)
			}
		}
	}
	return nil
}

// PromptControlBind interactively ensures a valid direct-link control_bind IPv4 is selected.
// If currentBind is valid and forceSelect is false, it allows confirming with Enter or entering a new selection.
func PromptControlBind(r io.Reader, w io.Writer, currentBind string, ifaces []winconsole.NetInterface) (string, winconsole.NetInterface, error) {
	return promptControlBindWithScanner(bufio.NewScanner(r), w, currentBind, ifaces, false)
}

func promptControlBindWithScanner(scanner *bufio.Scanner, w io.Writer, currentBind string, ifaces []winconsole.NetInterface, forceSelect bool) (string, winconsole.NetInterface, error) {
	if len(ifaces) == 0 {
		return "", winconsole.NetInterface{}, errors.New("no active non-loopback IPv4 interfaces available on Server A")
	}
	var validDefault string
	var validDefaultIface winconsole.NetInterface
	if ip, port, iface, err := ValidateControlBind(currentBind, ifaces); err == nil {
		validDefault = fmt.Sprintf("%s:%d", ip, port)
		validDefaultIface = iface
	} else if strings.TrimSpace(currentBind) != "" {
		fmt.Fprintf(w, "Saved control_bind %q is invalid: %v\n", currentBind, err)
	}

	fmt.Fprintln(w, "Select the direct-link (laptop-facing) IPv4 interface for control_bind:")
	for i, iface := range ifaces {
		fmt.Fprintf(w, "  [%d] %s  (%s)\n", i+1, iface.IP, iface.Name)
	}
	for {
		if validDefault != "" && !forceSelect {
			fmt.Fprintf(w, "Enter interface number [1-%d], IP:port, or Enter to keep [%s]: ", len(ifaces), validDefault)
		} else {
			fmt.Fprintf(w, "Enter interface number [1-%d] or IP:port: ", len(ifaces))
		}
		if !scanner.Scan() {
			return "", winconsole.NetInterface{}, errors.New("no valid control_bind selected (EOF)")
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" && validDefault != "" && !forceSelect {
			return validDefault, validDefaultIface, nil
		}
		if idx, err := strconv.Atoi(input); err == nil && idx >= 1 && idx <= len(ifaces) {
			chosen := ifaces[idx-1]
			return fmt.Sprintf("%s:%d", chosen.IP, DefaultControlPort), chosen, nil
		}
		if ip, port, iface, err := ValidateControlBind(input, ifaces); err == nil {
			return fmt.Sprintf("%s:%d", ip, port), iface, nil
		} else {
			fmt.Fprintf(w, "Invalid selection: %v\n", err)
		}
	}
}

// PromptStartupControlAndTarget prompts for control_bind (allowing change of saved value)
// and mandatory target_ip confirmation; if target_ip routes via control_bind's NIC,
// it allows re-selecting control_bind and re-confirming target_ip.
func PromptStartupControlAndTarget(r io.Reader, w io.Writer, savedBind, savedTarget string, allLocalIPs []string, ifaces []winconsole.NetInterface, resolveRoute RouteResolver) (string, winconsole.NetInterface, string, error) {
	scanner := bufio.NewScanner(r)
	curBind := savedBind
	curTarget := savedTarget
	forceSelectBind := false

	for {
		controlBind, controlIface, err := promptControlBindWithScanner(scanner, w, curBind, ifaces, forceSelectBind)
		if err != nil {
			return "", winconsole.NetInterface{}, "", err
		}
		curBind = controlBind
		forceSelectBind = false

		for {
			if strings.TrimSpace(curTarget) != "" {
				fmt.Fprintf(w, "Confirm target_ip (Server B IPv4) [%s] (Enter to confirm, or 'c' to re-select control_bind): ", curTarget)
			} else {
				fmt.Fprint(w, "Enter target_ip (Server B IPv4, or 'c' to re-select control_bind): ")
			}
			if !scanner.Scan() {
				return "", winconsole.NetInterface{}, "", errors.New("target_ip confirmation aborted (EOF)")
			}
			input := strings.TrimSpace(scanner.Text())
			if strings.EqualFold(input, "c") {
				forceSelectBind = true
				break
			}
			if input == "" {
				input = strings.TrimSpace(curTarget)
			}
			if err := ValidateTargetIP(input, allLocalIPs, ifaces, controlIface, resolveRoute); err != nil {
				fmt.Fprintf(w, "Invalid target_ip: %v\n", err)
				if strings.Contains(err.Error(), "routes through") {
					curTarget = input
					fmt.Fprintln(w, "Hint: enter 'c' to re-select control_bind to the laptop-facing NIC, or enter a different target_ip.")
				}
				continue
			}
			return controlBind, controlIface, input, nil
		}
	}
}

// PromptTargetIP always prompts the operator to confirm or enter target_ip (never skipped).
func PromptTargetIP(r io.Reader, w io.Writer, defaultIP string, allLocalIPs []string, ifaces []winconsole.NetInterface, controlIface winconsole.NetInterface, resolveRoute RouteResolver) (string, error) {
	scanner := bufio.NewScanner(r)
	for {
		if strings.TrimSpace(defaultIP) != "" {
			fmt.Fprintf(w, "Confirm target_ip (Server B IPv4) [%s] (Enter to confirm): ", defaultIP)
		} else {
			fmt.Fprint(w, "Enter target_ip (Server B IPv4): ")
		}
		if !scanner.Scan() {
			return "", errors.New("target_ip confirmation aborted (EOF)")
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			input = strings.TrimSpace(defaultIP)
		}
		if err := ValidateTargetIP(input, allLocalIPs, ifaces, controlIface, resolveRoute); err != nil {
			fmt.Fprintf(w, "Invalid target_ip: %v\n", err)
			continue
		}
		return input, nil
	}
}
