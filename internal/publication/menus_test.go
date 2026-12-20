package publication

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMenusAtomicSnapshotsAndBindings(t *testing.T) {
	s, _, notes, data := metadataFixture(t)
	other, err := Open(data, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	locations := []string{"primary", "footer"}
	revision := func(s *Store) string { b := s.Blog(); return s.MenuRevision(b, b.PublicTheme, locations) }
	menus := []Menu{
		{ID: "nav", Name: "导航", Items: []MenuItem{{Title: "第一页", Type: "home", Children: []MenuItem{{Title: "站外", Type: "external", Target: "https://example.org/"}}}}},
		{ID: "bottom", Name: "Footer", Items: []MenuItem{}},
	}
	bindings := map[string]string{"primary": "nav", "footer": "bottom"}
	initial := revision(s)
	if err := other.SetMenus("default", locations, initial, menus, bindings); !errors.Is(err, ErrMenuConflict) {
		t.Fatal("another site accepted the revision", err)
	}
	if err := s.SetMenus("default", locations, initial, menus, bindings); err != nil {
		t.Fatal(err)
	}
	stored := s.Blog()
	menus[0].Items[0].Children[0].Title = "altered after save"
	bindings["primary"] = "bottom"
	_, snapshot, _ := s.PublicSnapshot()
	snapshot.Menus[0].Items[0].Children[0].Title = "altered via snapshot"
	snapshot.MenuBindings["default"]["primary"] = "bottom"
	if got := s.Blog(); !reflect.DeepEqual(stored, got) || got.Menus[0].Items[0].Children[0].Title != "站外" || got.MenuBindings["default"]["primary"] != "nav" {
		t.Fatal("a caller changed stored navigation", got)
	}
	if len(other.Blog().Menus) != 0 {
		t.Fatal("other site inherited menus")
	}
	if err := s.SetPublicTheme("journal"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMenus("journal", locations, revision(s), stored.Menus, map[string]string{"primary": "bottom"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPublicTheme("default"); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(data, notes)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Blog()
	if revision(reopened) != revision(s) || got.MenuBindings["journal"]["primary"] != "bottom" || got.MenuBindings["default"]["primary"] != "nav" || !reflect.DeepEqual(stored.Menus, got.Menus) {
		t.Fatal("failed to restore the site navigation", got)
	}
	// A site menu deletion also clears the reference from the inactive theme.
	if err := reopened.SetMenus("default", locations, revision(reopened), stored.Menus[:1], map[string]string{"footer": "nav"}); err != nil {
		t.Fatal(err)
	}
	got = reopened.Blog()
	if len(got.MenuBindings["journal"]) != 0 || len(got.MenuBindings["default"]) != 1 || got.MenuBindings["default"]["footer"] != "nav" {
		t.Fatal(got.MenuBindings)
	}
}

func TestMenusConcurrentEdits(t *testing.T) {
	s, _, notes, data := metadataFixture(t)
	locations := []string{"primary"}
	rev := s.MenuRevision(s.Blog(), "default", locations)
	results := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		go func() {
			results <- s.SetMenus("default", locations, rev, []Menu{{ID: id, Name: id, Items: []MenuItem{}}}, map[string]string{"primary": id})
		}()
	}
	winner, loser := <-results, <-results
	if winner != nil {
		winner, loser = loser, winner
	}
	if winner != nil || !errors.Is(loser, ErrMenuConflict) {
		t.Fatal(winner, loser)
	}
	reopened, err := Open(data, notes)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Blog()
	if len(got.Menus) != 1 || got.Menus[0].ID != got.MenuBindings["default"]["primary"] || !reflect.DeepEqual(got, s.Blog()) {
		t.Fatal("torn menu write", got)
	}
	if err := s.SetMenus("default", []string{"sidebar"}, s.MenuRevision(got, "default", locations), got.Menus, map[string]string{}); !errors.Is(err, ErrMenuConflict) {
		t.Fatal("changed location declaration accepted previous revision", err)
	}
}

func TestMenusRejectInvalidChanges(t *testing.T) {
	s, _, _, _ := metadataFixture(t)
	locations := []string{"primary"}
	revision := s.MenuRevision(s.Blog(), "default", locations)
	valid := Menu{ID: "main", Name: "Main", Items: []MenuItem{}}
	reject := func(menus []Menu, bindings map[string]string) {
		t.Helper()
		if err := s.SetMenus("default", locations, revision, menus, bindings); !errors.Is(err, ErrInvalidMenu) {
			t.Fatalf("accepted invalid menu (err=%v): %+v %+v", err, menus, bindings)
		}
	}
	empty := map[string]string{}
	reject([]Menu{valid, valid}, empty)
	reject([]Menu{valid}, map[string]string{"other": "main"})
	reject([]Menu{valid}, map[string]string{"primary": "missing"})
	reject([]Menu{valid}, map[string]string{"primary": ""})
	reject([]Menu{{ID: "bad_ID", Name: "Name", Items: []MenuItem{}}}, empty)
	reject([]Menu{{ID: "nav", Name: strings.Repeat("中", 41), Items: []MenuItem{}}}, empty)
	for _, target := range []string{"", "http://site.test/", "javascript:bad", "//example.org/", "https://", "https://x:y@example.test/", "https://example.org:0/", "https://evil.org:65536/", `https://example.org\test`, "https://example.org/%0dtest", "https://ex ample.org"} {
		reject([]Menu{{ID: "main", Name: "Main", Items: []MenuItem{{Title: "Link", Type: "external", Target: target}}}}, empty)
	}
	for _, item := range []MenuItem{
		{Type: "home"}, {Type: "other", Title: "Bad"}, {Type: "page", Title: "Page", Target: "bad/slug"},
		{Type: "post", Title: "Post", Target: "not-an-id"}, {Type: "tag", Title: "Label", Target: ""},
		{Type: "category", Title: "Label", Target: " bad"}, {Type: "archive", Title: "Label", Target: "/admin/"},
	} {
		reject([]Menu{{ID: "main", Name: "Main", Items: []MenuItem{item}}}, empty)
	}
	many := make([]Menu, MenuLimit+1)
	for i := range many {
		many[i] = valid
		many[i].ID = fmt.Sprintf("nav-%d", i)
	}
	reject(many, empty)
	for range MenuDepthLimit + 1 {
		valid.Items = []MenuItem{{Title: "Item", Type: "home", Children: valid.Items}}
	}
	reject([]Menu{valid}, empty)
	valid.Items = []MenuItem{{Title: "Root", Type: "home"}}
	for range MenuItemLimit {
		valid.Items[0].Children = append(valid.Items[0].Children, MenuItem{Type: "archive", Title: "Child"})
	}
	reject([]Menu{valid}, empty)
	valid.Items[0].Children = valid.Items[0].Children[:MenuItemLimit-1]
	if err := s.SetMenus("default", locations, revision, []Menu{valid}, empty); err != nil {
		t.Fatal("a failed validation changed the revision or the item boundary is wrong", err)
	}
}

func TestMenusInvalidDiskStateAndWriteFailure(t *testing.T) {
	s, _, notes, data := metadataFixture(t)
	locations := []string{"primary"}
	menus := []Menu{{ID: "nav", Name: "Navigation", Items: []MenuItem{{Title: "Home", Type: "home"}}}}
	if err := s.SetMenus("default", locations, s.MenuRevision(s.Blog(), "default", locations), menus, map[string]string{"primary": "nav"}); err != nil {
		t.Fatal(err)
	}
	before := s.Blog()
	file := filepath.Join(s.dir, publicationsFile)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	invalid := strings.Replace(string(raw), `"primary":"nav"`, `"primary":"missing"`, 1)
	if err := os.WriteFile(file, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(data, notes); !errors.Is(err, ErrInvalidStore) {
		t.Fatal("invalid binding loaded", err)
	}
	if current, err := os.ReadFile(file); err != nil || string(current) != invalid {
		t.Fatal("damaged store was overwritten", err)
	}
	// Force a failed rename without relying on directory permissions or uid.
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.MkdirAll(filepath.Join(blocked, publicationsFile), 0700); err != nil {
		t.Fatal(err)
	}
	s.dir = blocked
	if err := s.SetMenus("default", locations, s.MenuRevision(before, "default", locations), []Menu{}, map[string]string{}); err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	if !reflect.DeepEqual(before, s.Blog()) {
		t.Fatal("failed persistence changed live menus")
	}
}
