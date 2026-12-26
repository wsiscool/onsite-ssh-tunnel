package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteKeyFileRefusesOverwriteExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.key")
	if err := os.WriteFile(path, []byte("original-secret\n"), 0o600); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if err := writeKeyFileExclusive(path, "new-secret\n"); err == nil {
		t.Fatal("expected error when key file already exists")
	}
	got, _ := os.ReadFile(path)
	if string(got) != "original-secret\n" {
		t.Fatalf("existing key file was overwritten: %q", string(got))
	}
}

func TestResolveDefaultKeyFilePriority(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()
	exeKey := filepath.Join(dir1, "admin-ed25519.key")
	envKey := filepath.Join(dir2, "env.key")
	fallbackKey := filepath.Join(dir2, "fallback.key")

	_ = os.WriteFile(fallbackKey, []byte("k"), 0o600)
	if got := resolveDefaultKeyFile(dir1, envKey, fallbackKey); got != fallbackKey {
		t.Fatalf("expected fallback key, got %q", got)
	}

	_ = os.WriteFile(envKey, []byte("k"), 0o600)
	if got := resolveDefaultKeyFile(dir1, envKey, fallbackKey); got != envKey {
		t.Fatalf("expected env key over fallback, got %q", got)
	}

	_ = os.WriteFile(exeKey, []byte("k"), 0o600)
	if got := resolveDefaultKeyFile(dir1, envKey, fallbackKey); got != exeKey {
		t.Fatalf("expected exe-dir key over env/fallback, got %q", got)
	}
}
