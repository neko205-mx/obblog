package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"obblog/internal/publication"
)

const widgetPath = "/admin/api/widgets"

func currentEditor(t *testing.T, h http.Handler) widgetEditorResponse {
	t.Helper()
	return decodePageResponse[widgetEditorResponse](t, editRequest(h, "GET", widgetPath, nil), 200)
}

func putAreas(t *testing.T, h http.Handler, state widgetEditorResponse, changes any, status int) widgetEditorResponse {
	t.Helper()
	w := editRequest(h, "PUT", widgetPath, map[string]any{"theme": state.Theme, "revision": state.Revision, "widgets": changes})
	if w.Code != status {
		t.Fatalf("PUT widgets: got %d want %d: %s", w.Code, status, w.Body)
	}
	if status != 200 {
		return state
	}
	return decodePageResponse[widgetEditorResponse](t, w, 200)
}

func fixtureAuthor(id string) []publication.WidgetInstance {
	return []publication.WidgetInstance{{ID: id, Type: "author", Title: id, Settings: map[string]any{"name": "visible"}}}
}

func TestWidgetCommitRejectionIsAtomic(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	state := putAreas(t, h, currentEditor(t, h), map[string]any{"footer": fixtureAuthor("before-commit"), "post.after": fixtureAuthor("untouched")}, 200)
	path := filepath.Join(pluginStoreDir(t, data), "widgets.json")
	snapshot := func() string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, rev, err := a.publications.Widgets()
		if err != nil {
			t.Fatal(err)
		}
		w := publicGet(a, "/")
		if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("before-commit")) {
			t.Fatal("old footer not visible")
		}
		return string(raw) + rev + w.Body.String()
	}
	check := func(edit widgetEditorResponse, changes any, code int) {
		t.Helper()
		before := snapshot()
		putAreas(t, h, edit, changes, code)
		if snapshot() != before {
			t.Fatal("rejected write changed bytes, revision or HTML")
		}
	}
	stale := state
	stale.Revision = "stale"
	patch := map[string]any{"footer": fixtureAuthor("after-commit")}
	check(stale, patch, 409)
	invalid := fixtureAuthor("bad")
	invalid[0].Settings["avatar"] = "/site-media/" + strings.Repeat("a", 64) + ".png"
	check(state, map[string]any{"post.after": invalid, "footer": fixtureAuthor("after-commit")}, 400)
	check(state, map[string]any{"footer": fixtureAuthor("untouched")}, 400)
	if os.Geteuid() != 0 {
		dir := filepath.Dir(path)
		t.Cleanup(func() { os.Chmod(dir, 0700) })
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		check(state, patch, 500)
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Simulate a structurally valid but unknown built-in in the omitted area.
	stored, rev, err := a.publications.Widgets()
	if err != nil {
		t.Fatal(err)
	}
	stored["post.after"][0].Type = "unknown"
	rev, err = a.publications.SetWidgets(rev, state.Active, stored)
	if err != nil {
		t.Fatal(err)
	}
	state.Revision = widgetRevisionToken(builtinPublicTheme, "default", "default", rev)
	check(state, patch, 500)
	state = putAreas(t, h, state, map[string]any{"post.after": []any{}, "footer": fixtureAuthor("after-commit")}, 200)
	if state.Revision != currentEditor(t, h).Revision || !strings.Contains(publicGet(a, "/").Body.String(), "after-commit") {
		t.Fatal("successful repair not published")
	}
}

