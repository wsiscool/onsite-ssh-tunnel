package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"ssh-tunneling/internal/protocol"
	"ssh-tunneling/internal/routing"
)

// RelayOptions configures a RelayServer instance.
type RelayOptions struct {
	ControlAddr        string
	EntryAddr          string
	AllowedTargetPorts []int
	TargetController   *routing.TargetController
	IdleTracker        *routing.IdleTracker
	MaxStreams         int
	ReservedSSHStreams int
	MaxBandwidthMBPerS int
	HeartbeatInterval  time.Duration
	HeartbeatTimeout   time.Duration
	RelayLANIPs        []string
	Logger             func(format string, args ...any)
	OnSessionChange    func(online bool, operator string)
	// MaxGlobalAuthFailures rotates the ephemeral 4-digit pairing code after this many
	// cumulative invalid-token attempts across all sources. Defaults to 20 when 0; <0 disables.
	MaxGlobalAuthFailures int
	OnPairingCodeRotated  func(newCode string, totalFailures int)
	// DialTarget overrides net.DialTimeout for tests.
	DialTarget func(network, address string, timeout time.Duration) (net.Conn, error)
	// ResolveEntryBindIP resolves the local IPv4 address used to reach a target_ip.
	// When set, SwitchTarget automatically rebinds the entry listener if the target moves to another NIC.
	ResolveEntryBindIP func(targetIP string) (string, error)
	// BeforeReverseAcquire is an optional test hook called before AcquireReverse.
	BeforeReverseAcquire func()
}

// RelayServer runs on Server A, bridging a single laptop session and the active Server B.
type RelayServer struct {
	opts                  RelayOptions
	cert                  tls.Certificate
	certSum               [32]byte
	allowedPorts          map[int]bool
	authLimiter           *AuthRateLimiter
	maxGlobalAuthFailures int
	quota                 *StreamQuota
	bwLimiter             *BandwidthLimiter
	hostname              string

	ctx    context.Context
	cancel context.CancelFunc

	ctrlLn net.Listener

	entryMu     sync.Mutex
	entryLn     net.Listener
	entryBindIP string
	entryPort   int

	mu                 sync.Mutex
	token              string
	pairingCode        string
	globalAuthFailures int
	activeSession      *yamux.Session
	activeCtrlStream   net.Conn
	activeResumeCred   string
	activeOperator     string
	activeSessionID    uint64
}

// NewRelayServer creates a RelayServer with a freshly generated ephemeral TLS cert and pairing code.
func NewRelayServer(opts RelayOptions) (*RelayServer, error) {
	if opts.TargetController == nil {
		return nil, errors.New("TargetController is required")
	}
	cert, sum, err := protocol.GenerateEphemeralCert()
	if err != nil {
		return nil, err
	}
	token, err := protocol.GenerateRandomToken()
	if err != nil {
		return nil, err
	}
	code, err := protocol.FormatPairingCode(token, sum)
	if err != nil {
		return nil, err
	}
	allowed := make(map[int]bool)
	for _, p := range opts.AllowedTargetPorts {
		if p > 0 && p <= 65535 {
			allowed[p] = true
		}
	}
	if len(allowed) == 0 {
		allowed[22] = true
		allowed[3306] = true
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 5 * time.Second
	}
	if opts.HeartbeatTimeout <= 0 {
		opts.HeartbeatTimeout = 10 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = func(string, ...any) {}
	}
	if opts.DialTarget == nil {
		opts.DialTarget = net.DialTimeout
	}
	maxGlobal := opts.MaxGlobalAuthFailures
	if maxGlobal == 0 {
		maxGlobal = 20
	}
	hn, _ := os.Hostname()
	ctx, cancel := context.WithCancel(context.Background())
	return &RelayServer{
		opts:                  opts,
		cert:                  cert,
		certSum:               sum,
		token:                 token,
		pairingCode:           code,
		allowedPorts:          allowed,
		authLimiter:           NewAuthRateLimiter(5, time.Minute, time.Minute),
		maxGlobalAuthFailures: maxGlobal,
		quota:                 NewStreamQuota(opts.MaxStreams, opts.ReservedSSHStreams),
		bwLimiter:             NewBandwidthLimiter(opts.MaxBandwidthMBPerS),
		hostname:              hn,
		ctx:                   ctx,
		cancel:                cancel,
	}, nil
}

