package publication

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThemeSettingsIsolationAndConflict(t *testing.T) {
	data := t.TempDir()
	open := func(vault string) *Store {
		t.Helper()
		s, err := Open(data, vault)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	vault := t.TempDir()
	s, other := open(vault), open(t.TempDir())
	_, initial, err := s.ThemeSettings("journal")
	if err != nil || initial == "" {
		t.Fatal(initial, err)
	}
	for _, tc := range []struct {
		store *Store
		id    string
	}{{other, "journal"}, {s, "other"}} {
		if _, err := tc.store.SetThemeSettings(tc.id, initial, map[string]any{"notice": "wrong"}); !errors.Is(err, ErrThemeSettingsConflict) {
			t.Fatalf("accepted another site's or theme's revision: %v", err)
		}
	}
	type result struct {
		value, revision string
		err             error
	}
	results := make(chan result, 2)
	for _, notice := range []string{"first", "second"} {
		go func() {
			rev, err := s.SetThemeSettings("journal", initial, map[string]any{"notice": notice})
			results <- result{notice, rev, err}
		}()
	}
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrThemeSettingsConflict) {
		t.Fatal(winner, loser)
	}
	reopened := open(vault)
	values, rev, err := reopened.ThemeSettings("journal")
	if err != nil || values["notice"] != winner.value || rev != winner.revision || rev == initial {
		t.Fatal(values, rev, err)
	}
	values["notice"] = "not saved"
	if _, err := reopened.SetThemeSettings("journal", rev, map[string]any{"notice": strings.Repeat("x", 513<<10)}); !errors.Is(err, ErrThemeSettingsTooLarge) {
		t.Fatal(err)
	}
	if got, next, err := s.ThemeSettings("journal"); err != nil || next != rev || got["notice"] != winner.value {
		t.Fatal(got, next, err)
	}
	if got, _, err := other.ThemeSettings("journal"); err != nil || got != nil {
		t.Fatal(got, err)
	}
	if _, _, err := s.ThemeSettings("../invalid"); err == nil {
		t.Fatal("accepted invalid theme ID")
	}
}

func TestThemeSettingsWriteFailurePreservesValues(t *testing.T) {
	s, err := Open(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, first, err := s.ThemeSettings("journal")
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.SetThemeSettings("journal", first, map[string]any{"notice": "saved"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.dir, 0700) })
	if f, err := os.CreateTemp(s.dir, "probe-*"); err == nil {
		f.Close()
		t.Skip("test user can write to read-only directories")
	}
	if _, err := s.SetThemeSettings("journal", rev, map[string]any{"notice": "edited"}); err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	values, after, err := s.ThemeSettings("journal")
	if err != nil || after != rev || values["notice"] != "saved" {
		t.Fatal(values, after, err)
	}
}

func TestThemeSettingsDamagedFileIsNotOverwritten(t *testing.T) {
	s, err := Open(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, initial, err := s.ThemeSettings("journal")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.dir, "theme-journal.json")
	for _, raw := range []string{`{`, `{"version":999,"nonce":"test","values":{}}`, `{"version":2,"values":{}}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ThemeSettings("journal"); !errors.Is(err, ErrInvalidStore) {
			t.Fatal(err)
		}
		if _, err := s.SetThemeSettings("journal", initial, map[string]any{}); !errors.Is(err, ErrInvalidStore) {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Fatal(string(got), err)
		}
	}
}
