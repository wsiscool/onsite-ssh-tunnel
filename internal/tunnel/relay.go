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
	RDPEntryAddr       string // Optional static reverse RDP entry bind address (empty = disabled unless AutoRDPEntryPort > 0)
	AutoRDPEntryPort   int    // When > 0 and RDPEntryAddr == "", automatically start/stop reverse RDP listener following laptop toggle
	OnRDPAutoChange    func(enabled bool, addr string)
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

	entryMu      sync.Mutex
	entryLn      net.Listener
	entryBindIP  string
	entryPort    int
	rdpEntryLn   net.Listener
	rdpEntryPort int

	rdpConnsMu     sync.Mutex
	activeRDPConns map[io.Closer]struct{}

	mu                      sync.Mutex
	token                   string
	pairingCode             string
	globalAuthFailures      int
	activeSession           *yamux.Session
	activeCtrlStream        net.Conn
	activeResumeCred        string
	activeOperator          string
	activeCaps              map[string]bool
	activeReverseRDPEnabled bool
	activeSessionID         uint64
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
		activeRDPConns:        make(map[io.Closer]struct{}),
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

// RDPEntryAddr returns the bound reverse RDP entry listener address, or "" if disabled.
func (s *RelayServer) RDPEntryAddr() string {
	s.entryMu.Lock()
	defer s.entryMu.Unlock()
	if s.rdpEntryLn == nil {
		return ""
	}
	return s.rdpEntryLn.Addr().String()
}

// RDPEntryPort returns the active reverse RDP entry port, or 0 if disabled.
func (s *RelayServer) RDPEntryPort() int {
	s.entryMu.Lock()
	defer s.entryMu.Unlock()
	if s.rdpEntryLn == nil {
		return 0
	}
	return s.rdpEntryPort
}

// RDPSessionState returns (laptopSupportsReverseRDP, laptopReverseRDPEnabled) for the active session.
func (s *RelayServer) RDPSessionState() (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSession == nil || s.activeSession.IsClosed() {
		return false, false
	}
	return s.activeCaps[protocol.CapReverseRDP], s.activeReverseRDPEnabled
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
	go s.acceptEntryLoop(entryLn, 22)

	if strings.TrimSpace(s.opts.RDPEntryAddr) != "" {
		rdpLn, err := net.Listen("tcp4", s.opts.RDPEntryAddr)
		if err != nil {
			_ = s.ctrlLn.Close()
			_ = entryLn.Close()
			return fmt.Errorf("listen rdp entry %s: %w", s.opts.RDPEntryAddr, err)
		}
		s.entryMu.Lock()
		s.rdpEntryLn = rdpLn
		if addr, ok := rdpLn.Addr().(*net.TCPAddr); ok {
			s.rdpEntryPort = addr.Port
		}
		s.entryMu.Unlock()
		go s.acceptEntryLoop(rdpLn, 3389)
	}
	return nil
}

// EnableRDPEntry dynamically starts (or re-ports) the reverse RDP entry listener on the current entryBindIP.
func (s *RelayServer) EnableRDPEntry(port int) error {
	if port <= 0 || port > 65535 {
		return fmt.Errorf("invalid rdp_entry_port %d", port)
	}
	s.entryMu.Lock()
	defer s.entryMu.Unlock()

	if s.entryBindIP == "" {
		return errors.New("relay server is not started")
	}
	if s.rdpEntryLn != nil && s.rdpEntryPort == port {
		return nil
	}
	if s.rdpEntryLn != nil {
		_ = s.rdpEntryLn.Close()
		s.rdpEntryLn = nil
		s.rdpEntryPort = 0
	}
	addr := fmt.Sprintf("%s:%d", s.entryBindIP, port)
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return fmt.Errorf("listen rdp entry %s: %w", addr, err)
	}
	s.rdpEntryLn = ln
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.rdpEntryPort = tcpAddr.Port
	} else {
		s.rdpEntryPort = port
	}
	s.opts.Logger("reverse RDP entry enabled on %s", ln.Addr().String())
	go s.acceptEntryLoop(ln, 3389)
	return nil
}

// DisableRDPEntry dynamically stops the reverse RDP entry listener and closes active RDP streams
// without disrupting SSH or forward streams.
func (s *RelayServer) DisableRDPEntry() error {
	s.entryMu.Lock()
	ln := s.rdpEntryLn
	s.rdpEntryLn = nil
	s.rdpEntryPort = 0
	s.entryMu.Unlock()

	if ln != nil {
		_ = ln.Close()
		s.opts.Logger("reverse RDP entry disabled")
	}
	s.closeActiveRDPConns()
	return nil
}

func (s *RelayServer) trackRDPConns(c1, c2 io.Closer) {
	s.rdpConnsMu.Lock()
	if c1 != nil {
		s.activeRDPConns[c1] = struct{}{}
	}
	if c2 != nil {
		s.activeRDPConns[c2] = struct{}{}
	}
	s.rdpConnsMu.Unlock()
}