func TestWidgetEditTargetAndFallbackConflict(t *testing.T) {
	a, _, data := publishFixture(t)
	installThemes(t, data)
	h := testHandler(t, a)
	activate := func(id string) {
		t.Helper()
		if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id}); w.Code != 200 {
			t.Fatal(w.Body)
		}
	}
	patch := map[string]any{"sidebar": fixtureAuthor("changed")}
	candidate := widgetEditor(t, h, "plain-journal")
	putAreas(t, h, candidate, patch, 409) // The default editor must not infer a candidate from the body.
	activate("plain-journal")
	old := currentEditor(t, h)
	activate("paper-notes")
	putAreas(t, h, old, patch, 409)
	if strings.Contains(publicGet(a, "/").Body.String(), "changed") {
		t.Fatal("old draft mutated the shared area")
	}
	state := currentEditor(t, h)
	manifest := filepath.Join(data, "themes", "paper-notes", "theme.json")
	src, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	replace := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(manifest, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	replace(bytes.Replace(src, []byte(`"post.after"`), []byte(`"post.before"`), 1))
	putAreas(t, h, state, patch, 409)
	replace([]byte(`{`))
	putAreas(t, h, state, patch, 409)
	fallback := currentEditor(t, h)
	if fallback.Active != "paper-notes" || fallback.Effective != "default" || fallback.Theme != "default" || fallback.FallbackReason == "" {
		t.Fatal(fallback)
	}
	fallback = putAreas(t, h, fallback, map[string]any{"footer": fixtureAuthor("fallback-only")}, 200)
	if !strings.Contains(publicGet(a, "/").Body.String(), "fallback-only") {
		t.Fatal("not editing effective slots")
	}
	replace(src)
	putAreas(t, h, fallback, map[string]any{"footer": []any{}}, 409)
	if current := currentEditor(t, h); current.Theme != "paper-notes" || current.Usage["other"] != 1 {
		t.Fatal(current)
	}
}

func TestWidgetEmptyAreasAndHiddenQuota(t *testing.T) {
	a, _, data := publishFixture(t)
	installThemes(t, data)
	h := testHandler(t, a)
	if err := a.publications.SetPublicTheme("plain-journal"); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(data, "themes", "plain-journal", "theme.json")
	version := func(n int) widgetEditorResponse {
		t.Helper()
		areas := make([]widgetArea, 16)
		for i := range areas {
			areas[i] = widgetArea{ID: fmt.Sprintf("v%d-x%d", n, i), Label: "area"}
		}
		raw, _ := json.Marshal(map[string]any{"apiVersion": 2, "name": "demo", "version": "1", "widgetAreas": areas})
		if err := os.WriteFile(manifest, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return currentEditor(t, h)
	}
	for n := range 3 {
		state := version(n)
		key := state.Areas[0].ID
		state.Widgets[key] = fixtureAuthor(key)
		next := putAreas(t, h, state, state.Widgets, 200)
		stored, _, err := a.publications.Widgets()
		if err != nil || len(stored) != n+1 || next.Usage["other"] != n || next.Usage["total"] != n+1 || next.Usage["visible"] != 1 {
			t.Fatal(err, stored, next.Usage)
		}
	}
	state := version(0)
	if list := state.Widgets["v0-x0"]; len(list) != 1 || list[0].Title != "v0-x0" {
		t.Fatal(state.Widgets)
	}
	var full []publication.WidgetInstance
	for i := range 8 {
		full = append(full, fixtureAuthor(fmt.Sprintf("extra-%d", i))...)
	}
	for i := 1; i <= 4; i++ {
		list := append([]publication.WidgetInstance(nil), full...)
		for j := range list {
			list[j].ID += fmt.Sprint(i)
		}
		state.Widgets[state.Areas[i].ID] = list
	}
	putAreas(t, h, state, state.Widgets, 400)
	state = putAreas(t, h, state, map[string]any{"v0-x0": []any{}}, 200)
	if state.Usage["total"] != 2 || state.Usage["visible"] != 0 {
		t.Fatal(state.Usage)
	}
}

func TestWidgetIntegerLimits(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	installThemes(t, data)
	state := currentEditor(t, h)
	for _, tc := range []struct {
		typ, key string
		max      float64
	}{{"recent-posts", "count", 20}, {"tag-cloud", "limit", 50}, {"categories", "limit", 50}} {
		for _, n := range []float64{1, tc.max, 0, tc.max + 1, 2.7} {
			status := 400
			if n == 1 || n == tc.max {
				status = 200
			}
			state = putAreas(t, h, state, map[string]any{"footer": []any{map[string]any{"id": "w", "type": tc.typ, "settings": map[string]any{tc.key: n}}}}, status)
			if state.Revision != currentEditor(t, h).Revision {
				t.Fatalf("%s=%v changed the revision", tc.typ, n)
			}
		}
	}
	theme := readThemeSettings(t, h, "paper-notes")
	theme.Values["fontSize"] = 16.5
	got := decodePageResponse[themeSettingsResponse](t, editRequest(h, "PUT", "/admin/api/themes/paper-notes/settings", map[string]any{"revision": theme.Revision, "values": theme.Values}), 200)
	if got.Values["fontSize"] != 16.5 {
		t.Fatal(got.Values)
	}
}
