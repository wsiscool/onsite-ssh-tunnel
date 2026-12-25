package protocol

import (
	"bytes"
	"strings"
	"testing"
)

func TestPairingCodeFormatParseAndFingerprintVerification(t *testing.T) {
	cert, sum, err := GenerateEphemeralCert()
	if err != nil {
		t.Fatalf("GenerateEphemeralCert: %v", err)
	}
	token, err := GenerateRandomToken()
	if err != nil {
		t.Fatalf("GenerateRandomToken: %v", err)
	}
	if len(token) != 8 {
		t.Fatalf("expected 8-char base32 token, got %q", token)
	}

	code, err := FormatPairingCode(token, sum)
	if err != nil {
		t.Fatalf("FormatPairingCode: %v", err)
	}
	// WD-XXXX-XXXX-XXXX-XXXX-XXXX-XXXX => 3 + 6*4 + 5 = 32 chars
	if len(code) != 32 || !strings.HasPrefix(code, "WD-") {
		t.Fatalf("unexpected pairing code format: %q", code)
	}

	parsedToken, fp80, err := ParsePairingCode(strings.ToLower(code))
	if err != nil {
		t.Fatalf("ParsePairingCode: %v", err)
	}
	if parsedToken != token {
		t.Fatalf("token mismatch: got %q want %q", parsedToken, token)
	}
	if !VerifyCertFingerprint(cert.Certificate[0], fp80) {
		t.Fatal("expected certificate fingerprint verification to succeed")
	}

	otherCert, _, err := GenerateEphemeralCert()
	if err != nil {
		t.Fatalf("GenerateEphemeralCert #2: %v", err)
	}
	if VerifyCertFingerprint(otherCert.Certificate[0], fp80) {
		t.Fatal("expected different certificate to fail fingerprint verification")
	}
}

func TestInvalidPairingCodeRejected(t *testing.T) {
	for _, bad := range []string{"", "XX-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA", "WD-1234", "WD-0000-0000-0000-0000-0000-0000"} {
		if _, _, err := ParsePairingCode(bad); err == nil {
			t.Fatalf("expected error for invalid pairing code %q", bad)
		}
	}
}

func TestJSONLineRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	want := StreamHeader{Dir: DirForward, TargetPort: 3306}
	if err := WriteJSONLine(&buf, want); err != nil {
		t.Fatalf("WriteJSONLine: %v", err)
	}
	if strings.Contains(buf.String(), "target_ip") {
		t.Fatalf("forward stream header must not include target_ip: %s", buf.String())
	}
	var got StreamHeader
	if err := ReadJSONLine(&buf, &got); err != nil {
		t.Fatalf("ReadJSONLine: %v", err)
	}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestRPCEventOKFalseIsSerialized(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteJSONLine(&buf, RPCEvent{Type: "response", ID: "1", OK: false, Error: "bad pairing code"}); err != nil {
		t.Fatalf("WriteJSONLine: %v", err)
	}
	if !strings.Contains(buf.String(), `"ok":false`) {
		t.Fatalf("expected JSON response to explicitly include \"ok\":false, got: %s", buf.String())
	}
}
