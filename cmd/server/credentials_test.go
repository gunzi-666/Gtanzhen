package main

import (
	"os"
	"path/filepath"
	"probe/internal/server/store"
	"runtime"
	"testing"
)

func TestBootstrapPassword(t *testing.T) {
	d := t.TempDir()
	st, err := store.Open(filepath.Join(d, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, weak := range []string{"", "admin", "short"} {
		if _, err := bootstrapPassword(st, weak, ""); err == nil {
			t.Fatal("accepted missing or weak password")
		}
	}
	file := filepath.Join(d, "initial")
	if err := os.WriteFile(file, []byte("private-test-password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := bootstrapPassword(st, "", file)
	if err != nil || p != "private-test-password" {
		t.Fatal("password file not respected")
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(file, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := bootstrapPassword(st, "", file); err == nil {
			t.Fatal("insecure file permission")
		}
	}
	if err = st.SetSetting("admin_pass_hash", "hash-in-db"); err != nil {
		t.Fatal(err)
	}
	if _, err := bootstrapPassword(st, "", ""); err != nil {
		t.Fatal("existing account must survive migration")
	}
}
