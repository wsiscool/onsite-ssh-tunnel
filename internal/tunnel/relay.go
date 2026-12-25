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
	// DialTarget overrides net.DialTimeout for tests.
	DialTarget func(network, address string, timeout time.Duration) (net.Conn, error)
	// BeforeReverseAcquire is an optional test hook called before AcquireReverse.
	BeforeReverseAcquire func()
}

// RelayServer runs on Server A, bridging a single laptop session and the active Server B.
type RelayServer struct {
	opts         RelayOptions
	cert         tls.Certificate
	token        string
	pairingCode  string
	allowedPorts map[int]bool
	authLimiter  *AuthRateLimiter
	quota        *StreamQuota
	bwLimiter    *BandwidthLimiter
	hostname     string

	ctx    context.Context
	cancel context.CancelFunc

	ctrlLn  net.Listener
	entryLn net.Listener

	mu               sync.Mutex
	activeSession    *yamux.Session
	activeCtrlStream net.Conn
	activeResumeCred string
	activeOperator   string
	activeSessionID  uint64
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
	hn, _ := os.Hostname()
	ctx, cancel := context.WithCancel(context.Background())
	return &RelayServer{
		opts:         opts,
		cert:         cert,
		token:        token,
		pairingCode:  code,
		allowedPorts: allowed,
		authLimiter:  NewAuthRateLimiter(5, time.Minute, time.Minute),
		quota:        NewStreamQuota(opts.MaxStreams, opts.ReservedSSHStreams),
		bwLimiter:    NewBandwidthLimiter(opts.MaxBandwidthMBPerS),
		hostname:     hn,
		ctx:          ctx,
		cancel:       cancel,
	}, nil
}

// PairingCode returns the ephemeral WD-... pairing code for this launch.
func (s *RelayServer) PairingCode() string { return s.pairingCode }

// ControlAddr returns the bound control listener address after Start.
func (s *RelayServer) ControlAddr() string {
	if s.ctrlLn == nil {
		return ""
	}
	return s.ctrlLn.Addr().String()
}

// EntryAddr returns the bound entry listener address after Start.
func (s *RelayServer) EntryAddr() string {
	if s.entryLn == nil {
		return ""
	}
	return s.entryLn.Addr().String()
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
	s.entryLn = entryLn

	go s.acceptControlLoop()
	go s.acceptEntryLoop()
	return nil
}

// Close shuts down all listeners and active sessions cleanly.
func (s *RelayServer) Close() error {
	s.cancel()
	s.quota.PauseAndDrain()
	if s.ctrlLn != nil {
		_ = s.ctrlLn.Close()
	}
	if s.entryLn != nil {
		_ = s.entryLn.Close()
	}
	s.mu.Lock()
	sess := s.activeSession
	s.activeSession = nil
	s.activeCtrlStream = nil
	s.activeResumeCred = ""
	s.activeOperator = ""
	s.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
	}
	return nil
}

// SwitchTarget validates newIP, pauses & drains old streams, activates newIP, and notifies the laptop.
func (s *RelayServer) SwitchTarget(newIP string) error {
	err := s.opts.TargetController.Switch(
		newIP,
		func() { s.quota.PauseAndDrain() },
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
	return err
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
	if !protocol.ConstantTimeEqual(strings.ToUpper(strings.TrimSpace(req.Token)), s.token) {
		blocked := s.authLimiter.RecordFailure(sourceIP)
		s.opts.Logger("control auth failed (invalid token) from %s (blocked=%v)", sourceIP, blocked)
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

	entryPort := 0
	if addr, ok := s.entryLn.Addr().(*net.TCPAddr); ok {
		entryPort = addr.Port
	}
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

func (s *RelayServer) acceptEntryLoop() {
	for {
		conn, err := s.entryLn.Accept()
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
