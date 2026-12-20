package publication

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPluginRecordsIsolationConflictAndDamage(t *testing.T) {
	data := t.TempDir()
	s, err := Open(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := Open(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	empty, initial, err := s.PluginRecord("local-playlist")
	if err != nil || initial == "" || empty.Authorized || empty.Enabled || empty.Config == nil || empty.Secrets == nil {
		t.Fatalf("initial: %+v %q %v", empty, initial, err)
	}
	record := PluginRecord{
		Authorized: true, Enabled: true,
		Config:  map[string]any{"source": "http://127.0.0.1:8765/playlist.json", "limit": float64(5)},
		Secrets: map[string]string{"token": "SECRET_TOKEN_VALUE"},
	}
	next, err := s.SetPluginRecord("local-playlist", initial, record)
	if err != nil || next == initial {
		t.Fatal(next, err)
	}
	if _, err := s.SetPluginRecord("local-playlist", initial, record); !errors.Is(err, ErrPluginConflict) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if _, err := other.SetPluginRecord("local-playlist", initial, record); !errors.Is(err, ErrPluginConflict) {
		t.Fatalf("another site's revision accepted: %v", err)
	}
	stored, got, err := s.PluginRecord("local-playlist")
	if err != nil || got != next || !stored.Authorized || !stored.Enabled || stored.Secrets["token"] != "SECRET_TOKEN_VALUE" || stored.Nonce == "" {
		t.Fatalf("stored: %+v %q %v", stored, got, err)
	}
	if otherRecord, _, err := other.PluginRecord("local-playlist"); err != nil || otherRecord.Authorized || otherRecord.Secrets["token"] != "" {
		t.Fatalf("plugin state leaked across sites: %+v %v", otherRecord, err)
	}
	stored.Config["source"] = "mutated"
	stored.Secrets["token"] = "mutated"
	again, _, err := s.PluginRecord("local-playlist")
	if err != nil || again.Config["source"] == "mutated" || again.Secrets["token"] != "SECRET_TOKEN_VALUE" {
		t.Fatal("returned plugin record aliases store state", again, err)
	}
	for name, invalid := range map[string]PluginRecord{
		"enabled without authorization": {Authorized: false, Enabled: true, Config: map[string]any{}, Secrets: map[string]string{}},
		"nil config":                    {Authorized: true, Config: nil, Secrets: map[string]string{}},
		"nil secrets":                   {Authorized: true, Config: map[string]any{}, Secrets: nil},
		"oversized secret":              {Authorized: true, Config: map[string]any{}, Secrets: map[string]string{"token": strings.Repeat("x", MaxPluginSecretLen+1)}},
		"invalid secret key":            {Authorized: true, Config: map[string]any{}, Secrets: map[string]string{"BAD-KEY": "x"}},
		"oversized config":              {Authorized: true, Config: map[string]any{"v": strings.Repeat("x", MaxPluginConfigBytes)}, Secrets: map[string]string{}},
	} {
		if _, err := s.SetPluginRecord("local-playlist", next, invalid); !errors.Is(err, ErrInvalidPluginState) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
	// The stored state remains intact after rejected writes.
	if _, _, err := s.PluginRecord("local-playlist"); err != nil {
		t.Fatal("rejected write damaged state", err)
	}
	reopened, err := Open(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.PluginRecord("local-playlist"); err != nil {
		t.Fatal("site plugin state should be stored under the data directory", err)
	}
	path := filepath.Join(s.dir, pluginsFile)
	for _, raw := range []string{
		`{`,
		`{"version":999,"plugins":{}}`,
		`{"version":2}`,
		`{"version":2,"plugins":{"BAD":{"authorized":true,"enabled":true,"config":{},"secrets":{},"nonce":"x"}}}`,
		`{"version":2,"plugins":{"ok":{"authorized":false,"enabled":true,"config":{},"secrets":{},"nonce":"x"}}}`,
		`{"version":2,"plugins":{"ok":{"authorized":true,"enabled":false,"config":{},"secrets":{},"nonce":""}}}`,
	} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.PluginRecord("ok"); !errors.Is(err, ErrInvalidStore) {
			t.Fatalf("damaged plugins file accepted: %s %v", raw, err)
		}
		if _, err := s.SetPluginRecord("ok", "anything", record); !errors.Is(err, ErrInvalidStore) {
			t.Fatalf("damaged plugins file overwritten: %s %v", raw, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Fatal("damaged plugins file changed", err)
		}
	}
}

func TestPluginDataIsolationLimitsAndDamage(t *testing.T) {
	s, err := Open(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.PluginDataGet("plugin-a", "count"); err != nil || found {
		t.Fatal(found, err)
	}
	if err := s.PluginDataSet("plugin-a", "count", map[string]any{"published": float64(1)}); err != nil {
		t.Fatal(err)
	}
	value, found, err := s.PluginDataGet("plugin-a", "count")
	if err != nil || !found || value.(map[string]any)["published"] != float64(1) {
		t.Fatalf("get: %v %v %v", value, found, err)
	}
	if _, found, err := s.PluginDataGet("plugin-b", "count"); err != nil || found {
		t.Fatalf("plugin data leaked between plugin IDs: %v %v", found, err)
	}
	if _, found, _ := s.PluginDataGet("plugin-c", "count"); found {
		t.Fatal("missing plugin should have isolated empty data")
	}
	if err := s.PluginDataSet("plugin-a", "bad key!", "x"); !errors.Is(err, ErrPluginStorageInvalid) {
		t.Fatal("invalid key accepted", err)
	}
	if err := s.PluginDataSet("plugin-a", "nil", nil); !errors.Is(err, ErrPluginStorageInvalid) {
		t.Fatal("null value accepted", err)
	}
	if err := s.PluginDataSet("plugin-a", "huge", strings.Repeat("x", maxPluginValueBytes)); !errors.Is(err, ErrPluginStorageInvalid) {
		t.Fatal("oversized value accepted", err)
	}
	if err := s.PluginDataSet("plugin-a", "count", "replaced"); err != nil {
		t.Fatal(err)
	}
	if err := s.PluginDataDelete("plugin-a", "count"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := s.PluginDataGet("plugin-a", "count"); found {
		t.Fatal("delete did not remove key")
	}
	// Fill the per-plugin store to its 256 KiB cap.
	chunk := strings.Repeat("x", 50<<10)
	for i := 0; i < 5; i++ {
		if err := s.PluginDataSet("plugin-a", "k"+string(rune('0'+i)), chunk); err != nil {
			t.Fatalf("chunk %d: %v", i, err)
		}
	}
	if err := s.PluginDataSet("plugin-a", "overflow", chunk); !errors.Is(err, ErrPluginStorageFull) {
		t.Fatalf("storage cap not enforced: %v", err)
	}
	if err := s.PluginDataSet("plugin-b", "independent", chunk); err != nil {
		t.Fatalf("other plugin hit cap: %v", err)
	}
	dir, err := s.PluginWorkDir("plugin-a")
	if err != nil || !strings.HasSuffix(dir, filepath.Join("plugins", "plugin-a")) {
		t.Fatalf("work dir: %q %v", dir, err)
	}
	if _, err := s.PluginWorkDir("../escape"); !errors.Is(err, ErrInvalidPluginState) {
		t.Fatal("invalid plugin ID accepted for work dir", err)
	}
	path := filepath.Join(s.dir, "plugins", "plugin-a", "data.json")
	for _, raw := range []string{`{`, `{"version":2}`, `{"version":2,"values":{"BAD KEY":"x"}}`, `{"version":999,"values":{}}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.PluginDataGet("plugin-a", "small"); !errors.Is(err, ErrInvalidStore) {
			t.Fatalf("damaged plugin data accepted: %s %v", raw, err)
		}
		if err := s.PluginDataSet("plugin-a", "small", "value"); !errors.Is(err, ErrInvalidStore) {
			t.Fatalf("damaged plugin data overwritten: %s %v", raw, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Fatal("damaged plugin data file changed", err)
		}
	}
	if err := os.WriteFile(path, []byte(`{"version":2,"values":{"small":"ok"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(filepath.Dir(path), 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0700) })
		if err := s.PluginDataSet("plugin-a", "small", "blocked"); err == nil || errors.Is(err, ErrInvalidStore) || errors.Is(err, ErrPluginStorageFull) {
			t.Fatalf("write failure was not reported explicitly: %v", err)
		}
		if value, found, err := s.PluginDataGet("plugin-a", "small"); err != nil || !found || value != "ok" {
			t.Fatalf("failed write changed data: %v %v %v", value, found, err)
		}
	}
}
