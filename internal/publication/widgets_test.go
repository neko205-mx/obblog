package publication

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWidgetsIsolationConflictAndDamage(t *testing.T) {
	data := t.TempDir()
	s, err := Open(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := Open(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initial, revision, err := s.Widgets()
	if err != nil || revision == "" || len(initial) != 0 {
		t.Fatalf("initial: %v %q %v", initial, revision, err)
	}
	areas := map[string][]WidgetInstance{
		"sidebar": {{ID: "w-author", Type: "author", Title: "About", Settings: map[string]any{"bio": "hello"}}},
	}
	next, err := s.SetWidgets(revision, "default", areas)
	if err != nil || next == revision {
		t.Fatal(next, err)
	}
	if _, err := s.SetWidgets(next, "changed", areas); !errors.Is(err, ErrWidgetsConflict) {
		t.Fatal("changed theme accepted", err)
	}
	if _, err := other.SetWidgets(revision, "default", areas); !errors.Is(err, ErrWidgetsConflict) {
		t.Fatal("another site's revision accepted", err)
	}
	if _, err := s.SetWidgets(revision, "default", areas); !errors.Is(err, ErrWidgetsConflict) {
		t.Fatal("stale revision accepted", err)
	}
	stored, got, err := s.Widgets()
	if err != nil || got != next || len(stored["sidebar"]) != 1 || stored["sidebar"][0].Title != "About" {
		t.Fatal(stored, got, err)
	}
	stored["sidebar"][0].Title = "mutated"
	stored["sidebar"][0].Settings["bio"] = "mutated"
	again, _, err := s.Widgets()
	if err != nil || again["sidebar"][0].Title != "About" || again["sidebar"][0].Settings["bio"] != "hello" {
		t.Fatal("returned widgets alias store state", again, err)
	}
	if _, err := s.SetWidgets(next, "default", map[string][]WidgetInstance{"sidebar": {{ID: "w-1", Type: "author", Title: strings.Repeat("x", 130), Settings: map[string]any{}}}}); !errors.Is(err, ErrInvalidWidgets) {
		t.Fatal("invalid widget accepted", err)
	}
	if _, err := s.SetWidgets(next, "default", map[string][]WidgetInstance{"sidebar": make([]WidgetInstance, MaxWidgetsPerArea+1)}); !errors.Is(err, ErrInvalidWidgets) {
		t.Fatal("oversized area accepted", err)
	}
	reopened, err := Open(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reopened.Widgets(); err != nil {
		t.Fatal("widgets are site-scoped and must load for a new source", err)
	}
	path := filepath.Join(s.dir, widgetsFile)
	for _, raw := range []string{`{`, `{"version":999,"nonce":"x","areas":{}}`, `{"version":2,"areas":{}}`, `{"version":2,"nonce":"x","areas":{"sidebar":[{"id":"BAD","type":"author","title":"","settings":{}}]}}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Widgets(); !errors.Is(err, ErrInvalidStore) {
			t.Fatalf("damaged file accepted: %s %v", raw, err)
		}
		if _, err := s.SetWidgets(next, "default", areas); !errors.Is(err, ErrInvalidStore) {
			t.Fatalf("damaged file overwritten: %s %v", raw, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Fatal("damaged widgets file changed", err)
		}
	}
}
