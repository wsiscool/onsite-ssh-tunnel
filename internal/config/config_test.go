package config

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"ssh-tunneling/internal/winconsole"
)

func TestRelayConfigLoadSaveAndPublicKeyOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg, exists, err := LoadRelayConfig(path)
	if err != nil || exists {
		t.Fatalf("expected missing default config, got exists=%v err=%v", exists, err)
	}
	if cfg.EntryPort != 2200 || cfg.RDPEntryPort != 0 || cfg.MaxConcurrentStream != 32 || cfg.ReservedSSHStreams != 4 || cfg.MaxBandwidthMBPerS != 20 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if len(cfg.AllowedTargetPorts) != 2 || cfg.AllowedTargetPorts[0] != 22 || cfg.AllowedTargetPorts[1] != 3306 {
		t.Fatalf("AllowedTargetPorts default must remain [22 3306], got %v", cfg.AllowedTargetPorts)
	}
	if d, err := cfg.ParseIdleTimeout(); err != nil || d != DefaultIdleTimeout {
		t.Fatalf("unexpected idle timeout: %v %v", d, err)
	}
	if got := cfg.EffectiveAdminPublicKey("build-key-pub"); got != "build-key-pub" {
		t.Fatalf("expected build-time key fallback, got %q", got)
	}

	cfg.ControlBind = "192.168.5.107:7443"
	cfg.TargetIP = "10.10.2.88"
	cfg.AdminPublicKey = "config-override-pub"
	if err := SaveRelayConfig(path, cfg); err != nil {
		t.Fatalf("SaveRelayConfig: %v", err)
	}

	loaded, exists, err := LoadRelayConfig(path)
	if err != nil || !exists {
		t.Fatalf("LoadRelayConfig failed: exists=%v err=%v", exists, err)
	}
	if loaded.TargetIP != "10.10.2.88" || loaded.EffectiveAdminPublicKey("build-key-pub") != "config-override-pub" {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
}

func TestLaptopConfigNeverPersistsPairingCode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	cfg := DefaultLaptopConfig()
	cfg.RelayAddress = "192.168.5.107:7443"
	cfg.Operator = "zhangsan"
	if err := SaveLaptopConfig(path, cfg); err != nil {
		t.Fatalf("SaveLaptopConfig: %v", err)
	}
	loaded, exists, err := LoadLaptopConfig(path)
	if err != nil || !exists {
		t.Fatalf("LoadLaptopConfig: exists=%v err=%v", exists, err)
	}
	if loaded.Operator != "zhangsan" || len(loaded.Forwards) != 2 {
		t.Fatalf("unexpected laptop config: %+v", loaded)
	}
}

func TestValidateControlBindAndTargetIPNICSeparation(t *testing.T) {
	ifaces := []winconsole.NetInterface{
		{Index: 1, Name: "Ethernet-Direct", IP: "192.168.5.107"},
		{Index: 2, Name: "Ethernet-LAN", IP: "10.10.2.15"},
	}
	allLocal := []string{"127.0.0.1", "192.168.5.107", "10.10.2.15"}

	if _, _, _, err := ValidateControlBind("0.0.0.0:7443", ifaces); err == nil {
		t.Fatal("expected 0.0.0.0 control_bind to be rejected")
	}
	if _, _, _, err := ValidateControlBind("192.168.99.99:7443", ifaces); err == nil {
		t.Fatal("expected nonexistent NIC IP to be rejected")
	}
	_, _, directIface, err := ValidateControlBind("192.168.5.107:7443", ifaces)
	if err != nil {
		t.Fatalf("expected valid direct-link control_bind, got %v", err)
	}

	routeToLAN := func(ip string) (string, error) {
		if strings.HasPrefix(ip, "10.10.") {
			return "10.10.2.15", nil
		}
		return "192.168.5.107", nil
	}

	if err := ValidateTargetIP("127.0.0.1", allLocal, ifaces, directIface, routeToLAN); err == nil {
		t.Fatal("expected loopback target_ip to be rejected")
	}
	if err := ValidateTargetIP("10.10.2.15", allLocal, ifaces, directIface, routeToLAN); err == nil {
		t.Fatal("expected Server A own IP to be rejected")
	}
	if err := ValidateTargetIP("192.168.5.20", allLocal, ifaces, directIface, routeToLAN); err == nil {
		t.Fatal("expected target_ip routed via control_bind NIC to be rejected")
	}
	if err := ValidateTargetIP("10.10.2.88", allLocal, ifaces, directIface, routeToLAN); err != nil {
		t.Fatalf("expected valid target_ip on separate NIC, got %v", err)
	}
}

func TestPromptTargetIPRequiresConfirmation(t *testing.T) {
	ifaces := []winconsole.NetInterface{
		{Index: 1, Name: "Direct", IP: "192.168.5.107"},
		{Index: 2, Name: "LAN", IP: "10.10.2.15"},
	}
	allLocal := []string{"127.0.0.1", "192.168.5.107", "10.10.2.15"}
	route := func(string) (string, error) { return "10.10.2.15", nil }

	var out bytes.Buffer
	got, err := PromptTargetIP(strings.NewReader("\n"), &out, "10.10.2.88", allLocal, ifaces, ifaces[0], route)
	if err != nil || got != "10.10.2.88" {
		t.Fatalf("expected Enter to confirm default 10.10.2.88, got %q err=%v", got, err)
	}
}

func TestPromptStartupControlAndTargetRechooseOnConflict(t *testing.T) {
	ifaces := []winconsole.NetInterface{
		{Index: 3, Name: "Meta", IP: "198.18.0.1"},
		{Index: 1, Name: "Direct", IP: "192.168.5.107"},
		{Index: 2, Name: "LAN", IP: "10.10.2.15"},
	}
	allLocal := []string{"127.0.0.1", "192.168.5.107", "10.10.2.15", "198.18.0.1"}
	route := func(ip string) (string, error) {
		if strings.HasPrefix(ip, "10.10.") {
			return "10.10.2.15", nil
		}
		return "192.168.5.107", nil
	}

	// 1. User enters invalid target_ip "127.0.0.1" (must NOT become next default), then enters valid "10.10.2.88".
	// 2. Saved control_bind was mistakenly LAN (10.10.2.15:7443) -> automatically rejected, forces NIC re-selection.
	// 3. User tries picking '2' (LAN 10.10.2.15) -> rejected immediately -> picks '1' (Direct 192.168.5.107) -> succeeds!
	input := "127.0.0.1\n10.10.2.88\n2\n1\n"
	var out bytes.Buffer
	bind, iface, target, err := PromptStartupControlAndTarget(strings.NewReader(input), &out, "10.10.2.15:7443", "", allLocal, ifaces, route)
	if err != nil {
		t.Fatalf("PromptStartupControlAndTarget failed: %v\noutput:\n%s", err, out.String())
	}
	if bind != "192.168.5.107:7443" || iface.IP != "192.168.5.107" || target != "10.10.2.88" {
		t.Fatalf("unexpected result: bind=%s iface=%s target=%s", bind, iface.IP, target)
	}
	output := out.String()
	if !strings.Contains(output, "去往目标机的网卡，不要选") {
		t.Fatalf("expected target-routing NIC warning annotation in output:\n%s", output)
	}
	if !strings.Contains(output, "[虚拟网卡 / Virtual]") {
		t.Fatalf("expected virtual NIC annotation for Meta in output:\n%s", output)
	}
	if strings.Contains(output, "[127.0.0.1]") {
		t.Fatalf("invalid target_ip must never be offered as default:\n%s", output)
	}
}
