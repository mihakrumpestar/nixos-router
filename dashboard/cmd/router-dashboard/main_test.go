package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"collect"}, {"start", "config"}, {"serve", "127.0.0.1:0", "extra"}} {
		if err := run(args); err == nil || !strings.HasPrefix(err.Error(), "usage: router-dashboard ") {
			t.Errorf("run(%q) = %v, want usage error", args, err)
		}
	}
}

func TestCollectMissingConfig(t *testing.T) {
	err := run([]string{"collect", filepath.Join(t.TempDir(), "missing.json")})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("collect: got %v, want missing config", err)
	}
}

func TestServeRequiresLoopback(t *testing.T) {
	for _, addr := range []string{"localhost:9187", ":9187", "192.0.2.1:9187", "[2001:db8::1]:9187"} {
		if err := run([]string{"serve", addr}); err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Errorf("serve %q: got %v, want loopback error", addr, err)
		}
	}
}
