package winconsole

import (
	"net"
	"testing"
)

func TestListIPv4Interfaces(t *testing.T) {
	ifaces, err := ListIPv4Interfaces()
	if err != nil {
		t.Fatalf("ListIPv4Interfaces failed: %v", err)
	}
	for _, iface := range ifaces {
		ip := net.ParseIP(iface.IP)
		if ip == nil || ip.To4() == nil {
			t.Fatalf("expected valid IPv4, got %q", iface.IP)
		}
		if ip.IsLoopback() {
			t.Fatalf("unexpected loopback interface %q", iface.IP)
		}
	}
}

func TestRouteSourceIPv4(t *testing.T) {
	if _, err := RouteSourceIPv4("not-an-ip"); err == nil {
		t.Fatal("expected error for invalid IP")
	}
	src, err := RouteSourceIPv4("127.0.0.1")
	if err != nil {
		t.Fatalf("RouteSourceIPv4(127.0.0.1) failed: %v", err)
	}
	if src != "127.0.0.1" {
		t.Fatalf("expected 127.0.0.1, got %s", src)
	}
}

func TestSetTitleDoesNotPanic(t *testing.T) {
	// In non-interactive test runners without a console handle, SetTitle may return an OS error;
	// verify it never panics.
	_ = SetTitle("[SSH-Tunnel Relay] test")
}
