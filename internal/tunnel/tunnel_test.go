package tunnel

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
	"ssh-tunneling/internal/config"
	"ssh-tunneling/internal/protocol"
	"ssh-tunneling/internal/routing"
	"ssh-tunneling/internal/winconsole"
)

func startEchoServer(t *testing.T, prefix string) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 1024)
				n, err := conn.Read(buf)
				if err != nil {
					return
				}
				_, _ = conn.Write(append([]byte(prefix), buf[:n]...))
			}(c)
		}
	}()
	return ln, ln.Addr().(*net.TCPAddr).Port
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

func waitForStatus(t *testing.T, c *LaptopClient, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, _, _ := c.Status()
		if st == want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	st, _, _ := c.Status()
	t.Fatalf("timed out waiting for status %q, got %q", want, st)
}

func TestEndToEndBidirectionalForwardingAndExclusiveBinding(t *testing.T) {
	laptopSSH, laptopSSHPort := startEchoServer(t, "LAPTOP-SSH:")
	defer laptopSSH.Close()
	serverBSFTP, serverBSFTPPort := startEchoServer(t, "SERVERB-SFTP:")
	defer serverBSFTP.Close()

	// Target controller set to 127.0.0.1 for loopback testing (bypassing validation via initial value).
	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)

	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:        "127.0.0.1:0",
		EntryAddr:          "127.0.0.1:0",
		AllowedTargetPorts: []int{serverBSFTPPort},
		TargetController:   targetCtrl,
		MaxStreams:         32,
		ReservedSSHStreams: 4,
		MaxBandwidthMBPerS: 20,
		HeartbeatInterval:  200 * time.Millisecond,
		HeartbeatTimeout:   400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	localFwdPort := freePort(t)
	statePath := filepath.Join(t.TempDir(), "current-target.json")
	client1, err := NewLaptopClient(LaptopOptions{
		RelayAddress:      relay.ControlAddr(),
		PairingCode:       relay.PairingCode(),
		Operator:          "alice",
		LocalSSHPort:      laptopSSHPort,
		Forwards:          []config.PortForward{{LocalPort: localFwdPort, TargetPort: serverBSFTPPort}},
		StateWriter:       routing.NewStateWriter(statePath),
		HeartbeatInterval: 200 * time.Millisecond,
		HeartbeatTimeout:  400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client1.Start(); err != nil {
		t.Fatalf("client1.Start: %v", err)
	}
	defer client1.Stop()
	waitForStatus(t, client1, routing.StatusOnline, 3*time.Second)

	// 1. Verify reverse SSH entry (Server B -> Server A entry -> Laptop SSH) with 2 concurrent sessions.
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, err := net.DialTimeout("tcp4", relay.EntryAddr(), 2*time.Second)
			if err != nil {
				t.Errorf("dial entry #%d: %v", idx, err)
				return
			}
			defer c.Close()
			msg := fmt.Sprintf("hello-%d", idx)
			_, _ = c.Write([]byte(msg))
			resp, _ := io.ReadAll(c)
			if string(resp) != "LAPTOP-SSH:"+msg {
				t.Errorf("reverse #%d got %q", idx, string(resp))
			}
		}(i)
	}
	wg.Wait()

	// 2. Verify forward port mapping (Laptop -> Server A -> Server B SFTP).
	fc, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", localFwdPort), 2*time.Second)
	if err != nil {
		t.Fatalf("dial local forward: %v", err)
	}
	_, _ = fc.Write([]byte("ping"))
	fresp, _ := io.ReadAll(fc)
	_ = fc.Close()
	if string(fresp) != "SERVERB-SFTP:ping" {
		t.Fatalf("forward got %q, want SERVERB-SFTP:ping", string(fresp))
	}

	// 3. Verify second laptop is rejected with "already bound" without disturbing client1 or counting auth failure.
	var c2Code string
	var c2Mu sync.Mutex
	client2, err := NewLaptopClient(LaptopOptions{
		RelayAddress: relay.ControlAddr(),
		PairingCode:  relay.PairingCode(),
		Operator:     "bob",
		LocalSSHPort: laptopSSHPort,
		Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: serverBSFTPPort}},
		OnEvent: func(ev protocol.RPCEvent) {
			if ev.Code != "" {
				c2Mu.Lock()
				c2Code = ev.Code
				c2Mu.Unlock()
			}
		},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient #2: %v", err)
	}
	if err := client2.Start(); err != nil {
		t.Fatalf("client2.Start: %v", err)
	}
	defer client2.Stop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c2Mu.Lock()
		got := c2Code
		c2Mu.Unlock()
		if got == protocol.AuthErrAlreadyBound {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	c2Mu.Lock()
	if c2Code != protocol.AuthErrAlreadyBound {
		t.Fatalf("expected second laptop to receive %q, got %q", protocol.AuthErrAlreadyBound, c2Code)
	}
	c2Mu.Unlock()
	if relay.authLimiter.IsBlocked("127.0.0.1") {
		t.Fatal("already_bound must not trigger auth rate limiting")
	}
}

