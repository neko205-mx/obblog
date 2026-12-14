package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obblog/internal/account"
)

func TestAtomicPrivateConfiguration(t *testing.T) {
	dir := t.TempDir()
	hash, err := account.Hash("temporary-config-password")
	if err != nil {
		t.Fatal(err)
	}
	c := &Config{Version: Version, Vault: t.TempDir(), PasswordHash: hash}
	if err = Save(dir, c, true); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	c.SecureCookie = true
	if err = Save(dir, c, true); !os.IsExist(err) {
		t.Fatal("initial install overwrote existing configuration")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("failed install replaced configuration")
	}
	if err = Save(dir, c, false); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || *loaded != *c {
		t.Fatal("updated configuration not readable")
	}
	info, _ := os.Stat(filepath.Join(dir, "config.json"))
	if info.Mode().Perm() != 0600 {
		t.Fatal("configuration is not private")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatal("temporary configuration file leaked")
	}
}

func TestRejectNonCurrentConfig(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ body, reason string }{
		{`{"version":1,"writable":true}`, "版本 1"},
		{`{"version":3}`, "版本 3"},
		{`{"version":2,"vault":"/notes","git":false,"secureCookie":false,"passwordHash":"plain"}`, "无效"},
		{`{"version":2} {}`, "损坏"},
		{strings.Repeat(" ", maxConfigSize+1), "大小"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("want error containing %q, got %v", tc.reason, err)
		}
	}
}