func (s *RelayServer) untrackRDPConns(c1, c2 io.Closer) {
	s.rdpConnsMu.Lock()
	if c1 != nil {
		delete(s.activeRDPConns, c1)
	}
	if c2 != nil {
		delete(s.activeRDPConns, c2)
	}
	s.rdpConnsMu.Unlock()
}

func (s *RelayServer) closeActiveRDPConns() {
	s.rdpConnsMu.Lock()
	conns := make([]io.Closer, 0, len(s.activeRDPConns))
	for c := range s.activeRDPConns {
		conns = append(conns, c)
	}
	s.activeRDPConns = make(map[io.Closer]struct{})
	s.rdpConnsMu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}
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
	if s.rdpEntryLn != nil {
		_ = s.rdpEntryLn.Close()
		s.rdpEntryLn = nil
		s.rdpEntryPort = 0
	}
	s.entryMu.Unlock()
	s.closeActiveRDPConns()
	s.mu.Lock()
	sess := s.activeSession
	ctrl := s.activeCtrlStream
	s.activeSession = nil
	s.activeCtrlStream = nil
	s.activeResumeCred = ""
	s.activeOperator = ""
	s.activeCaps = nil
	s.activeReverseRDPEnabled = false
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
	oldRDPLn := s.rdpEntryLn
	rdpPort := s.rdpEntryPort

	_ = oldLn.Close()
	if oldRDPLn != nil {
		_ = oldRDPLn.Close()
	}

	newAddr := fmt.Sprintf("%s:%d", newBindIP, port)
	newLn, err := net.Listen("tcp4", newAddr)
	if err != nil {
		// Best-effort restore of previous listeners so the old target remains reachable.
		if restored, rerr := net.Listen("tcp4", fmt.Sprintf("%s:%d", oldBindIP, port)); rerr == nil {
			s.entryLn = restored
			go s.acceptEntryLoop(restored, 22)
		} else {
			s.entryLn = nil
		}
		if oldRDPLn != nil && rdpPort > 0 {
			if restoredRDP, rerr := net.Listen("tcp4", fmt.Sprintf("%s:%d", oldBindIP, rdpPort)); rerr == nil {
				s.rdpEntryLn = restoredRDP
				go s.acceptEntryLoop(restoredRDP, 3389)
			} else {
				s.rdpEntryLn = nil
			}
		}
		return fmt.Errorf("rebind entry listener to %s: %w", newAddr, err)
	}

	var newRDPLn net.Listener
	if oldRDPLn != nil && rdpPort > 0 {
		newRDPAddr := fmt.Sprintf("%s:%d", newBindIP, rdpPort)
		var rerr error
		newRDPLn, rerr = net.Listen("tcp4", newRDPAddr)
		if rerr != nil {
			_ = newLn.Close()
			if restored, err2 := net.Listen("tcp4", fmt.Sprintf("%s:%d", oldBindIP, port)); err2 == nil {
				s.entryLn = restored
				go s.acceptEntryLoop(restored, 22)
			} else {
				s.entryLn = nil
			}
			if restoredRDP, err2 := net.Listen("tcp4", fmt.Sprintf("%s:%d", oldBindIP, rdpPort)); err2 == nil {
				s.rdpEntryLn = restoredRDP
				go s.acceptEntryLoop(restoredRDP, 3389)
			} else {
				s.rdpEntryLn = nil
			}
			return fmt.Errorf("rebind rdp entry listener to %s: %w", newRDPAddr, rerr)
		}
	}

	s.entryLn = newLn
	s.entryBindIP = newBindIP
	s.opts.Logger("entry listener rebound from %s:%d to %s:%d", oldBindIP, port, newBindIP, port)
	go s.acceptEntryLoop(newLn, 22)
	if newRDPLn != nil {
		s.rdpEntryLn = newRDPLn
		s.opts.Logger("rdp entry listener rebound from %s:%d to %s:%d", oldBindIP, rdpPort, newBindIP, rdpPort)
		go s.acceptEntryLoop(newRDPLn, 3389)
	}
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

	caps := make(map[string]bool, len(req.Capabilities))
	for _, capName := range req.Capabilities {
		caps[strings.TrimSpace(capName)] = true
	}

	s.activeSessionID++
	myID = s.activeSessionID
	s.activeSession = sess
	s.activeCtrlStream = ctrlStream
	s.activeResumeCred = resumeCred
	s.activeOperator = operator
	s.activeCaps = caps
	s.activeReverseRDPEnabled = req.ReverseRDPEnabled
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

	if s.opts.AutoRDPEntryPort > 0 && caps[protocol.CapReverseRDP] && req.ReverseRDPEnabled {
		if err := s.EnableRDPEntry(s.opts.AutoRDPEntryPort); err != nil {
			s.opts.Logger("auto-enable reverse RDP on port %d failed: %v", s.opts.AutoRDPEntryPort, err)
		} else if s.opts.OnRDPAutoChange != nil {
			s.opts.OnRDPAutoChange(true, s.RDPEntryAddr())
		}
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
			if msg.Type == protocol.CtrlTypeReverseRDPState && msg.Enabled != nil {
				en := *msg.Enabled
				s.mu.Lock()
				isCurrent := s.activeSessionID == myID
				if isCurrent {
					s.activeReverseRDPEnabled = en
				}
				s.mu.Unlock()
				s.opts.Logger("laptop updated reverse_rdp_enabled=%v (operator=%s)", en, operator)
				if isCurrent && s.opts.AutoRDPEntryPort > 0 && strings.TrimSpace(s.opts.RDPEntryAddr) == "" {
					if en {
						if err := s.EnableRDPEntry(s.opts.AutoRDPEntryPort); err != nil {
							s.opts.Logger("auto-enable reverse RDP on port %d failed: %v", s.opts.AutoRDPEntryPort, err)
						} else if s.opts.OnRDPAutoChange != nil {
							s.opts.OnRDPAutoChange(true, s.RDPEntryAddr())
						}
					} else {
						_ = s.DisableRDPEntry()
						if s.opts.OnRDPAutoChange != nil {
							s.opts.OnRDPAutoChange(false, "")
						}
					}
				}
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
	s.activeCaps = nil
	s.activeReverseRDPEnabled = false
	s.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	if s.opts.AutoRDPEntryPort > 0 && strings.TrimSpace(s.opts.RDPEntryAddr) == "" && s.RDPEntryPort() > 0 {
		_ = s.DisableRDPEntry()
		if s.opts.OnRDPAutoChange != nil {
			s.opts.OnRDPAutoChange(false, "")
		}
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

func (s *RelayServer) acceptEntryLoop(ln net.Listener, localPort int) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || s.ctx.Err() != nil {
				return
			}
			sleepCtx(s.ctx, 50*time.Millisecond)
			continue
		}
		go s.handleEntryConn(conn, localPort)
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

func (s *RelayServer) handleEntryConn(conn net.Conn, localPort int) {
	defer conn.Close()
	EnableTCPKeepAlive(conn)

	srcIP := extractIP(conn.RemoteAddr())
	expectedTarget := s.opts.TargetController.Current()
	if srcIP != expectedTarget {
		s.opts.Logger("entry(port=%d) rejected: source IP %s != target_ip %s", localPort, srcIP, expectedTarget)
		return
	}

	s.mu.Lock()
	sess := s.activeSession
	hasRDPCap := s.activeCaps[protocol.CapReverseRDP]
	rdpEnabled := s.activeReverseRDPEnabled
	s.mu.Unlock()
	if sess == nil || sess.IsClosed() {
		s.opts.Logger("entry(port=%d) rejected from %s: no laptop bound", localPort, srcIP)
		return
	}

	if localPort == 3389 {
		if !hasRDPCap {
			s.opts.Logger("entry(rdp) rejected from %s: laptop version too old, reverse RDP unsupported / 笔记本版本过旧，不支持远程桌面", srcIP)
			return
		}
		if !rdpEnabled {
			s.opts.Logger("entry(rdp) rejected from %s: laptop has reverse RDP disabled / 笔记本未开启远程桌面开关", srcIP)
			return
		}
	}

	stream, err := sess.Open()
	if err != nil {
		s.opts.Logger("entry(port=%d) open stream failed: %v", localPort, err)
		return
	}
	defer stream.Close()

	if s.opts.BeforeReverseAcquire != nil {
		s.opts.BeforeReverseAcquire()
	}

	if err := s.quota.AcquireReverse(conn, stream); err != nil {
		s.opts.Logger("entry(port=%d) rejected from %s: %v", localPort, srcIP, err)
		return
	}
	defer s.quota.ReleaseReverse(conn, stream)

	// Re-check target_ip after acquiring quota so connections from an old target never leak past SwitchTarget.
	if current := s.opts.TargetController.Current(); current != expectedTarget {
		s.opts.Logger("entry(port=%d) rejected from %s: target changed to %s", localPort, srcIP, current)
		return
	}

	if localPort == 3389 {
		s.trackRDPConns(conn, stream)
		defer s.untrackRDPConns(conn, stream)
	}

	if s.opts.IdleTracker != nil {
		s.opts.IdleTracker.OnStreamOpen()
		defer s.opts.IdleTracker.OnStreamClose()
	}

	if err := protocol.WriteJSONLine(stream, protocol.StreamHeader{
		Dir:       protocol.DirReverse,
		LocalPort: localPort,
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
