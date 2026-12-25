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
