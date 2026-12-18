package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"probe/internal/agent"
)

func TestSecretFile(t *testing.T) {
	t.Setenv("PROBE_SECRET", "legacy")
	secretPath := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretPath, []byte("fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var cfg agent.Config
	if err := readCredentials(&cfg, secretPath, ""); err != nil || cfg.Secret != "fixture" {
		t.Fatal("cannot read secret file", err)
	}
	if err := readCredentials(&cfg, secretPath, ""); err == nil {
		t.Fatal("ambiguous secret accepted")
	}
	if err := readCredentials(&agent.Config{}, secretPath, secretPath); err == nil {
		t.Fatal("malformed upgrade key accepted")
	}
	var envCfg agent.Config
	if err := readCredentials(&envCfg, "", ""); err != nil || envCfg.Secret != "legacy" {
		t.Fatal("failed to load legacy config")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(secretPath, 0644); err != nil {
			t.Fatal(err)
		}
		if err := readCredentials(&agent.Config{}, secretPath, ""); err == nil {
			t.Fatal("read an unsafe secret file")
		}
	}
}