// PairingCode returns the current ephemeral pairing code for this launch.
func (s *RelayServer) PairingCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pairingCode
}

// ControlAddr returns the bound control listener address after Start.
func (s *RelayServer) ControlAddr() string {
	if s.ctrlLn == nil {
		return ""
	}
	return s.ctrlLn.Addr().String()
}

// EntryAddr returns the bound entry listener address after Start.
func (s *RelayServer) EntryAddr() string {
	s.entryMu.Lock()
	defer s.entryMu.Unlock()
	if s.entryLn == nil {
		return ""
	}
	return s.entryLn.Addr().String()
}

// EntryBindIP returns the local IPv4 address currently bound by the entry listener.
func (s *RelayServer) EntryBindIP() string {
	s.entryMu.Lock()
	defer s.entryMu.Unlock()
	return s.entryBindIP
}

// SessionStatus returns (laptopOnline, operatorName, currentTargetIP).
func (s *RelayServer) SessionStatus() (bool, string, string) {
	s.mu.Lock()
	online := s.activeSession != nil && !s.activeSession.IsClosed()
	op := s.activeOperator
	s.mu.Unlock()
	if !online {
		op = ""
	}
	return online, op, s.opts.TargetController.Current()
}

// Start opens the TLS control listener and intranet entry listener.
func (s *RelayServer) Start() error {
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{s.cert},
		MinVersion:   tls.VersionTLS13,
	}
	rawCtrlLn, err := net.Listen("tcp4", s.opts.ControlAddr)
	if err != nil {
		return fmt.Errorf("listen control %s: %w", s.opts.ControlAddr, err)
	}
	s.ctrlLn = tls.NewListener(rawCtrlLn, tlsCfg)

	entryLn, err := net.Listen("tcp4", s.opts.EntryAddr)
	if err != nil {
		_ = s.ctrlLn.Close()
		return fmt.Errorf("listen entry %s: %w", s.opts.EntryAddr, err)
	}
	s.entryMu.Lock()
	s.entryLn = entryLn
	if addr, ok := entryLn.Addr().(*net.TCPAddr); ok {
		if v4 := addr.IP.To4(); v4 != nil {
			s.entryBindIP = v4.String()
		}
		s.entryPort = addr.Port
	}
	s.entryMu.Unlock()

	go s.acceptControlLoop()
	go s.acceptEntryLoop(entryLn)
	return nil
}

// Close shuts down all listeners and active sessions cleanly.
func (s *RelayServer) Close() error {
	s.cancel()
	s.quota.PauseAndDrain()
	if s.ctrlLn != nil {
		_ = s.ctrlLn.Close()
	}
	s.entryMu.Lock()
	if s.entryLn != nil {
		_ = s.entryLn.Close()
		s.entryLn = nil
	}
	s.entryMu.Unlock()
	s.mu.Lock()
	sess := s.activeSession
	ctrl := s.activeCtrlStream
	s.activeSession = nil
	s.activeCtrlStream = nil
	s.activeResumeCred = ""
	s.activeOperator = ""
	s.mu.Unlock()
	if ctrl != nil {
		_ = ctrl.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		_ = protocol.WriteJSONLine(ctrl, protocol.ControlMessage{Type: protocol.CtrlTypeRelayShutdown})
	}
	if sess != nil {
		_ = sess.Close()
	}
	return nil
}

// SwitchTarget validates newIP, pauses & drains old streams, rebinds the entry listener
// on demand if the route NIC changed, activates newIP, and notifies the laptop.
func (s *RelayServer) SwitchTarget(newIP string) error {
	return s.opts.TargetController.SwitchWithHook(
		newIP,
		func() error {
			var desiredBindIP string
			if s.opts.ResolveEntryBindIP != nil {
				resolved, err := s.opts.ResolveEntryBindIP(newIP)
				if err != nil {
					return fmt.Errorf("resolve entry bind IP for %s: %w", newIP, err)
				}
				parsed := net.ParseIP(strings.TrimSpace(resolved))
				if parsed == nil || parsed.To4() == nil {
					return fmt.Errorf("invalid resolved entry bind IP %q for %s", resolved, newIP)
				}
				desiredBindIP = parsed.To4().String()
			}

			s.quota.PauseAndDrain()

			if desiredBindIP != "" {
				if err := s.rebindEntryIfNeeded(desiredBindIP); err != nil {
					s.quota.Resume()
					return err
				}
			}
			return nil
		},
		func(ip string) {
			s.quota.Resume()
			s.mu.Lock()
			ctrl := s.activeCtrlStream
			s.mu.Unlock()
			if ctrl != nil {
				_ = protocol.WriteJSONLine(ctrl, protocol.ControlMessage{
					Type:     protocol.CtrlTypeTargetChanged,
					TargetIP: ip,
				})
			}
		},
	)
}

