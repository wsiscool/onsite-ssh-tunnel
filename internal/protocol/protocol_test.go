package protocol

import (
	"bytes"
	"strings"
	"testing"
)

func TestFourDigitPairingCodeFormatAndParse(t *testing.T) {
	_, sum, err := GenerateEphemeralCert()
	if err != nil {
		t.Fatalf("GenerateEphemeralCert: %v", err)
	}
	token, err := GenerateRandomToken()
	if err != nil {
		t.Fatalf("GenerateRandomToken: %v", err)
	}
	if len(token) != 4 {
		t.Fatalf("expected 4-digit pairing code, got %q", token)
	}

	code, err := FormatPairingCode(token, sum)
	if err != nil {
		t.Fatalf("FormatPairingCode: %v", err)
	}
	if code != token {
		t.Fatalf("expected %q, got %q", token, code)
	}

	parsedToken, fp, err := ParsePairingCode(" " + code + " ")
	if err != nil {
		t.Fatalf("ParsePairingCode: %v", err)
	}
	if parsedToken != token || fp != nil {
		t.Fatalf("unexpected parse result: token=%q fp=%v", parsedToken, fp)
	}
}

func TestInvalidPairingCodeRejected(t *testing.T) {
	for _, bad := range []string{"", "123", "12345", "abcd", "12a4", "WD-1234"} {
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
