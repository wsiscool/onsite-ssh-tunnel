package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"ssh-tunneling/internal/config"
	"ssh-tunneling/internal/protocol"
	"ssh-tunneling/internal/routing"
)

var (
	ErrFingerprintMismatch = errors.New("TLS certificate fingerprint mismatch; re-enter pairing code")
	ErrAlreadyBound        = errors.New("relay server is already bound by another laptop")
	ErrInvalidToken        = errors.New("invalid pairing token")
	ErrRelayShutdown       = errors.New("relay server shut down")
	ErrReconnectTimeout    = errors.New("relay server unreachable; stopped reconnecting")
)

// LaptopOptions configures a LaptopClient instance.
type LaptopOptions struct {
	RelayAddress         string
	PairingCode          string
	Operator             string
	LocalSSHPort         int
	LocalRDPPort         int
	AllowReverseRDP      bool
	Forwards             []config.PortForward
	StateWriter          *routing.StateWriter
	HeartbeatInterval    time.Duration
	HeartbeatTimeout     time.Duration
	MaxReconnectDuration time.Duration
	OnEvent              func(ev protocol.RPCEvent)
	Logger               func(format string, args ...any)
}

// LaptopClient maintains the persistent tunnel to relay-server and local loopback listeners.
type LaptopClient struct {
	opts     LaptopOptions
	token    string
	fp80     []byte
	relayIP  string
	operator string

	ctx    context.Context
	cancel context.CancelFunc

	mu              sync.Mutex
	session         *yamux.Session
	ctrlStream      net.Conn
	resumeCred      string
	targetIP        string
	status          string
	allowReverseRDP bool
	activeRDPConns  map[io.Closer]struct{}
	listeners       []net.Listener
	wg              sync.WaitGroup
}

// NewLaptopClient validates the pairing code and prepares a LaptopClient.
func NewLaptopClient(opts LaptopOptions) (*LaptopClient, error) {
	token, fp80, err := protocol.ParsePairingCode(opts.PairingCode)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.RelayAddress) == "" {
		return nil, errors.New("relay_address is required")
	}
	if opts.LocalSSHPort <= 0 {
		opts.LocalSSHPort = config.DefaultLaptopSSHPort
	}
	if opts.LocalRDPPort <= 0 {
		opts.LocalRDPPort = config.DefaultLaptopRDPPort
	}
	if len(opts.Forwards) == 0 {
		opts.Forwards = config.DefaultLaptopConfig().Forwards
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 5 * time.Second
	}
	if opts.HeartbeatTimeout <= 0 {
		opts.HeartbeatTimeout = 10 * time.Second
	}
	if opts.MaxReconnectDuration == 0 {
		opts.MaxReconnectDuration = 30 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = func(string, ...any) {}
	}
	relayIP := opts.RelayAddress
	if h, _, err := net.SplitHostPort(opts.RelayAddress); err == nil {
		relayIP = h
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &LaptopClient{
		opts:            opts,
		token:           token,
		fp80:            fp80,
		relayIP:         relayIP,
		operator:        strings.TrimSpace(opts.Operator),
		ctx:             ctx,
		cancel:          cancel,
		status:          routing.StatusOffline,
		allowReverseRDP: opts.AllowReverseRDP,
		activeRDPConns:  make(map[io.Closer]struct{}),
	}, nil
}

// AllowReverseRDP returns the current runtime reverse RDP toggle state.
func (c *LaptopClient) AllowReverseRDP() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allowReverseRDP
}

// SetAllowReverseRDP updates the reverse RDP switch live without reconnecting.
// When turned off, all currently open reverse RDP streams are closed immediately
// without affecting SSH or forward streams. Server A is notified on the control stream.
func (c *LaptopClient) SetAllowReverseRDP(enabled bool) {
	c.mu.Lock()
	c.allowReverseRDP = enabled
	ctrl := c.ctrlStream
	var toClose []io.Closer
	if !enabled {
		for conn := range c.activeRDPConns {
			toClose = append(toClose, conn)
		}
		c.activeRDPConns = make(map[io.Closer]struct{})
	}
	c.mu.Unlock()

	for _, conn := range toClose {
		_ = conn.Close()
	}
	if ctrl != nil {
		en := enabled
		_ = protocol.WriteJSONLine(ctrl, protocol.ControlMessage{
			Type:    protocol.CtrlTypeReverseRDPState,
			Enabled: &en,
		})
	}
}

