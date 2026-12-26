package main

import (
	"strings"
	"testing"
)

func TestVersionNonEmpty(t *testing.T) {
	if strings.TrimSpace(version) == "" {
		t.Fatal("expected non-empty engine version")
	}
}
