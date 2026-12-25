package discovery

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

const (
	DiscoverMagic   = "sshtunnel-discover-v1"
	DiscoverVersion = 1
	MaxClockSkew    = 5 * time.Minute
	NonceCacheTTL   = 10 * time.Minute
)

// DiscoverProbe is signed with the administrator's Ed25519 private key.
type DiscoverProbe struct {
	Magic     string `json:"magic"`
	Version   int    `json:"version"`
	Timestamp int64  `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
}

// DiscoverResponse contains strictly sanitized read-only metadata (zero secrets).
type DiscoverResponse struct {
	Hostname     string `json:"hostname"`
	LANIP        string `json:"lan_ip"`
	Operator     string `json:"operator"`
	EntryPort    int    `json:"entry_port"`
	UptimeSec    int64  `json:"uptime_sec"`
	LaptopOnline bool   `json:"laptop_online"`
	ActiveTarget string `json:"active_target"`
}

// GenerateKeyPair creates a new Ed25519 key pair and returns base64-encoded public & private keys.
func GenerateKeyPair() (pubB64 string, privB64 string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("generate Ed25519 keypair: %w", err)
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv), nil
}

// ParsePublicKey decodes a base64 Ed25519 public key.
func ParsePublicKey(pubB64 string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key (expected base64 32 bytes)")
	}
	return ed25519.PublicKey(raw), nil
}

// LoadPrivateKeyFile loads a base64 Ed25519 private key from a local file.
func LoadPrivateKeyFile(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read private key file: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid Ed25519 private key file (expected base64 64 bytes)")
	}
	return ed25519.PrivateKey(raw), nil
}

func signingPayload(magic string, version int, ts int64, nonce string) []byte {
	return []byte(fmt.Sprintf("%s|%d|%d|%s", magic, version, ts, nonce))
}

// BuildSignedProbe creates a fresh Ed25519-signed discovery probe.
func BuildSignedProbe(priv ed25519.PrivateKey, now time.Time) ([]byte, error) {
	var nonceRaw [16]byte
	if _, err := io.ReadFull(rand.Reader, nonceRaw[:]); err != nil {
		return nil, err
	}
	nonce := hex.EncodeToString(nonceRaw[:])
	ts := now.UTC().Unix()
	sig := ed25519.Sign(priv, signingPayload(DiscoverMagic, DiscoverVersion, ts, nonce))
	probe := DiscoverProbe{
		Magic:     DiscoverMagic,
		Version:   DiscoverVersion,
		Timestamp: ts,
		Nonce:     nonce,
		Signature: base64.StdEncoding.EncodeToString(sig),
	}
	return json.Marshal(probe)
}

// StatusProvider supplies live sanitized status for DiscoverResponse.
type StatusProvider func() DiscoverResponse

// Responder listens on UDP and replies only to valid Ed25519-signed discovery probes.
type Responder struct {
	pubKey   ed25519.PublicKey
	provider StatusProvider
	logger   func(format string, args ...any)
	now      func() time.Time

	conn   *net.UDPConn
	ctx    context.Context
	cancel context.CancelFunc

	mu             sync.Mutex
	seenNonces     map[string]time.Time
	lastReplyTimes []time.Time
	maxRepliesSec  int
}

// NewResponder constructs an authenticated UDP discovery responder.
func NewResponder(pubB64 string, provider StatusProvider, logger func(string, ...any)) (*Responder, error) {
	pub, err := ParsePublicKey(pubB64)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = func(string, ...any) {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Responder{
		pubKey:        pub,
		provider:      provider,
		logger:        logger,
		now:           func() time.Time { return time.Now().UTC() },
		ctx:           ctx,
		cancel:        cancel,
		seenNonces:    make(map[string]time.Time),
		maxRepliesSec: 5,
	}, nil
}

// Start binds UDP on listenAddr (e.g. ":7444") and begins serving authenticated probes.
func (r *Responder) Start(listenAddr string) error {
	addr, err := net.ResolveUDPAddr("udp4", listenAddr)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return err
	}
	r.conn = conn
	go r.serveLoop()
	return nil
}

// Addr returns the bound UDP address after Start.
func (r *Responder) Addr() string {
	if r.conn == nil {
		return ""
	}
	return r.conn.LocalAddr().String()
}

// Close stops the discovery responder.
func (r *Responder) Close() error {
	r.cancel()
	if r.conn != nil {
		return r.conn.Close()
	}
	return nil
}

func (r *Responder) serveLoop() {
	buf := make([]byte, 2048)
	for {
		n, remote, err := r.conn.ReadFromUDP(buf)
		if err != nil {
			if r.ctx.Err() != nil {
				return
			}
			continue
		}
		if !r.verifyAndConsume(buf[:n], remote) {
			continue
		}
		resp := r.provider()
		payload, err := json.Marshal(resp)
		if err != nil {
			continue
		}
		_, _ = r.conn.WriteToUDP(payload, remote)
	}
}

func (r *Responder) verifyAndConsume(raw []byte, remote *net.UDPAddr) bool {
	var probe DiscoverProbe
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	if probe.Magic != DiscoverMagic || probe.Version != DiscoverVersion || len(probe.Nonce) < 16 {
		return false
	}

	// Verify Ed25519 signature first before recording nonce or logging skew.
	sigBytes, err := base64.StdEncoding.DecodeString(probe.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return false
	}
	if !ed25519.Verify(r.pubKey, signingPayload(probe.Magic, probe.Version, probe.Timestamp, probe.Nonce), sigBytes) {
		return false
	}

	// Verify ±5 minute timestamp window; log locally on Server A if skewed.
	now := r.now()
	probeTime := time.Unix(probe.Timestamp, 0).UTC()
	skew := now.Sub(probeTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > MaxClockSkew {
		r.logger("discovery probe ignored from %s: clock skew %s exceeds %s", remote.IP.String(), skew.Round(time.Second), MaxClockSkew)
		return false
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Evict expired nonces and reject duplicates.
	for k, exp := range r.seenNonces {
		if now.After(exp) {
			delete(r.seenNonces, k)
		}
	}
	if _, seen := r.seenNonces[probe.Nonce]; seen {
		return false
	}
	r.seenNonces[probe.Nonce] = now.Add(NonceCacheTTL)

	// Response rate limiting (maxRepliesSec per 1s sliding window).
	cutoff := now.Add(-1 * time.Second)
	kept := r.lastReplyTimes[:0]
	for _, ts := range r.lastReplyTimes {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= r.maxRepliesSec {
		r.lastReplyTimes = kept
		return false
	}
	r.lastReplyTimes = append(kept, now)
	return true
}

// ScanOptions configures an administrator discovery scan.
type ScanOptions struct {
	PrivateKey ed25519.PrivateKey
	Port       int
	Targets    []string
	CIDR       string
	RatePerSec int
	Timeout    time.Duration
}

// Scan sends Ed25519-signed probes and collects deduplicated relay status responses.
func Scan(ctx context.Context, opts ScanOptions) ([]DiscoverResponse, error) {
	if len(opts.PrivateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("valid Ed25519 private key is required")
	}
	if opts.Port <= 0 {
		opts.Port = 7444
	}
	if opts.RatePerSec <= 0 {
		opts.RatePerSec = 50
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 2 * time.Second
	}

	dests, err := resolveScanDestinations(opts.Targets, opts.CIDR, opts.Port)
	if err != nil {
		return nil, err
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, fmt.Errorf("open UDP scanner socket: %w", err)
	}
	defer conn.Close()

	var (
		mu      sync.Mutex
		results = make(map[string]DiscoverResponse)
		done    = make(chan struct{})
	)

	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, remote, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			var resp DiscoverResponse
			if err := json.Unmarshal(buf[:n], &resp); err != nil {
				continue
			}
			if resp.LANIP == "" && remote != nil {
				resp.LANIP = remote.IP.String()
			}
			key := fmt.Sprintf("%s|%s|%d", resp.Hostname, resp.LANIP, resp.EntryPort)
			mu.Lock()
			results[key] = resp
			mu.Unlock()
		}
	}()

	interval := time.Second / time.Duration(opts.RatePerSec)
	for i, dst := range dests {
		if ctx.Err() != nil {
			break
		}
		packet, err := BuildSignedProbe(opts.PrivateKey, time.Now().UTC())
		if err != nil {
			return nil, err
		}
		_, _ = conn.WriteToUDP(packet, dst)
		if i+1 < len(dests) && interval > 0 {
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
	}

	waitTimer := time.NewTimer(opts.Timeout)
	select {
	case <-ctx.Done():
		waitTimer.Stop()
	case <-waitTimer.C:
	}
	_ = conn.Close()
	<-done

	mu.Lock()
	list := make([]DiscoverResponse, 0, len(results))
	for _, r := range results {
		list = append(list, r)
	}
	mu.Unlock()

	sort.Slice(list, func(i, j int) bool {
		if list[i].LANIP != list[j].LANIP {
			return list[i].LANIP < list[j].LANIP
		}
		return list[i].Hostname < list[j].Hostname
	})
	return list, nil
}

func resolveScanDestinations(targets []string, cidr string, port int) ([]*net.UDPAddr, error) {
	var out []*net.UDPAddr
	if len(targets) > 0 {
		for _, t := range targets {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}
			ip := net.ParseIP(t)
			if ip == nil || ip.To4() == nil {
				return nil, fmt.Errorf("invalid target IPv4 %q", t)
			}
			out = append(out, &net.UDPAddr{IP: ip.To4(), Port: port})
		}
	}
	if strings.TrimSpace(cidr) != "" {
		ip, ipNet, err := net.ParseCIDR(strings.TrimSpace(cidr))
		if err != nil || ip.To4() == nil {
			return nil, fmt.Errorf("invalid IPv4 CIDR %q", cidr)
		}
		ones, bits := ipNet.Mask.Size()
		if bits != 32 || ones < 16 {
			return nil, fmt.Errorf("CIDR %q is too broad (minimum /16)", cidr)
		}
		start := binary.BigEndian.Uint32(ipNet.IP.To4())
		hostCount := uint32(1) << uint(32-ones)
		for i := uint32(1); i+1 < hostCount; i++ {
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], start+i)
			out = append(out, &net.UDPAddr{IP: net.IPv4(b[0], b[1], b[2], b[3]), Port: port})
		}
	}
	if len(out) == 0 {
		// Default same-subnet broadcast.
		out = append(out, &net.UDPAddr{IP: net.IPv4bcast, Port: port})
	}
	return out, nil
}

// FormatTable renders discovery results as an aligned table.
func FormatTable(w io.Writer, items []DiscoverResponse) {
	if len(items) == 0 {
		fmt.Fprintln(w, "No active relay servers discovered.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "HOSTNAME\tLAN_IP\tOPERATOR\tPORT\tUPTIME\tLAPTOP\tACTIVE_TARGET")
	for _, it := range items {
		op := it.Operator
		if op == "" {
			op = "unknown"
		}
		laptop := "offline"
		if it.LaptopOnline {
			laptop = "online"
		}
		target := it.ActiveTarget
		if target == "" {
			target = "(none)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
			it.Hostname, it.LANIP, op, it.EntryPort, formatUptime(it.UptimeSec), laptop, target)
	}
	_ = tw.Flush()
}

func formatUptime(sec int64) string {
	d := time.Duration(sec) * time.Second
	if d < time.Minute {
		return fmt.Sprintf("%ds", sec)
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	return fmt.Sprintf("%dh%02dm", h, m)
}