// Status returns (status, targetIP, relayIP).
func (c *LaptopClient) Status() (string, string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status, c.targetIP, c.relayIP
}

// Start opens local forward listeners and starts the connection/reconnection loop.
func (c *LaptopClient) Start() error {
	for _, f := range c.opts.Forwards {
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", f.LocalPort))
		if err != nil {
			c.cancel()
			c.closeListeners()
			c.wg.Wait()
			return fmt.Errorf("listen local 127.0.0.1:%d: %w", f.LocalPort, err)
		}
		c.listeners = append(c.listeners, ln)
		fwd := f
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.acceptLocalLoop(ln, fwd.TargetPort)
		}()
	}

	if c.opts.StateWriter != nil {
		c.opts.StateWriter.StartPeriodic(c.ctx, routing.DefaultRefreshInterval)
	}

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.connectLoop()
	}()
	return nil
}

// Stop sends an explicit disconnect, closes all listeners and sessions, and deletes current-target.json.
func (c *LaptopClient) Stop() {
	c.mu.Lock()
	ctrl := c.ctrlStream
	sess := c.session
	c.mu.Unlock()

	if ctrl != nil {
		_ = ctrl.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		_ = protocol.WriteJSONLine(ctrl, protocol.ControlMessage{Type: protocol.CtrlTypeDisconnect})
	}
	c.cancel()
	c.closeListeners()
	if sess != nil {
		_ = sess.Close()
	}
	c.wg.Wait()
	if c.opts.StateWriter != nil {
		_ = c.opts.StateWriter.Remove()
	}
	c.mu.Lock()
	c.status = routing.StatusOffline
	c.targetIP = ""
	c.mu.Unlock()
	c.emit(protocol.RPCEvent{
		Type:     "state",
		Status:   routing.StatusOffline,
		RelayIP:  c.relayIP,
		Operator: c.operator,
		Forwards: c.opts.Forwards,
	})
}

func (c *LaptopClient) closeListeners() {
	c.mu.Lock()
	lns := c.listeners
	c.listeners = nil
	c.mu.Unlock()
	for _, ln := range lns {
		_ = ln.Close()
	}
}