func (s *RelayServer) rebindEntryIfNeeded(newBindIP string) error {
	s.entryMu.Lock()
	defer s.entryMu.Unlock()

	if s.entryLn == nil || newBindIP == "" || newBindIP == s.entryBindIP {
		return nil
	}
	oldBindIP := s.entryBindIP
	port := s.entryPort
	oldLn := s.entryLn

	_ = oldLn.Close()
	newAddr := fmt.Sprintf("%s:%d", newBindIP, port)
	newLn, err := net.Listen("tcp4", newAddr)
	if err != nil {
		// Best-effort restore of previous listener so the old target remains reachable.
		if restored, rerr := net.Listen("tcp4", fmt.Sprintf("%s:%d", oldBindIP, port)); rerr == nil {
			s.entryLn = restored
			go s.acceptEntryLoop(restored)
		} else {
			s.entryLn = nil
		}
		return fmt.Errorf("rebind entry listener to %s: %w", newAddr, err)
	}

	s.entryLn = newLn
	s.entryBindIP = newBindIP
	s.opts.Logger("entry listener rebound from %s:%d to %s:%d", oldBindIP, port, newBindIP, port)
	go s.acceptEntryLoop(newLn)
	return nil
}

func (s *RelayServer) acceptControlLoop() {
	for {
		conn, err := s.ctrlLn.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || s.ctx.Err() != nil {
				return
			}
			sleepCtx(s.ctx, 50*time.Millisecond)
			continue
		}
		go s.handleControlConn(conn)
	}
}

