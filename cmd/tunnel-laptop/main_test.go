package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ssh-tunneling/internal/protocol"
)

func TestStdioRPCStatusAndShutdownCleanExit(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "tunnel-laptop.exe")
	build := exec.Command("go", "build", "-o", exe, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}

	stateFile := filepath.Join(t.TempDir(), "current-target.json")
	cmd := exec.Command(exe, "--stdio-rpc", "--state-file", stateFile)
	input := `{"id":"1","method":"status"}` + "\n" + `{"id":"2","method":"shutdown"}` + "\n"
	cmd.Stdin = strings.NewReader(input)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		t.Fatalf("tunnel-laptop --stdio-rpc failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected at least 2 JSON responses, got:\n%s", stdout.String())
	}
	var ev1, ev2 protocol.RPCEvent
	if err := json.Unmarshal([]byte(lines[0]), &ev1); err != nil || !ev1.OK || ev1.Status != "offline" {
		t.Fatalf("unexpected status response: %s (err=%v)", lines[0], err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &ev2); err != nil || !ev2.OK {
		t.Fatalf("unexpected shutdown response: %s (err=%v)", lines[1], err)
	}
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("expected no leftover state file, err=%v", err)
	}
}

func TestStdioRPCConnectErrorsReturnExplicitOKFalse(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "tunnel-laptop.exe")
	build := exec.Command("go", "build", "-o", exe, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}

	// Occupy two ports to simulate 2222 and 13306 occupied.
	lnSSH, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ssh mock: %v", err)
	}
	defer lnSSH.Close()
	lnMySQL, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mysql mock: %v", err)
	}
	defer lnMySQL.Close()

	freeLn, _ := net.Listen("tcp4", "127.0.0.1:0")
	freeP := freeLn.Addr().(*net.TCPAddr).Port
	_ = freeLn.Close()

	_, sum, _ := protocol.GenerateEphemeralCert()
	tok, _ := protocol.GenerateRandomToken()
	validCode, _ := protocol.FormatPairingCode(tok, sum)

	cases := []struct {
		name string
		cmd  string
	}{
		{
			name: "bad pairing code",
			cmd:  `{"id":"1","method":"connect","relay_address":"127.0.0.1:7443","pairing_code":"BAD"}`,
		},
		{
			name: "first forward port (2222) occupied",
			cmd:  fmt.Sprintf(`{"id":"1","method":"connect","relay_address":"127.0.0.1:7443","pairing_code":%q,"forwards":[{"local_port":%d,"target_port":22},{"local_port":%d,"target_port":3306}]}`, validCode, lnSSH.Addr().(*net.TCPAddr).Port, freeP),
		},
		{
			name: "second forward port (13306) occupied",
			cmd:  fmt.Sprintf(`{"id":"1","method":"connect","relay_address":"127.0.0.1:7443","pairing_code":%q,"forwards":[{"local_port":%d,"target_port":22},{"local_port":%d,"target_port":3306}]}`, validCode, freeP, lnMySQL.Addr().(*net.TCPAddr).Port),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateFile := filepath.Join(t.TempDir(), "current-target.json")
			cmd := exec.Command(exe, "--stdio-rpc", "--state-file", stateFile)
			cmd.Stdin = strings.NewReader(tc.cmd + "\n" + `{"id":"2","method":"shutdown"}` + "\n")
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if err := cmd.Run(); err != nil {
				t.Fatalf("run failed: %v", err)
			}
			firstLine := strings.Split(strings.TrimSpace(stdout.String()), "\n")[0]
			if !strings.Contains(firstLine, `"ok":false`) {
				t.Fatalf("expected \"ok\":false in response, got: %s", firstLine)
			}
		})
	}
}