func (c *LaptopClient) connectLoop() {
	backoff := 500 * time.Millisecond
	const maxBackoff = 5 * time.Second
	var reconnectStart time.Time

	for {
		if c.ctx.Err() != nil {
			return
		}
		wasOnline, err := c.runOnce()
		if c.ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrFingerprintMismatch) {
			c.closeListeners()
			c.setState(routing.StatusOffline, "", "fingerprint_mismatch", err.Error())
			return
		}
		if errors.Is(err, ErrInvalidToken) {
			c.closeListeners()
			c.setState(routing.StatusOffline, "", protocol.AuthErrInvalidToken, err.Error())
			return
		}
		if errors.Is(err, ErrAlreadyBound) {
			c.closeListeners()
			c.setState(routing.StatusOffline, "", protocol.AuthErrAlreadyBound, err.Error())
			return
		}
		if errors.Is(err, ErrRelayShutdown) {
			c.closeListeners()
			c.setState(routing.StatusOffline, "", "relay_shutdown", err.Error())
			return
		}

		if wasOnline || reconnectStart.IsZero() {
			reconnectStart = time.Now()
			backoff = 500 * time.Millisecond
		}
		if c.opts.MaxReconnectDuration > 0 && time.Since(reconnectStart) >= c.opts.MaxReconnectDuration {
			c.closeListeners()
			c.setState(routing.StatusOffline, "", "reconnect_timeout", ErrReconnectTimeout.Error())
			return
		}

		c.mu.Lock()
		prevTarget := c.targetIP
		c.mu.Unlock()
		c.setState(routing.StatusReconnecting, prevTarget, "", fmt.Sprintf("reconnecting after error: %v", err))

		timer := time.NewTimer(backoff)
		select {
		case <-c.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (c *LaptopClient) runOnce() (bool, error) {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 15 * time.Second}
	tlsCfg := &tls.Config{
		InsecureSkipVerify: true, // Ephemeral self-signed cert over direct Ethernet link; verified via 4-digit pairing code (and optional fp80 if provided)
		MinVersion:         tls.VersionTLS13,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(c.fp80) == 0 {
				return nil
			}
			if len(cs.PeerCertificates) == 0 {
				return ErrFingerprintMismatch
			}
			if !protocol.VerifyCertFingerprint(cs.PeerCertificates[0].Raw, c.fp80) {
				return ErrFingerprintMismatch
			}
			return nil
		},
	}
	tlsDialer := &tls.Dialer{
		NetDialer: dialer,
		Config:    tlsCfg,
	}
	conn, err := tlsDialer.DialContext(c.ctx, "tcp4", c.opts.RelayAddress)
	if err != nil {
		if errors.Is(err, ErrFingerprintMismatch) {
			return false, ErrFingerprintMismatch
		}
		return false, err
	}
	stopCloseOnCancel := context.AfterFunc(c.ctx, func() {
		_ = conn.Close()
	})
	defer stopCloseOnCancel()

	ycfg := yamux.DefaultConfig()
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = c.opts.HeartbeatInterval
	ycfg.ConnectionWriteTimeout = c.opts.HeartbeatTimeout
	ycfg.LogOutput = io.Discard

	sess, err := yamux.Client(conn, ycfg)
	if err != nil {
		_ = conn.Close()
		return false, err
	}

	ctrlStream, err := sess.Open()
	if err != nil {
		_ = sess.Close()
		return false, err
	}

	c.mu.Lock()
	resumeCred := c.resumeCred
	curAllowRDP := c.allowReverseRDP
	c.mu.Unlock()

	if err := protocol.WriteJSONLine(ctrlStream, protocol.AuthRequest{
		Token:             c.token,
		ResumeCredential:  resumeCred,
		Operator:          c.operator,
		Version:           protocol.ProtocolVersion,
		Capabilities:      []string{protocol.CapReverseRDP},
		ReverseRDPEnabled: curAllowRDP,
	}); err != nil {
		_ = sess.Close()
		return false, err
	}

	_ = ctrlStream.SetReadDeadline(time.Now().Add(10 * time.Second))
	var resp protocol.AuthResponse
	if err := protocol.ReadJSONLine(ctrlStream, &resp); err != nil {
		_ = sess.Close()
		return false, err
	}
	_ = ctrlStream.SetReadDeadline(time.Time{})

	if !resp.OK {
		_ = sess.Close()
		switch resp.Code {
		case protocol.AuthErrAlreadyBound:
			return false, ErrAlreadyBound
		case protocol.AuthErrInvalidToken:
			return false, ErrInvalidToken
		default:
			return false, fmt.Errorf("relay auth failed: %s", resp.Error)
		}
	}

	c.mu.Lock()
	if c.ctx.Err() != nil {
		c.mu.Unlock()
		_ = sess.Close()
		return false, c.ctx.Err()
	}
	c.session = sess
	c.ctrlStream = ctrlStream
	c.resumeCred = resp.ResumeCredential
	c.targetIP = resp.TargetIP
	c.mu.Unlock()

	c.setState(routing.StatusOnline, resp.TargetIP, "", "")

	// Watch control stream for TargetChanged and RelayShutdown events.
	ctrlDone := make(chan struct{})
	var relayShutdownMu sync.Mutex
	relayShutdown := false
	go func() {
		defer close(ctrlDone)
		for {
			var msg protocol.ControlMessage
			if err := protocol.ReadJSONLine(ctrlStream, &msg); err != nil {
				return
			}
			switch msg.Type {
			case protocol.CtrlTypeTargetChanged:
				if msg.TargetIP != "" {
					c.mu.Lock()
					c.targetIP = msg.TargetIP
					c.mu.Unlock()
					c.setState(routing.StatusOnline, msg.TargetIP, "", "")
					c.emit(protocol.RPCEvent{
						Type:     "target_changed",
						Status:   routing.StatusOnline,
						TargetIP: msg.TargetIP,
						RelayIP:  c.relayIP,
						Forwards: c.opts.Forwards,
					})
				}
			case protocol.CtrlTypeRelayShutdown:
				relayShutdownMu.Lock()
				relayShutdown = true
				relayShutdownMu.Unlock()
				_ = sess.Close()
				return
			}
		}
	}()

	// Accept reverse SSH streams opened by Server A.
	for {
		stream, err := sess.Accept()
		if err != nil {
			break
		}
		go c.handleReverseStream(stream)
	}

	_ = sess.Close()
	<-ctrlDone

	c.mu.Lock()
	if c.session == sess {
		c.session = nil
		c.ctrlStream = nil
	}
	c.mu.Unlock()

	relayShutdownMu.Lock()
	wasShutdown := relayShutdown
	relayShutdownMu.Unlock()
	if wasShutdown {
		return true, ErrRelayShutdown
	}
	return true, errors.New("tunnel session closed")
}

