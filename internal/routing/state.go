package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ssh-tunneling/internal/config"
)

const (
	StateSchemaVersion = 1
	StatusOnline       = "online"
	StatusReconnecting = "reconnecting"
	StatusOffline      = "offline"

	DefaultRefreshInterval = 5 * time.Second
	DefaultStaleThreshold  = 15 * time.Second
)

// TargetState is the credential-free JSON state exported to %USERPROFILE%\.ssh-tunnel\current-target.json.
type TargetState struct {
	SchemaVersion int                  `json:"schema_version"`
	Status        string               `json:"status"`
	TargetIP      string               `json:"target_ip"`
	RelayIP       string               `json:"relay_ip"`
	Forwards      []config.PortForward `json:"forwards"`
	PID           int                  `json:"pid"`
	UpdatedAt     string               `json:"updated_at"`
}

// DefaultStatePath returns %USERPROFILE%\.ssh-tunnel\current-target.json.
func DefaultStatePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".ssh-tunnel", "current-target.json"), nil
}

// IsFresh reports whether state is online and its UTC updated_at is within maxAge of now.
func IsFresh(state TargetState, now time.Time, maxAge time.Duration) bool {
	if state.Status != StatusOnline || state.TargetIP == "" {
		return false
	}
	ts, err := time.Parse(time.RFC3339Nano, state.UpdatedAt)
	if err != nil {
		ts, err = time.Parse(time.RFC3339, state.UpdatedAt)
		if err != nil {
			return false
		}
	}
	age := now.UTC().Sub(ts.UTC())
	return age >= -5*time.Second && age <= maxAge
}

// StateWriter atomically writes and periodically refreshes current-target.json.
type StateWriter struct {
	path string
	now  func() time.Time

	mu      sync.Mutex
	current TargetState
	written bool
}

// NewStateWriter constructs a StateWriter targeting path.
func NewStateWriter(path string) *StateWriter {
	return &StateWriter{
		path: path,
		now:  func() time.Time { return time.Now().UTC() },
	}
}

// Update immediately persists the updated state atomically.
func (w *StateWriter) Update(status, targetIP, relayIP string, forwards []config.PortForward) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	fwds := make([]config.PortForward, len(forwards))
	copy(fwds, forwards)
	w.current = TargetState{
		SchemaVersion: StateSchemaVersion,
		Status:        status,
		TargetIP:      targetIP,
		RelayIP:       relayIP,
		Forwards:      fwds,
		PID:           os.Getpid(),
		UpdatedAt:     w.now().UTC().Format(time.RFC3339),
	}
	w.written = true
	return w.writeLocked()
}

// Refresh re-writes the current state with a fresh UTC updated_at timestamp.
func (w *StateWriter) Refresh() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.written {
		return nil
	}
	w.current.UpdatedAt = w.now().UTC().Format(time.RFC3339)
	return w.writeLocked()
}

// StartPeriodic refreshes current-target.json on the given interval until ctx is cancelled.
func (w *StateWriter) StartPeriodic(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultRefreshInterval
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = w.Refresh()
			}
		}
	}()
}

// Remove deletes current-target.json on clean shutdown or stdin EOF.
func (w *StateWriter) Remove() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.written = false
	err := os.Remove(w.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (w *StateWriter) writeLocked() error {
	dir := filepath.Dir(w.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	data, err := json.MarshalIndent(w.current, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	data = append(data, '\n')
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := os.Rename(tmp, w.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename state: %w", err)
	}
	return nil
}