func TestStreamQuotaReservesSSHSlotsAndAuthRateLimiter(t *testing.T) {
	q := NewStreamQuota(6, 2) // 4 forward max, 2 reserved SSH
	for i := 0; i < 4; i++ {
		if err := q.AcquireForward(nil, nil); err != nil {
			t.Fatalf("AcquireForward #%d failed: %v", i, err)
		}
	}
	if err := q.AcquireForward(nil, nil); err == nil {
		t.Fatal("expected 5th forward stream to be rejected because 2 SSH slots are reserved")
	}
	for i := 0; i < 2; i++ {
		if err := q.AcquireReverse(nil, nil); err != nil {
			t.Fatalf("expected reserved SSH slot #%d to succeed: %v", i, err)
		}
	}

	lim := NewAuthRateLimiter(5, time.Minute, time.Minute)
	for i := 0; i < 4; i++ {
		if lim.RecordFailure("192.168.5.10") {
			t.Fatalf("should not block on failure %d", i+1)
		}
	}
	if !lim.RecordFailure("192.168.5.10") || !lim.IsBlocked("192.168.5.10") {
		t.Fatal("expected source IP to be blocked on 5th failure within 1 minute")
	}
}

func TestTimeoutReleaseInvalidatesOldCredentialAndAllowsRebind(t *testing.T) {
	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:        "127.0.0.1:0",
		EntryAddr:          "127.0.0.1:0",
		AllowedTargetPorts: []int{22},
		TargetController:   targetCtrl,
		HeartbeatInterval:  100 * time.Millisecond,
		HeartbeatTimeout:   200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	client1, err := NewLaptopClient(LaptopOptions{
		RelayAddress:      relay.ControlAddr(),
		PairingCode:       relay.PairingCode(),
		Forwards:          []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
		HeartbeatInterval: 100 * time.Millisecond,
		HeartbeatTimeout:  200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client1.Start(); err != nil {
		t.Fatalf("client1.Start: %v", err)
	}
	waitForStatus(t, client1, routing.StatusOnline, 2*time.Second)

	// Simulate abnormal drop by closing underlying session on relay; relay releases & invalidates old cred.
	relay.mu.Lock()
	oldCred := relay.activeResumeCred
	sess := relay.activeSession
	relay.mu.Unlock()
	_ = sess.Close()

	// Wait for client1 to reconnect automatically using valid token (even though its old cred is expired).
	time.Sleep(400 * time.Millisecond)
	waitForStatus(t, client1, routing.StatusOnline, 3*time.Second)

	relay.mu.Lock()
	newCred := relay.activeResumeCred
	relay.mu.Unlock()
	if newCred == "" || newCred == oldCred {
		t.Fatalf("expected fresh resume credential after timeout release, old=%q new=%q", oldCred, newCred)
	}
	client1.Stop()
}

func TestForwardStreamRechecksTargetIPAfterAcquireDuringSwitch(t *testing.T) {
	serverB1, portB1 := startEchoServer(t, "OLD-B:")
	defer serverB1.Close()

	ifaces := []winconsole.NetInterface{
		{Index: 1, Name: "Direct", IP: "192.168.5.107"},
		{Index: 2, Name: "LAN", IP: "10.10.2.15"},
	}
	allLocal := []string{"127.0.0.1", "192.168.5.107", "10.10.2.15"}
	route := func(string) (string, error) { return "10.10.2.15", nil }
	targetCtrl := routing.NewTargetController("10.10.2.88", allLocal, ifaces, ifaces[0], route)

	dialStarted := make(chan struct{})
	releaseDial := make(chan struct{})
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:        "127.0.0.1:0",
		EntryAddr:          "127.0.0.1:0",
		AllowedTargetPorts: []int{portB1},
		TargetController:   targetCtrl,
		DialTarget: func(network, address string, timeout time.Duration) (net.Conn, error) {
			close(dialStarted)
			<-releaseDial
			return net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", portB1), timeout)
		},
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	fwdPort := freePort(t)
	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: relay.ControlAddr(),
		PairingCode:  relay.PairingCode(),
		Forwards:     []config.PortForward{{LocalPort: fwdPort, TargetPort: portB1}},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	defer client.Stop()
	waitForStatus(t, client, routing.StatusOnline, 2*time.Second)

	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", fwdPort), 2*time.Second)
	if err != nil {
		t.Fatalf("dial fwd: %v", err)
	}
	defer conn.Close()

	<-dialStarted
	if err := relay.SwitchTarget("10.10.2.95"); err != nil {
		t.Fatalf("SwitchTarget: %v", err)
	}
	close(releaseDial)

	_, _ = conn.Write([]byte("stale-request"))
	_ = conn.SetReadDeadline(time.Now().Add(1 * time.Second))
	resp, _ := io.ReadAll(conn)
	if len(resp) > 0 {
		t.Fatalf("expected stale forward stream to be rejected after target switch, got %q", string(resp))
	}
}

func TestEntryConnRechecksTargetIPAfterAcquireDuringSwitch(t *testing.T) {
	laptopSSH, laptopSSHPort := startEchoServer(t, "LAPTOP-SSH:")
	defer laptopSSH.Close()

	ifaces := []winconsole.NetInterface{
		{Index: 1, Name: "Direct", IP: "192.168.5.107"},
		{Index: 2, Name: "LAN", IP: "10.10.2.15"},
	}
	allLocal := []string{"192.168.5.107", "10.10.2.15"}
	route := func(string) (string, error) { return "10.10.2.15", nil }
	// Start with 127.0.0.1 so loopback entry passes initial check, then switch to 10.10.2.95 before AcquireReverse.
	targetCtrl := routing.NewTargetController("127.0.0.1", allLocal, ifaces, ifaces[0], route)

	entryPaused := make(chan struct{})
	releaseEntry := make(chan struct{})
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:        "127.0.0.1:0",
		EntryAddr:          "127.0.0.1:0",
		AllowedTargetPorts: []int{22},
		TargetController:   targetCtrl,
		BeforeReverseAcquire: func() {
			close(entryPaused)
			<-releaseEntry
		},
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: relay.ControlAddr(),
		PairingCode:  relay.PairingCode(),
		LocalSSHPort: laptopSSHPort,
		Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	defer client.Stop()
	waitForStatus(t, client, routing.StatusOnline, 2*time.Second)

	entryConn, err := net.DialTimeout("tcp4", relay.EntryAddr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial entry: %v", err)
	}
	defer entryConn.Close()

	<-entryPaused
	if err := relay.SwitchTarget("10.10.2.95"); err != nil {
		t.Fatalf("SwitchTarget: %v", err)
	}
	close(releaseEntry)

	_, _ = entryConn.Write([]byte("stale-ssh"))
	_ = entryConn.SetReadDeadline(time.Now().Add(1 * time.Second))
	resp, _ := io.ReadAll(entryConn)
	if len(resp) > 0 {
		t.Fatalf("expected stale reverse entry stream to be rejected after target switch, got %q", string(resp))
	}
}

func TestLaptopStartPartialListenFailureCleansUpAndExits(t *testing.T) {
	occupiedLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen occupied: %v", err)
	}
	defer occupiedLn.Close()
	occupiedPort := occupiedLn.Addr().(*net.TCPAddr).Port
	firstPort := freePort(t)

	cert, sum, _ := protocol.GenerateEphemeralCert()
	_ = cert
	tok, _ := protocol.GenerateRandomToken()
	code, _ := protocol.FormatPairingCode(tok, sum)

	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: "127.0.0.1:1",
		PairingCode:  code,
		Forwards: []config.PortForward{
			{LocalPort: firstPort, TargetPort: 22},
			{LocalPort: occupiedPort, TargetPort: 3306},
		},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err == nil {
		client.Stop()
		t.Fatal("expected Start to fail when second forward port is occupied")
	}
	// First port must be released immediately and ctx must be cancelled.
	if client.ctx.Err() == nil {
		t.Fatal("expected client ctx to be cancelled on partial Start failure")
	}
	rebind, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", firstPort))
	if err != nil {
		t.Fatalf("expected firstPort %d to be released after Start failure: %v", firstPort, err)
	}
	_ = rebind.Close()
}

func TestLaptopStopDuringStalledAuthReturnsWithin2Seconds(t *testing.T) {
	cert, sum, _ := protocol.GenerateEphemeralCert()
	tok, _ := protocol.GenerateRandomToken()
	code, _ := protocol.FormatPairingCode(tok, sum)

	rawLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer rawLn.Close()
	// Accept TCP/TLS and stall forever (never respond to AuthRequest).
	go func() {
		for {
			c, err := rawLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				time.Sleep(15 * time.Second)
			}(c)
		}
	}()
	_ = cert

	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: rawLn.Addr().String(),
		PairingCode:  code,
		Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	client.Stop()
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("Stop() took %s during stalled handshake/auth; must return within 2s", elapsed)
	}
}