func (s *RelayServer) handleControlConn(conn net.Conn) {
	EnableTCPKeepAlive(conn)
	sourceIP := extractIP(conn.RemoteAddr())

	if s.authLimiter.IsBlocked(sourceIP) {
		s.opts.Logger("control auth blocked (rate-limited) from %s", sourceIP)
		_ = conn.Close()
		return
	}

	ycfg := yamux.DefaultConfig()
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = s.opts.HeartbeatInterval
	ycfg.ConnectionWriteTimeout = s.opts.HeartbeatTimeout
	ycfg.LogOutput = io.Discard

	sess, err := yamux.Server(conn, ycfg)
	if err != nil {
		_ = conn.Close()
		return
	}

	ctrlStream, err := sess.Accept()
	if err != nil {
		_ = sess.Close()
		return
	}
	_ = ctrlStream.SetReadDeadline(time.Now().Add(10 * time.Second))
	var req protocol.AuthRequest
	if err := protocol.ReadJSONLine(ctrlStream, &req); err != nil {
		_ = ctrlStream.Close()
		_ = sess.Close()
		return
	}
	_ = ctrlStream.SetReadDeadline(time.Time{})

	// Validate pairing token in constant time.
	s.mu.Lock()
	expectedToken := s.token
	s.mu.Unlock()

	if !protocol.ConstantTimeEqual(strings.ToUpper(strings.TrimSpace(req.Token)), expectedToken) {
		blocked := s.authLimiter.RecordFailure(sourceIP)
		s.opts.Logger("control auth failed (invalid token) from %s (blocked=%v)", sourceIP, blocked)
		s.recordGlobalAuthFailure()
		_ = protocol.WriteJSONLine(ctrlStream, protocol.AuthResponse{
			OK:    false,
			Code:  protocol.AuthErrInvalidToken,
			Error: "invalid pairing token",
		})
		_ = ctrlStream.Close()
		_ = sess.Close()
		return
	}

	operator := strings.TrimSpace(req.Operator)
	if operator == "" {
		operator = "unknown"
	}

	var oldSess *yamux.Session
	var myID uint64
	var resumeCred string

	s.mu.Lock()
	occupied := s.activeSession != nil && !s.activeSession.IsClosed()
	if occupied {
		// Check in-memory resume credential for fast same-laptop takeover before timeout.
		if req.ResumeCredential != "" && s.activeResumeCred != "" && protocol.ConstantTimeEqual(req.ResumeCredential, s.activeResumeCred) {
			oldSess = s.activeSession
			resumeCred = s.activeResumeCred
		} else {
			s.mu.Unlock()
			// Do NOT record auth failure for "already bound".
			s.opts.Logger("control auth rejected (already bound) from %s", sourceIP)
			_ = protocol.WriteJSONLine(ctrlStream, protocol.AuthResponse{
				OK:    false,
				Code:  protocol.AuthErrAlreadyBound,
				Error: "already bound",
			})
			_ = ctrlStream.Close()
			_ = sess.Close()
			return
		}
	} else {
		// Unoccupied (fresh bind or released after heartbeat timeout):
		// Ignore any expired req.ResumeCredential without counting an auth failure and issue a new one.
		var gerr error
		resumeCred, gerr = protocol.GenerateResumeCredential()
		if gerr != nil {
			s.mu.Unlock()
			_ = ctrlStream.Close()
			_ = sess.Close()
			return
		}
	}

	s.activeSessionID++
	myID = s.activeSessionID
	s.activeSession = sess
	s.activeCtrlStream = ctrlStream
	s.activeResumeCred = resumeCred
	s.activeOperator = operator
	s.mu.Unlock()

	if oldSess != nil {
		s.opts.Logger("laptop resumed session (operator=%s, from=%s)", operator, sourceIP)
		_ = oldSess.Close()
	} else {
		s.opts.Logger("laptop bound (operator=%s, from=%s)", operator, sourceIP)
	}

	s.entryMu.Lock()
	entryPort := s.entryPort
	s.entryMu.Unlock()
	if err := protocol.WriteJSONLine(ctrlStream, protocol.AuthResponse{
		OK:               true,
		ResumeCredential: resumeCred,
		TargetIP:         s.opts.TargetController.Current(),
		RelayHostname:    s.hostname,
		RelayLANIPs:      s.opts.RelayLANIPs,
		EntryPort:        entryPort,
	}); err != nil {
		s.releaseSession(myID, false)
		_ = sess.Close()
		return
	}

	if s.opts.OnSessionChange != nil {
		s.opts.OnSessionChange(true, operator)
	}

	// Monitor control stream for explicit disconnect or EOF.
	go func() {
		defer s.releaseSession(myID, true)
		for {
			var msg protocol.ControlMessage
			if err := protocol.ReadJSONLine(ctrlStream, &msg); err != nil {
				return
			}
			if msg.Type == protocol.CtrlTypeDisconnect {
				s.opts.Logger("laptop explicitly disconnected (operator=%s)", operator)
				_ = sess.Close()
				return
			}
		}
	}()

	// Accept forward data streams opened by the laptop.
	for {
		stream, err := sess.Accept()
		if err != nil {
			break
		}
		go s.handleForwardStream(stream)
	}
	s.releaseSession(myID, true)
}

func (s *RelayServer) recordGlobalAuthFailure() {
	if s.maxGlobalAuthFailures <= 0 {
		return
	}
	var rotatedCode string
	var limit int
	s.mu.Lock()
	s.globalAuthFailures++
	if s.globalAuthFailures >= s.maxGlobalAuthFailures {
		if newTok, err := protocol.GenerateRandomToken(); err == nil {
			if newCode, err := protocol.FormatPairingCode(newTok, s.certSum); err == nil {
				s.token = newTok
				s.pairingCode = newCode
				s.globalAuthFailures = 0
				rotatedCode = newCode
				limit = s.maxGlobalAuthFailures
			}
		}
	}
	s.mu.Unlock()
	if rotatedCode != "" {
		s.opts.Logger("pairing code rotated after %d cumulative auth failures", limit)
		if s.opts.OnPairingCodeRotated != nil {
			s.opts.OnPairingCodeRotated(rotatedCode, limit)
		}
	}
}

func (s *RelayServer) releaseSession(id uint64, notify bool) {
	s.mu.Lock()
	if s.activeSessionID != id {
		s.mu.Unlock()
		return
	}
	sess := s.activeSession
	s.activeSession = nil
	s.activeCtrlStream = nil
	s.activeResumeCred = ""
	s.activeOperator = ""
	s.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	if notify && s.opts.OnSessionChange != nil {
		s.opts.OnSessionChange(false, "")
	}
}

