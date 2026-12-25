package discovery

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEd25519DiscoveryResponderAndScanner(t *testing.T) {
	pubB64, privB64, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	_, wrongPrivB64, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair #2: %v", err)
	}

	keyPath := filepath.Join(t.TempDir(), "admin.key")
	if err := os.WriteFile(keyPath, []byte(privB64), 0o600); err != nil {
		t.Fatalf("WriteFile key: %v", err)
	}
	priv, err := LoadPrivateKeyFile(keyPath)
	if err != nil {
		t.Fatalf("LoadPrivateKeyFile: %v", err)
	}
	wrongRaw, _ := base64.StdEncoding.DecodeString(wrongPrivB64)
	wrongPriv := ed25519.PrivateKey(wrongRaw)

	var logs []string
	resp, err := NewResponder(pubB64, func() DiscoverResponse {
		return DiscoverResponse{
			Hostname:     "LINE03-SRV-A",
			LANIP:        "10.10.2.15",
			Operator:     "zhangsan",
			EntryPort:    2200,
			UptimeSec:    5040,
			LaptopOnline: true,
			ActiveTarget: "10.10.2.88",
		}
	}, func(format string, args ...any) {
		logs = append(logs, format)
	})
	if err != nil {
		t.Fatalf("NewResponder: %v", err)
	}
	if err := resp.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("resp.Start: %v", err)
	}
	defer resp.Close()

	port := resp.conn.LocalAddr().(*net.UDPAddr).Port

	// 1. Valid Ed25519 key discovers the relay.
	items, err := Scan(context.Background(), ScanOptions{
		PrivateKey: priv,
		Port:       port,
		Targets:    []string{"127.0.0.1"},
		RatePerSec: 100,
		Timeout:    300 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("Scan valid key: %v", err)
	}
	if len(items) != 1 || items[0].Hostname != "LINE03-SRV-A" || items[0].ActiveTarget != "10.10.2.88" {
		t.Fatalf("unexpected scan result: %+v", items)
	}

	// 2. Wrong Ed25519 key gets zero response.
	badItems, err := Scan(context.Background(), ScanOptions{
		PrivateKey: wrongPriv,
		Port:       port,
		Targets:    []string{"127.0.0.1"},
		Timeout:    200 * time.Millisecond,
	})
	if err != nil || len(badItems) != 0 {
		t.Fatalf("expected 0 results for wrong key, got %+v err=%v", badItems, err)
	}

	// 3. Replayed nonce is ignored.
	probe, _ := BuildSignedProbe(priv, time.Now().UTC())
	remote := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}
	if !resp.verifyAndConsume(probe, remote) {
		t.Fatal("expected first use of probe to succeed")
	}
	if resp.verifyAndConsume(probe, remote) {
		t.Fatal("expected replayed nonce to be rejected")
	}

	// 4. Clock skew > 5m is rejected and logged locally.
	skewProbe, _ := BuildSignedProbe(priv, time.Now().UTC().Add(-10*time.Minute))
	if resp.verifyAndConsume(skewProbe, remote) {
		t.Fatal("expected >5m skewed probe to be rejected")
	}
	if len(logs) == 0 {
		t.Fatal("expected local log entry on excessive clock skew")
	}

	// 5. Table rendering.
	var buf bytes.Buffer
	FormatTable(&buf, items)
	if !strings.Contains(buf.String(), "LINE03-SRV-A") || !strings.Contains(buf.String(), "1h24m") {
		t.Fatalf("unexpected table output:\n%s", buf.String())
	}
}
