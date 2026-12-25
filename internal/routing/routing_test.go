package routing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ssh-tunneling/internal/config"
	"ssh-tunneling/internal/winconsole"
)

func TestStateWriterLifecycleAndFreshness(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "current-target.json")
	w := NewStateWriter(path)

	fwds := []config.PortForward{{LocalPort: 2222, TargetPort: 22}, {LocalPort: 13306, TargetPort: 3306}}
	if err := w.Update(StatusOnline, "10.10.2.88", "192.168.5.107", fwds); err != nil {
		t.Fatalf("Update: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	text := string(raw)
	for _, forbidden := range []string{"token", "password", "resume"} {
		if strings.Contains(strings.ToLower(text), forbidden) {
			t.Fatalf("state file must not contain %q: %s", forbidden, text)
		}
	}

	var st TargetState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if st.SchemaVersion != 1 || st.Status != StatusOnline || st.TargetIP != "10.10.2.88" || st.PID == 0 {
		t.Fatalf("unexpected state: %+v", st)
	}
	if !IsFresh(st, time.Now().UTC(), DefaultStaleThreshold) {
		t.Fatal("expected freshly written state to be fresh")
	}
	if IsFresh(st, time.Now().UTC().Add(20*time.Second), DefaultStaleThreshold) {
		t.Fatal("expected 20s-old state to be stale (>15s)")
	}

	if err := w.Remove(); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected state file deleted on Remove, got err=%v", err)
	}
}

func TestIdleTrackerOnlyResetsOnDataStreams(t *testing.T) {
	var fired atomic.Bool
	tr := NewIdleTracker(80*time.Millisecond, func() { fired.Store(true) })
	defer tr.Stop()

	tr.OnStreamOpen()
	time.Sleep(120 * time.Millisecond)
	if fired.Load() {
		t.Fatal("idle timer must not fire while a data stream is open")
	}
	tr.OnStreamClose()
	time.Sleep(150 * time.Millisecond)
	if !fired.Load() {
		t.Fatal("expected idle timer to fire after last data stream closed")
	}
}

func TestTargetControllerRejectsNICConflictAndPreservesOldTarget(t *testing.T) {
	ifaces := []winconsole.NetInterface{
		{Index: 1, Name: "Direct", IP: "192.168.5.107"},
		{Index: 2, Name: "LAN", IP: "10.10.2.15"},
	}
	allLocal := []string{"127.0.0.1", "192.168.5.107", "10.10.2.15"}
	route := func(ip string) (string, error) {
		if strings.HasPrefix(ip, "10.10.") {
			return "10.10.2.15", nil
		}
		return "192.168.5.107", nil
	}
	ctrl := NewTargetController("10.10.2.88", allLocal, ifaces, ifaces[0], route)

	var drained bool
	if err := ctrl.Switch("192.168.5.50", func() { drained = true }, nil); err == nil {
		t.Fatal("expected NIC-conflict target switch to fail")
	}
	if drained || ctrl.Current() != "10.10.2.88" {
		t.Fatalf("expected old target preserved without draining, drained=%v current=%s", drained, ctrl.Current())
	}

	var notified string
	if err := ctrl.Switch("10.10.2.95", func() { drained = true }, func(ip string) { notified = ip }); err != nil {
		t.Fatalf("expected valid switch to succeed: %v", err)
	}
	if !drained || ctrl.Current() != "10.10.2.95" || notified != "10.10.2.95" {
		t.Fatalf("unexpected cutover result: drained=%v current=%s notified=%s", drained, ctrl.Current(), notified)
	}
}