func TestOfflineAuthFailureUpdatesStateFileToOffline(t *testing.T) {
	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:        "127.0.0.1:0",
		EntryAddr:          "127.0.0.1:0",
		AllowedTargetPorts: []int{22},
		TargetController:   targetCtrl,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	// Use a wrong 4-digit pairing code -> triggers invalid_token -> offline.
	wrongCode := "0000"
	if relay.PairingCode() == "0000" {
		wrongCode = "9999"
	}

	statePath := filepath.Join(t.TempDir(), "current-target.json")
	sw := routing.NewStateWriter(statePath)
	_ = sw.Update(routing.StatusReconnecting, "10.10.2.88", "127.0.0.1", nil)

	done := make(chan struct{}, 1)
	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: relay.ControlAddr(),
		PairingCode:  wrongCode,
		Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
		StateWriter:  sw,
		OnEvent: func(ev protocol.RPCEvent) {
			if ev.Code == protocol.AuthErrInvalidToken {
				select {
				case done <- struct{}{}:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		client.Stop()
		t.Fatal("timed out waiting for invalid_token")
	}

	raw, err := os.ReadFile(statePath)
	if err != nil {
		client.Stop()
		t.Fatalf("expected current-target.json to exist with offline status, err=%v", err)
	}
	if !strings.Contains(string(raw), `"status": "offline"`) {
		client.Stop()
		t.Fatalf("expected current-target.json status to be offline, got:\n%s", string(raw))
	}
	client.Stop()
}

func TestSwitchTargetRebindsEntryListenerOnDemand(t *testing.T) {
	controlIface := winconsole.NetInterface{Index: 1, Name: "DirectLink", IP: "192.168.5.107"}
	ifaces := []winconsole.NetInterface{
		controlIface,
		{Index: 2, Name: "PlantLAN1", IP: "10.10.1.10"},
		{Index: 3, Name: "PlantLAN2", IP: "10.20.1.10"},
	}
	routeForValidation := func(targetIP string) (string, error) {
		if strings.HasPrefix(targetIP, "10.20.") {
			return "10.20.1.10", nil
		}
		return "10.10.1.10", nil
	}
	// Map logical NICs to local loopback IPs so net.Listen works in unit tests.
	resolveBindIP := func(targetIP string) (string, error) {
		if strings.HasPrefix(targetIP, "10.20.") {
			return "127.0.0.2", nil
		}
		return "127.0.0.1", nil
	}

	targetCtrl := routing.NewTargetController(
		"10.10.1.50",
		[]string{"192.168.5.107", "10.10.1.10", "10.20.1.10"},
		ifaces,
		controlIface,
		routeForValidation,
	)

	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:        "127.0.0.1:0",
		EntryAddr:          "127.0.0.1:0",
		TargetController:   targetCtrl,
		ResolveEntryBindIP: resolveBindIP,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	initialAddr := relay.EntryAddr()
	if relay.EntryBindIP() != "127.0.0.1" {
		t.Fatalf("expected initial entry bind IP 127.0.0.1, got %q", relay.EntryBindIP())
	}

	// Switch to another target on the same NIC -> no rebind.
	if err := relay.SwitchTarget("10.10.1.51"); err != nil {
		t.Fatalf("SwitchTarget same NIC: %v", err)
	}
	if relay.EntryAddr() != initialAddr || relay.EntryBindIP() != "127.0.0.1" {
		t.Fatalf("expected no rebind on same NIC, got %s", relay.EntryAddr())
	}

	// Switch to target on second NIC -> entry listener rebinds to 127.0.0.2 on the same port.
	if err := relay.SwitchTarget("10.20.1.88"); err != nil {
		t.Fatalf("SwitchTarget second NIC: %v", err)
	}
	if relay.EntryBindIP() != "127.0.0.2" {
		t.Fatalf("expected rebound entry bind IP 127.0.0.2, got %q", relay.EntryBindIP())
	}
	if _, port, _ := net.SplitHostPort(initialAddr); relay.EntryAddr() != "127.0.0.2:"+port {
		t.Fatalf("expected entry addr 127.0.0.2:%s, got %s", port, relay.EntryAddr())
	}

	// New address must accept TCP connections; old address must no longer be listening.
	conn, err := net.DialTimeout("tcp4", relay.EntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("expected rebound entry %s to accept connections: %v", relay.EntryAddr(), err)
	}
	_ = conn.Close()

	if oldConn, err := net.DialTimeout("tcp4", initialAddr, 300*time.Millisecond); err == nil {
		_ = oldConn.Close()
		t.Fatalf("expected old entry listener %s to be closed after rebind", initialAddr)
	}
}

func TestGlobalAuthFailureRotatesPairingCode(t *testing.T) {
	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	rotatedCh := make(chan string, 1)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:           "127.0.0.1:0",
		EntryAddr:             "127.0.0.1:0",
		TargetController:      targetCtrl,
		MaxGlobalAuthFailures: 3,
		OnPairingCodeRotated: func(newCode string, total int) {
			select {
			case rotatedCh <- newCode:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	origCode := relay.PairingCode()
	wrongCode := "0000"
	if origCode == "0000" {
		wrongCode = "9999"
	}

	// Send 3 failed auth attempts (below per-IP limit of 5, hits global limit of 3).
	for i := 0; i < 3; i++ {
		done := make(chan struct{}, 1)
		c, err := NewLaptopClient(LaptopOptions{
			RelayAddress: relay.ControlAddr(),
			PairingCode:  wrongCode,
			Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
			StateWriter:  routing.NewStateWriter(filepath.Join(t.TempDir(), "s.json")),
			OnEvent: func(ev protocol.RPCEvent) {
				if ev.Code == protocol.AuthErrInvalidToken {
					select {
					case done <- struct{}{}:
					default:
					}
				}
			},
		})
		if err != nil {
			t.Fatalf("NewLaptopClient %d: %v", i, err)
		}
		if err := c.Start(); err != nil {
			t.Fatalf("c.Start %d: %v", i, err)
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			c.Stop()
			t.Fatalf("attempt %d timed out", i)
		}
		c.Stop()
	}

	select {
	case newCode := <-rotatedCh:
		if len(newCode) != 4 {
			t.Fatalf("expected 4-digit rotated code, got %q", newCode)
		}
		if relay.PairingCode() != newCode {
			t.Fatalf("relay.PairingCode()=%q != callback %q", relay.PairingCode(), newCode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected pairing code rotation after 3 global auth failures")
	}
}

func TestRelayShutdownTransitionsClientImmediatelyToOffline(t *testing.T) {
	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:      "127.0.0.1:0",
		EntryAddr:        "127.0.0.1:0",
		TargetController: targetCtrl,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}

	shutdownEv := make(chan protocol.RPCEvent, 1)
	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: relay.ControlAddr(),
		PairingCode:  relay.PairingCode(),
		Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
		StateWriter:  routing.NewStateWriter(filepath.Join(t.TempDir(), "s.json")),
		OnEvent: func(ev protocol.RPCEvent) {
			if ev.Code == "relay_shutdown" {
				select {
				case shutdownEv <- ev:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	defer client.Stop()
	waitForStatus(t, client, routing.StatusOnline, 3*time.Second)

	// Closing relay should send relay_shutdown and move client directly to offline.
	_ = relay.Close()
	select {
	case ev := <-shutdownEv:
		if ev.Status != routing.StatusOffline {
			t.Fatalf("expected offline status on relay_shutdown, got %q", ev.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for relay_shutdown event")
	}
}

func TestReconnectTimeoutTransitionsClientToOffline(t *testing.T) {
	// Allocate a free port and immediately close it so dial fails fast with connection refused.
	deadPort := freePort(t)
	timeoutEv := make(chan protocol.RPCEvent, 1)
	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress:         fmt.Sprintf("127.0.0.1:%d", deadPort),
		PairingCode:          "4829",
		Forwards:             []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
		StateWriter:          routing.NewStateWriter(filepath.Join(t.TempDir(), "s.json")),
		MaxReconnectDuration: 600 * time.Millisecond,
		OnEvent: func(ev protocol.RPCEvent) {
			if ev.Code == "reconnect_timeout" {
				select {
				case timeoutEv <- ev:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	defer client.Stop()

	select {
	case ev := <-timeoutEv:
		if ev.Status != routing.StatusOffline {
			t.Fatalf("expected offline status on reconnect_timeout, got %q", ev.Status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for reconnect_timeout event")
	}
}

func TestReverseRDPDisabledByDefaultAndLiveToggle(t *testing.T) {
	laptopSSH, laptopSSHPort := startEchoServer(t, "SSH:")
	defer laptopSSH.Close()

	// Persistent holding server for RDP so we can verify active RDP stream is cut off immediately on toggle off.
	rdpLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake rdp: %v", err)
	}
	defer rdpLn.Close()
	laptopRDPPort := rdpLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := rdpLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 128)
				for {
					n, err := conn.Read(buf)
					if err != nil {
						return
					}
					_, _ = conn.Write(append([]byte("RDP:"), buf[:n]...))
				}
			}(c)
		}
	}()

	var logMu sync.Mutex
	var logs []string
	logger := func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}

	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:      "127.0.0.1:0",
		EntryAddr:        "127.0.0.1:0",
		TargetController: targetCtrl,
		Logger:           logger,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	// 1. Disabled by default.
	if relay.RDPEntryAddr() != "" || relay.RDPEntryPort() != 0 {
		t.Fatalf("expected reverse RDP disabled by default, got %q", relay.RDPEntryAddr())
	}

	// 2. Enable at runtime via EnableRDPEntry (simulating `rdp on`).
	rdpPort := freePort(t)
	if err := relay.EnableRDPEntry(rdpPort); err != nil {
		t.Fatalf("EnableRDPEntry: %v", err)
	}
	if relay.RDPEntryPort() != rdpPort {
		t.Fatalf("expected rdp port %d, got %d", rdpPort, relay.RDPEntryPort())
	}

	// Connect laptop with default AllowReverseRDP=false.
	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: relay.ControlAddr(),
		PairingCode:  relay.PairingCode(),
		LocalSSHPort: laptopSSHPort,
		LocalRDPPort: laptopRDPPort,
		Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
		StateWriter:  routing.NewStateWriter(filepath.Join(t.TempDir(), "s.json")),
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	defer client.Stop()
	waitForStatus(t, client, routing.StatusOnline, 3*time.Second)

	// 3. With laptop switch OFF, Server A rejects RDP entry and logs "reverse RDP disabled".
	cOff, err := net.DialTimeout("tcp4", relay.RDPEntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("dial rdp entry: %v", err)
	}
	_ = cOff.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 32)
	if _, err := cOff.Read(buf); err == nil {
		t.Fatal("expected RDP connection to be closed when laptop switch is off")
	}
	_ = cOff.Close()
	time.Sleep(50 * time.Millisecond)
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "reverse RDP disabled") {
		t.Fatalf("expected diagnostic log for disabled laptop switch, got:\n%s", joined)
	}

	// 4. Turn switch ON live without reconnecting -> RDP works!
	client.SetAllowReverseRDP(true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		hasCap, en := relay.RDPSessionState()
		if hasCap && en {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	rdpConn, err := net.DialTimeout("tcp4", relay.RDPEntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("dial rdp entry after enable: %v", err)
	}
	defer rdpConn.Close()
	_, _ = rdpConn.Write([]byte("hello"))
	_ = rdpConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := rdpConn.Read(buf)
	if err != nil || string(buf[:n]) != "RDP:hello" {
		t.Fatalf("expected RDP:hello, got %q err=%v", string(buf[:n]), err)
	}

	// 5. Turn switch OFF live -> active RDP stream is cut off immediately while SSH still works!
	client.SetAllowReverseRDP(false)
	_ = rdpConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := rdpConn.Read(buf); err == nil {
		t.Fatal("expected active RDP stream to close immediately after SetAllowReverseRDP(false)")
	}

	sshConn, err := net.DialTimeout("tcp4", relay.EntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("dial ssh entry after rdp off: %v", err)
	}
	defer sshConn.Close()
	_, _ = sshConn.Write([]byte("ping"))
	_ = sshConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err = sshConn.Read(buf)
	if err != nil || string(buf[:n]) != "SSH:ping" {
		t.Fatalf("expected SSH to keep working after RDP turned off, got %q err=%v", string(buf[:n]), err)
	}

	// 6. DisableRDPEntry (`rdp off`) closes the RDP listener cleanly.
	oldRDPAddr := relay.RDPEntryAddr()
	if err := relay.DisableRDPEntry(); err != nil {
		t.Fatalf("DisableRDPEntry: %v", err)
	}
	if relay.RDPEntryAddr() != "" {
		t.Fatalf("expected empty RDPEntryAddr after DisableRDPEntry")
	}
	if c2, err := net.DialTimeout("tcp4", oldRDPAddr, 300*time.Millisecond); err == nil {
		_ = c2.Close()
		t.Fatal("expected RDP listener to be closed after DisableRDPEntry")
	}
}

func TestLegacyLaptopWithoutRDPCapabilityRejectedCleanly(t *testing.T) {
	var logMu sync.Mutex
	var logs []string
	logger := func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}

	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:      "127.0.0.1:0",
		EntryAddr:        "127.0.0.1:0",
		RDPEntryAddr:     "127.0.0.1:0",
		TargetController: targetCtrl,
		Logger:           logger,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	// Manually connect as a legacy laptop that sends NO Capabilities.
	rawConn, err := tls.Dial("tcp4", relay.ControlAddr(), &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
	if err != nil {
		t.Fatalf("tls.Dial: %v", err)
	}
	defer rawConn.Close()
	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	sess, err := yamux.Client(rawConn, ycfg)
	if err != nil {
		t.Fatalf("yamux.Client: %v", err)
	}
	defer sess.Close()
	ctrlStream, err := sess.Open()
	if err != nil {
		t.Fatalf("sess.Open: %v", err)
	}
	if err := protocol.WriteJSONLine(ctrlStream, protocol.AuthRequest{
		Token:   relay.PairingCode(),
		Version: protocol.ProtocolVersion,
	}); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	var resp protocol.AuthResponse
	if err := protocol.ReadJSONLine(ctrlStream, &resp); err != nil || !resp.OK {
		t.Fatalf("auth failed: %+v err=%v", resp, err)
	}

	// Track whether relay erroneously opens any reverse stream to this legacy laptop.
	streamOpened := make(chan struct{}, 1)
	go func() {
		if st, err := sess.Accept(); err == nil {
			_ = st.Close()
			streamOpened <- struct{}{}
		}
	}()

	rdpConn, err := net.DialTimeout("tcp4", relay.RDPEntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("dial rdp entry: %v", err)
	}
	_ = rdpConn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 16)
	if _, err := rdpConn.Read(buf); err == nil {
		t.Fatal("expected legacy laptop RDP entry to be closed")
	}
	_ = rdpConn.Close()

	select {
	case <-streamOpened:
		t.Fatal("relay must NOT open a reverse stream to a legacy laptop lacking reverse_rdp capability")
	case <-time.After(100 * time.Millisecond):
	}

	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "laptop version too old") {
		t.Fatalf("expected 'laptop version too old' log, got:\n%s", joined)
	}
}

func TestReverseRDPRuntimeStatePersistsAcrossReconnect(t *testing.T) {
	rdpEcho, rdpPort := startEchoServer(t, "RDP-RECONN:")
	defer rdpEcho.Close()

	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:       "127.0.0.1:0",
		EntryAddr:         "127.0.0.1:0",
		RDPEntryAddr:      "127.0.0.1:0",
		TargetController:  targetCtrl,
		HeartbeatInterval: 150 * time.Millisecond,
		HeartbeatTimeout:  400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress:      relay.ControlAddr(),
		PairingCode:       relay.PairingCode(),
		LocalRDPPort:      rdpPort,
		AllowReverseRDP:   false,
		Forwards:          []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
		StateWriter:       routing.NewStateWriter(filepath.Join(t.TempDir(), "s.json")),
		HeartbeatInterval: 150 * time.Millisecond,
		HeartbeatTimeout:  400 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	defer client.Stop()
	waitForStatus(t, client, routing.StatusOnline, 3*time.Second)

	// Enable switch at runtime while connected.
	client.SetAllowReverseRDP(true)
	time.Sleep(50 * time.Millisecond)

	// Simulate transient network drop by forcefully closing the server's active yamux session.
	relay.mu.Lock()
	oldSess := relay.activeSession
	relay.mu.Unlock()
	if oldSess == nil {
		t.Fatal("expected active session")
	}
	_ = oldSess.Close()

	// Wait for client to automatically reconnect and re-authenticate.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		relay.mu.Lock()
		cur := relay.activeSession
		relay.mu.Unlock()
		if cur != nil && cur != oldSess && !cur.IsClosed() {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	hasCap, enabled := relay.RDPSessionState()
	if !hasCap || !enabled {
		t.Fatalf("expected Server A to retain reverse_rdp_enabled=true after reconnect, got hasCap=%v enabled=%v", hasCap, enabled)
	}

	conn, err := net.DialTimeout("tcp4", relay.RDPEntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("dial rdp entry after reconnect: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("ok"))
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "RDP-RECONN:ok" {
		t.Fatalf("expected RDP-RECONN:ok after reconnect, got %q err=%v", string(buf[:n]), err)
	}
}

func TestSwitchTargetRebindsRDPEntryListenerOnDemand(t *testing.T) {
	controlIface := winconsole.NetInterface{Index: 1, Name: "DirectLink", IP: "192.168.5.107"}
	ifaces := []winconsole.NetInterface{
		controlIface,
		{Index: 2, Name: "PlantLAN1", IP: "10.10.1.10"},
		{Index: 3, Name: "PlantLAN2", IP: "10.20.1.10"},
	}
	routeForValidation := func(targetIP string) (string, error) {
		if strings.HasPrefix(targetIP, "10.20.") {
			return "10.20.1.10", nil
		}
		return "10.10.1.10", nil
	}
	resolveBindIP := func(targetIP string) (string, error) {
		if strings.HasPrefix(targetIP, "10.20.") {
			return "127.0.0.2", nil
		}
		return "127.0.0.1", nil
	}

	targetCtrl := routing.NewTargetController(
		"10.10.1.50",
		[]string{"192.168.5.107", "10.10.1.10", "10.20.1.10"},
		ifaces,
		controlIface,
		routeForValidation,
	)

	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:        "127.0.0.1:0",
		EntryAddr:          "127.0.0.1:0",
		RDPEntryAddr:       "127.0.0.1:0",
		TargetController:   targetCtrl,
		ResolveEntryBindIP: resolveBindIP,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	origRDPAddr := relay.RDPEntryAddr()
	_, rdpPortStr, _ := net.SplitHostPort(origRDPAddr)

	if err := relay.SwitchTarget("10.20.1.88"); err != nil {
		t.Fatalf("SwitchTarget: %v", err)
	}
	if relay.RDPEntryAddr() != "127.0.0.2:"+rdpPortStr {
		t.Fatalf("expected rebound RDP addr 127.0.0.2:%s, got %s", rdpPortStr, relay.RDPEntryAddr())
	}
	if c, err := net.DialTimeout("tcp4", relay.RDPEntryAddr(), time.Second); err != nil {
		t.Fatalf("rebound RDP listener not accepting: %v", err)
	} else {
		_ = c.Close()
	}
	if c, err := net.DialTimeout("tcp4", origRDPAddr, 300*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatalf("expected old RDP listener %s to be closed", origRDPAddr)
	}
}

func TestLaptopRejectsDisallowedReversePortAndNonTargetRDPEntry(t *testing.T) {
	// 1. Disallowed reverse port (445) rejected directly by handleReverseStream.
	c, err := NewLaptopClient(LaptopOptions{
		RelayAddress:    "127.0.0.1:7443",
		PairingCode:     "4829",
		AllowReverseRDP: true,
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	s1, s2 := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.handleReverseStream(s1)
	}()
	_ = protocol.WriteJSONLine(s2, protocol.StreamHeader{Dir: protocol.DirReverse, LocalPort: 445})
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected handleReverseStream to reject port 445 immediately")
	}
	_ = s2.Close()

	// 2. Non-target source IP rejected on RDP entry listener.
	var logMu sync.Mutex
	var logs []string
	targetCtrl := routing.NewTargetController("10.10.2.88", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:      "127.0.0.1:0",
		EntryAddr:        "127.0.0.1:0",
		RDPEntryAddr:     "127.0.0.1:0",
		TargetController: targetCtrl,
		Logger: func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	conn, err := net.DialTimeout("tcp4", relay.RDPEntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("dial rdp entry: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 16)
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("expected non-target connection on RDP entry to be closed")
	}
	_ = conn.Close()
	time.Sleep(50 * time.Millisecond)
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "source IP 127.0.0.1 != target_ip 10.10.2.88") {
		t.Fatalf("expected source IP rejection log on RDP entry, got:\n%s", joined)
	}
}

func TestAutoRDPEntryFollowsLaptopToggleAndDisconnect(t *testing.T) {
	rdpEcho, localRDPPort := startEchoServer(t, "AUTO-RDP:")
	defer rdpEcho.Close()

	autoPort := freePort(t)
	targetCtrl := routing.NewTargetController("127.0.0.1", nil, nil, winconsole.NetInterface{}, nil)
	relay, err := NewRelayServer(RelayOptions{
		ControlAddr:      "127.0.0.1:0",
		EntryAddr:        "127.0.0.1:0",
		AutoRDPEntryPort: autoPort,
		TargetController: targetCtrl,
	})
	if err != nil {
		t.Fatalf("NewRelayServer: %v", err)
	}
	if err := relay.Start(); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer relay.Close()

	// Before laptop toggles RDP on, RDP entry port is NOT listening.
	if relay.RDPEntryAddr() != "" {
		t.Fatalf("expected no RDP listener before laptop toggle, got %q", relay.RDPEntryAddr())
	}

	client, err := NewLaptopClient(LaptopOptions{
		RelayAddress: relay.ControlAddr(),
		PairingCode:  relay.PairingCode(),
		LocalRDPPort: localRDPPort,
		Forwards:     []config.PortForward{{LocalPort: freePort(t), TargetPort: 22}},
		StateWriter:  routing.NewStateWriter(filepath.Join(t.TempDir(), "s.json")),
	})
	if err != nil {
		t.Fatalf("NewLaptopClient: %v", err)
	}
	if err := client.Start(); err != nil {
		t.Fatalf("client.Start: %v", err)
	}
	defer client.Stop()
	waitForStatus(t, client, routing.StatusOnline, 3*time.Second)

	if relay.RDPEntryAddr() != "" {
		t.Fatalf("expected RDP listener still off when laptop switch defaults to false, got %q", relay.RDPEntryAddr())
	}

	// Laptop flips switch ON -> relay automatically starts listening on autoPort!
	client.SetAllowReverseRDP(true)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && relay.RDPEntryPort() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if relay.RDPEntryPort() != autoPort {
		t.Fatalf("expected relay to auto-open RDP port %d, got %d", autoPort, relay.RDPEntryPort())
	}

	conn, err := net.DialTimeout("tcp4", relay.RDPEntryAddr(), time.Second)
	if err != nil {
		t.Fatalf("dial auto-opened RDP entry: %v", err)
	}
	_, _ = conn.Write([]byte("hi"))
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	_ = conn.Close()
	if err != nil || string(buf[:n]) != "AUTO-RDP:hi" {
		t.Fatalf("expected AUTO-RDP:hi, got %q err=%v", string(buf[:n]), err)
	}

	// Laptop flips switch OFF -> relay automatically closes RDP listener!
	client.SetAllowReverseRDP(false)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && relay.RDPEntryPort() != 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if relay.RDPEntryPort() != 0 {
		t.Fatalf("expected relay to auto-close RDP listener when laptop toggled off")
	}

	// Laptop flips switch ON again, then disconnects -> relay automatically closes RDP listener!
	client.SetAllowReverseRDP(true)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && relay.RDPEntryPort() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if relay.RDPEntryPort() != autoPort {
		t.Fatalf("expected relay to re-open RDP port %d", autoPort)
	}
	client.Stop()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && relay.RDPEntryPort() != 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if relay.RDPEntryPort() != 0 {
		t.Fatalf("expected relay to auto-close RDP listener when laptop disconnects")
	}
}