func (s *RelayServer) handleForwardStream(stream net.Conn) {
	defer stream.Close()

	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hdr protocol.StreamHeader
	if err := protocol.ReadJSONLine(stream, &hdr); err != nil {
		return
	}
	_ = stream.SetReadDeadline(time.Time{})

	if hdr.Dir != protocol.DirForward {
		_ = protocol.WriteJSONLine(stream, protocol.StreamReply{OK: false, Error: "invalid stream direction"})
		return
	}
	if !s.allowedPorts[hdr.TargetPort] {
		s.opts.Logger("rejected forward stream to disallowed port %d", hdr.TargetPort)
		_ = protocol.WriteJSONLine(stream, protocol.StreamReply{OK: false, Error: fmt.Sprintf("target port %d not allowed", hdr.TargetPort)})
		return
	}

	targetIP := s.opts.TargetController.Current()
	targetAddr := fmt.Sprintf("%s:%d", targetIP, hdr.TargetPort)
	remote, err := s.opts.DialTarget("tcp4", targetAddr, 8*time.Second)
	if err != nil {
		_ = protocol.WriteJSONLine(stream, protocol.StreamReply{OK: false, Error: err.Error()})
		return
	}
	defer remote.Close()
	EnableTCPKeepAlive(remote)

	if err := s.quota.AcquireForward(stream, remote); err != nil {
		_ = protocol.WriteJSONLine(stream, protocol.StreamReply{OK: false, Error: err.Error()})
		return
	}
	defer s.quota.ReleaseForward(stream, remote)

	// Re-check target_ip after acquiring quota to prevent stale streams from leaking past SwitchTarget drain.
	if current := s.opts.TargetController.Current(); current != targetIP {
		_ = protocol.WriteJSONLine(stream, protocol.StreamReply{OK: false, Error: "target changed during connect"})
		return
	}

	if s.opts.IdleTracker != nil {
		s.opts.IdleTracker.OnStreamOpen()
		defer s.opts.IdleTracker.OnStreamClose()
	}

	if err := protocol.WriteJSONLine(stream, protocol.StreamReply{OK: true}); err != nil {
		return
	}
	s.proxyBidirectional(stream, remote)
}

func (s *RelayServer) acceptEntryLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || s.ctx.Err() != nil {
				return
			}
			sleepCtx(s.ctx, 50*time.Millisecond)
			continue
		}
		go s.handleEntryConn(conn)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		timer.Stop()
	case <-timer.C:
	}
}

func (s *RelayServer) handleEntryConn(conn net.Conn) {
	defer conn.Close()
	EnableTCPKeepAlive(conn)

	srcIP := extractIP(conn.RemoteAddr())
	expectedTarget := s.opts.TargetController.Current()
	if srcIP != expectedTarget {
		s.opts.Logger("entry rejected: source IP %s != target_ip %s", srcIP, expectedTarget)
		return
	}

	s.mu.Lock()
	sess := s.activeSession
	s.mu.Unlock()
	if sess == nil || sess.IsClosed() {
		s.opts.Logger("entry rejected from %s: no laptop bound", srcIP)
		return
	}

	stream, err := sess.Open()
	if err != nil {
		s.opts.Logger("entry open stream failed: %v", err)
		return
	}
	defer stream.Close()

	if s.opts.BeforeReverseAcquire != nil {
		s.opts.BeforeReverseAcquire()
	}

	if err := s.quota.AcquireReverse(conn, stream); err != nil {
		s.opts.Logger("entry rejected from %s: %v", srcIP, err)
		return
	}
	defer s.quota.ReleaseReverse(conn, stream)

	// Re-check target_ip after acquiring quota so connections from an old target never leak past SwitchTarget.
	if current := s.opts.TargetController.Current(); current != expectedTarget {
		s.opts.Logger("entry rejected from %s: target changed to %s", srcIP, current)
		return
	}

	if s.opts.IdleTracker != nil {
		s.opts.IdleTracker.OnStreamOpen()
		defer s.opts.IdleTracker.OnStreamClose()
	}

	if err := protocol.WriteJSONLine(stream, protocol.StreamHeader{
		Dir:       protocol.DirReverse,
		LocalPort: 22,
	}); err != nil {
		return
	}
	s.proxyBidirectional(conn, stream)
}

func (s *RelayServer) proxyBidirectional(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = CopyChunked(s.ctx, a, b, s.bwLimiter)
		_ = a.Close()
	}()
	go func() {
		defer wg.Done()
		_, _ = CopyChunked(s.ctx, b, a, s.bwLimiter)
		_ = b.Close()
	}()
	wg.Wait()
}

func extractIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}
