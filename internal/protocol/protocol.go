package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"

	"ssh-tunneling/internal/config"
)

const (
	ProtocolVersion = "1"

	AuthErrInvalidToken = "invalid_token"
	AuthErrAlreadyBound = "already_bound"
	AuthErrRateLimited  = "rate_limited"

	DirReverse = "reverse"
	DirForward = "forward"

	CtrlTypeTargetChanged   = "target_changed"
	CtrlTypeDisconnect      = "disconnect"
	CtrlTypeRelayShutdown   = "relay_shutdown"
	CtrlTypeReverseRDPState = "reverse_rdp_state"

	CapReverseRDP = "reverse_rdp"
)

// GenerateEphemeralCert creates a fresh in-memory ECDSA P-256 self-signed TLS certificate
// and returns the certificate along with its SHA-256 fingerprint.
func GenerateEphemeralCert() (tls.Certificate, [32]byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, [32]byte{}, fmt.Errorf("generate ECDSA key: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, [32]byte{}, fmt.Errorf("generate serial: %w", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: "ssh-tunnel-relay",
		},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(72 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, [32]byte{}, fmt.Errorf("create certificate: %w", err)
	}
	sum := sha256.Sum256(der)
	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	return tlsCert, sum, nil
}

// GenerateRandomToken returns a 4-digit numeric pairing code (0000-9999).
func GenerateRandomToken() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", fmt.Errorf("generate pairing code: %w", err)
	}
	return fmt.Sprintf("%04d", n.Int64()), nil
}

// GenerateResumeCredential returns a 32-byte random hex-encoded resume credential.
func GenerateResumeCredential() (string, error) {
	var raw [32]byte
	if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
		return "", fmt.Errorf("generate resume credential: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// FormatPairingCode validates and returns the 4-digit numeric pairing code.
func FormatPairingCode(token string, _ [32]byte) (string, error) {
	code, _, err := ParsePairingCode(token)
	if err != nil {
		return "", err
	}
	return code, nil
}

// ParsePairingCode validates a 4-digit numeric pairing code (0000-9999).
func ParsePairingCode(code string) (string, []byte, error) {
	clean := strings.TrimSpace(code)
	if len(clean) != 4 {
		return "", nil, fmt.Errorf("pairing code must be 4 digits (e.g. 4829), got %d characters", len(clean))
	}
	for i := 0; i < 4; i++ {
		if clean[i] < '0' || clean[i] > '9' {
			return "", nil, errors.New("pairing code must contain only 4 digits (0-9)")
		}
	}
	return clean, nil, nil
}

// VerifyCertFingerprint checks whether the first 80 bits of SHA-256(certDER) match expectedFP80.
func VerifyCertFingerprint(certDER []byte, expectedFP80 []byte) bool {
	if len(expectedFP80) != 10 || len(certDER) == 0 {
		return false
	}
	sum := sha256.Sum256(certDER)
	return subtle.ConstantTimeCompare(sum[:10], expectedFP80) == 1
}

// ConstantTimeEqual compares two strings in constant time.
func ConstantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// AuthRequest is sent on the first yamux stream after TLS fingerprint verification succeeds.
type AuthRequest struct {
	Token             string   `json:"token"`
	ResumeCredential  string   `json:"resume_credential,omitempty"`
	Operator          string   `json:"operator,omitempty"`
	Version           string   `json:"version"`
	Capabilities      []string `json:"capabilities,omitempty"`
	ReverseRDPEnabled bool     `json:"reverse_rdp_enabled,omitempty"`
}

// AuthResponse is returned by relay-server on the first yamux stream.
type AuthResponse struct {
	OK               bool     `json:"ok"`
	Error            string   `json:"error,omitempty"`
	Code             string   `json:"code,omitempty"`
	ResumeCredential string   `json:"resume_credential,omitempty"`
	TargetIP         string   `json:"target_ip,omitempty"`
	RelayHostname    string   `json:"relay_hostname,omitempty"`
	RelayLANIPs      []string `json:"relay_lan_ips,omitempty"`
	EntryPort        int      `json:"entry_port,omitempty"`
}

// ControlMessage is exchanged on the persistent control stream after auth.
type ControlMessage struct {
	Type     string `json:"type"`
	TargetIP string `json:"target_ip,omitempty"`
	Enabled  *bool  `json:"enabled,omitempty"`
}

// StreamHeader prefixes each yamux data stream.
// Forward streams carry only TargetPort; Server A always resolves the destination to its active target_ip.
type StreamHeader struct {
	Dir        string `json:"dir"`
	LocalPort  int    `json:"local_port,omitempty"`
	TargetPort int    `json:"target_port,omitempty"`
}

// StreamReply is sent by relay-server in response to a forward StreamHeader.
type StreamReply struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// RPCCommand is received on stdin in `tunnel-laptop --stdio-rpc` mode.
type RPCCommand struct {
	ID              string               `json:"id,omitempty"`
	Method          string               `json:"method"` // connect | disconnect | status | shutdown | set_allow_reverse_rdp
	RelayAddress    string               `json:"relay_address,omitempty"`
	PairingCode     string               `json:"pairing_code,omitempty"`
	Operator        string               `json:"operator,omitempty"`
	LocalSSHPort    int                  `json:"local_ssh_port,omitempty"`
	LocalRDPPort    int                  `json:"local_rdp_port,omitempty"`
	AllowReverseRDP bool                 `json:"allow_reverse_rdp,omitempty"`
	Forwards        []config.PortForward `json:"forwards,omitempty"`
}

// RPCEvent is emitted on stdout in `tunnel-laptop --stdio-rpc` mode.
type RPCEvent struct {
	Type     string               `json:"type"` // response | state | target_changed | error | log
	ID       string               `json:"id,omitempty"`
	OK       bool                 `json:"ok"`
	Status   string               `json:"status,omitempty"` // online | reconnecting | offline
	TargetIP string               `json:"target_ip,omitempty"`
	RelayIP  string               `json:"relay_ip,omitempty"`
	Operator string               `json:"operator,omitempty"`
	Forwards []config.PortForward `json:"forwards,omitempty"`
	Code     string               `json:"code,omitempty"`
	Error    string               `json:"error,omitempty"`
	Message  string               `json:"message,omitempty"`
}

// WriteJSONLine writes a single compact JSON line terminated by '\n'.
func WriteJSONLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

// ReadJSONLine reads a single '\n'-terminated JSON line (bounded to 64 KiB).
func ReadJSONLine(r io.Reader, v any) error {
	var buf []byte
	var b [1]byte
	for len(buf) < 64*1024 {
		n, err := r.Read(b[:])
		if n > 0 {
			if b[0] == '\n' {
				return json.Unmarshal(buf, v)
			}
			buf = append(buf, b[0])
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return json.Unmarshal(buf, v)
			}
			return err
		}
	}
	return errors.New("JSON line exceeds 64 KiB limit")
}
