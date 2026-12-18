package config

import (
	"bytes"
	"encoding/json"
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

func TestRecoveryOriginCanonicalization(t *testing.T) {
	for input, want := range map[string]string{
		"Vault.Example:443":   "https://vault.example",
		"vault.example:6443":  "https://vault.example:6443",
		"[2001:0db8::1]:0443": "https://[2001:db8::1]",
		"[::1]:8443":          "https://[::1]:8443",
		"vault.example:0":     "", "vault.example:65536": "", "vault.example:": "",
		"example.test/path": "", "admin@vault.example": "", "[fe80::1%25eth0]": "",
	} {
		if got := RecoveryOrigin("https", input); got != want {
			t.Errorf("RecoveryOrigin(https, %q) = %q, want %q", input, got, want)
		}
	}
	for input, want := range map[string]string{
		"Vault.Example:80": "http://vault.example", "vault.example:443": "http://vault.example:443",
		"127.0.0.1:8081": "http://127.0.0.1:8081", "[::1]": "http://[::1]", "[::1]:8081": "http://[::1]:8081",
		"vault.example:65536": "", "admin@vault.example": "", "vault.example/path": "",
	} {
		if got := RecoveryOrigin("http", input); got != want {
			t.Errorf("RecoveryOrigin(http, %q) = %q, want %q", input, got, want)
		}
	}
	if RecoveryOrigin("ftp", "vault.example") != "" || RecoveryOrigin("https", "vault.example:80") != "https://vault.example:80" {
		t.Fatal("unsupported protocol accepted or HTTPS port 80 lost")
	}
}

func TestInvalidRecoveryConfigurationDoesNotDisableRecoverySilently(t *testing.T) {
	dir := t.TempDir()
	hash, err := account.Hash("temporary-config-password")
	if err != nil {
		t.Fatal(err)
	}
	c := &Config{Version: Version, Vault: t.TempDir(), PasswordHash: hash}
	base, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "config.json")
	for _, broken := range []string{`null`, `{}`, `{"origin":"https://vault.example"}`, `{"origin":"https://vault.example","publicKey":"not a public key"}`} {
		raw := append(append([]byte(nil), base[:len(base)-1]...), `,"recovery":`+broken+`}`...)
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if loaded, err := Load(dir); err == nil || loaded != nil {
			t.Fatal("invalid configuration was loaded", broken)
		}
		got, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatal("invalid recovery configuration was overwritten", err)
		}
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