func (c *LaptopClient) handleReverseStream(stream net.Conn) {
	defer stream.Close()

	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	var hdr protocol.StreamHeader
	if err := protocol.ReadJSONLine(stream, &hdr); err != nil {
		return
	}
	_ = stream.SetReadDeadline(time.Time{})
	if hdr.Dir != protocol.DirReverse {
		return
	}

	var targetLocalPort int
	isRDP := false
	switch hdr.LocalPort {
	case 22:
		targetLocalPort = c.opts.LocalSSHPort
	case 3389:
		if !c.AllowReverseRDP() {
			c.opts.Logger("rejected reverse RDP stream: allow_reverse_rdp is disabled")
			return
		}
		targetLocalPort = c.opts.LocalRDPPort
		isRDP = true
	default:
		c.opts.Logger("rejected reverse stream for disallowed local_port=%d", hdr.LocalPort)
		return
	}

	localAddr := fmt.Sprintf("127.0.0.1:%d", targetLocalPort)
	localConn, err := net.DialTimeout("tcp4", localAddr, 5*time.Second)
	if err != nil {
		c.opts.Logger("dial laptop local %s failed: %v", localAddr, err)
		return
	}
	defer localConn.Close()
	EnableTCPKeepAlive(localConn)

	if isRDP {
		c.mu.Lock()
		if !c.allowReverseRDP {
			c.mu.Unlock()
			c.opts.Logger("rejected reverse RDP stream: allow_reverse_rdp turned off during dial")
			return
		}
		c.activeRDPConns[stream] = struct{}{}
		c.activeRDPConns[localConn] = struct{}{}
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			delete(c.activeRDPConns, stream)
			delete(c.activeRDPConns, localConn)
			c.mu.Unlock()
		}()
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = CopyChunked(c.ctx, localConn, stream, nil)
		_ = localConn.Close()
	}()
	go func() {
		defer wg.Done()
		_, _ = CopyChunked(c.ctx, stream, localConn, nil)
		_ = stream.Close()
	}()
	wg.Wait()
}

func (c *LaptopClient) acceptLocalLoop(ln net.Listener, targetPort int) {
	for {
		localConn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || c.ctx.Err() != nil {
				return
			}
			sleepCtx(c.ctx, 50*time.Millisecond)
			continue
		}
		go c.handleLocalForward(localConn, targetPort)
	}
}

func (c *LaptopClient) handleLocalForward(localConn net.Conn, targetPort int) {
	defer localConn.Close()
	EnableTCPKeepAlive(localConn)

	c.mu.Lock()
	sess := c.session
	c.mu.Unlock()
	if sess == nil || sess.IsClosed() {
		return
	}

	stream, err := sess.Open()
	if err != nil {
		return
	}
	defer stream.Close()

	// Forward header carries ONLY TargetPort; Server A resolves target_ip authoritatively.
	if err := protocol.WriteJSONLine(stream, protocol.StreamHeader{
		Dir:        protocol.DirForward,
		TargetPort: targetPort,
	}); err != nil {
		return
	}
	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	var reply protocol.StreamReply
	if err := protocol.ReadJSONLine(stream, &reply); err != nil || !reply.OK {
		return
	}
	_ = stream.SetReadDeadline(time.Time{})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = CopyChunked(c.ctx, stream, localConn, nil)
		_ = stream.Close()
	}()
	go func() {
		defer wg.Done()
		_, _ = CopyChunked(c.ctx, localConn, stream, nil)
		_ = localConn.Close()
	}()
	wg.Wait()
}

func (c *LaptopClient) setState(status, targetIP, code, errMsg string) {
	c.mu.Lock()
	c.status = status
	if targetIP != "" {
		c.targetIP = targetIP
	}
	curTarget := c.targetIP
	c.mu.Unlock()

	if c.opts.StateWriter != nil {
		_ = c.opts.StateWriter.Update(status, curTarget, c.relayIP, c.opts.Forwards)
	}
	c.emit(protocol.RPCEvent{
		Type:     "state",
		Status:   status,
		TargetIP: curTarget,
		RelayIP:  c.relayIP,
		Operator: c.operator,
		Forwards: c.opts.Forwards,
		Code:     code,
		Error:    errMsg,
	})
}

func (c *LaptopClient) emit(ev protocol.RPCEvent) {
	if c.opts.OnEvent != nil {
		c.opts.OnEvent(ev)
	}
}
