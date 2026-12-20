package web

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"obblog/internal/events"
)

type eventRecorder struct {
	mu     sync.Mutex
	events []events.Event
}

func (r *eventRecorder) Receive(event events.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

func (r *eventRecorder) snapshot() []events.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.Event(nil), r.events...)
}

func (r *eventRecorder) count() int {
	return len(r.snapshot())
}

func (r *eventRecorder) since(n int) []events.Event {
	list := r.snapshot()
	if n >= len(list) {
		return nil
	}
	return list[n:]
}

func TestCommittedEventsAndPreviewIsolation(t *testing.T) {
	a, dir, data := publishFixture(t)
	installThemes(t, data)
	h := testHandler(t, a)
	recorder := &eventRecorder{}
	a.events.Subscribe(recorder)
	baseline := recorder.count()

	// Reads, previews and template validation never emit business events.
	publicGet(a, "/")
	editRequest(h, "GET", "/admin/theme-preview/plain-journal?path=/", nil)
	editRequest(h, "GET", "/admin/api/themes/plain-journal/settings", nil)
	if got := recorder.since(baseline); len(got) != 0 {
		t.Fatalf("renders emitted events: %+v", got)
	}

	created := decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, map[string]string{"slug": "about", "title": "About", "source": "## About"}), 201)
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.PagePublished || got[0].ResourceID != "about" || got[0].Revision == "" {
		t.Fatalf("page create events: %+v", got)
	}
	baseline = recorder.count()
	updatedInput := map[string]any{"slug": "about", "title": "About 2", "source": "## About 2", "revision": created.Revision}
	updated := decodePageResponse[pageDetail](t, editRequest(h, "PUT", pagesAPI+"/about", updatedInput), 200)
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.PageUpdated || got[0].Revision == created.Revision || got[0].Revision != updated.Revision {
		t.Fatalf("page update events: %+v", got)
	}
	baseline = recorder.count()
	editRequest(h, "DELETE", pagesAPI+"/about", map[string]string{"revision": updated.Revision})
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.PageRemoved || got[0].ResourceID != "about" {
		t.Fatalf("page delete events: %+v", got)
	}

	// Previewing a page does not emit either.
	editRequest(h, "POST", "/admin/api/pages/preview", map[string]string{"slug": "draft", "title": "Draft", "source": "body"})
	baseline = recorder.count()

	first := publishForTest(t, a, "first.md", nil)
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.PostPublished || got[0].ResourceID != first.ID {
		t.Fatalf("publish events: %+v", got)
	}
	publication := a.publications.Snapshot()["first.md"]
	if got := recorder.since(baseline)[0]; got.Revision != publication.Revision() {
		t.Fatal("event revision does not match the committed copy")
	}
	baseline = recorder.count()
	// Repeating an already-enabled state is not a new update event.
	editRequest(h, "PUT", "/admin/api/publication", map[string]any{"path": "first.md", "enabled": true})
	if got := recorder.since(baseline); len(got) != 0 {
		t.Fatalf("no-op publish emitted: %+v", got)
	}
	editRequest(h, "PUT", "/admin/api/publication", map[string]any{"path": "first.md", "enabled": false})
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.PostUnpublished {
		t.Fatalf("unpublish events: %+v", got)
	}
	baseline = recorder.count()
	publishForTest(t, a, "first.md", nil)
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.PostPublished {
		t.Fatalf("republish events: %+v", got)
	}

	// A refresh emits only when the public copy actually changes.
	raw, err := os.ReadFile(filepath.Join(dir, "first.md"))
	if err != nil {
		t.Fatal(err)
	}
	baseline = recorder.count()
	if err := os.WriteFile(filepath.Join(dir, "first.md"), []byte(strings.Replace(string(raw), "Complete article body.", "UPDATED_EVENT_BODY", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	editRequest(h, "POST", "/admin/api/publications/refresh", nil)
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.PostUpdated {
		t.Fatalf("refresh update events: %+v", got)
	}
	baseline = recorder.count()
	private, err := os.ReadFile(filepath.Join(dir, "first.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "first.md"), []byte(strings.Replace(string(private), "YAML_NOT_PUBLIC", "PRIVATE_CHANGED", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	editRequest(h, "POST", "/admin/api/publications/refresh", nil)
	if got := recorder.since(baseline); len(got) != 0 {
		t.Fatalf("private edit emitted: %+v", got)
	}

	// A stale publish request fails before any event.
	editRequest(h, "PUT", "/admin/api/publication", map[string]any{"path": "first.md", "enabled": false})
	baseline = recorder.count()
	if w := editRequest(h, "PUT", "/admin/api/publication", map[string]any{"path": "first.md", "enabled": true, "revision": "stale"}); w.Code != 409 {
		t.Fatalf("stale publish: %d", w.Code)
	}
	if got := recorder.since(baseline); len(got) != 0 {
		t.Fatalf("failed publish emitted: %+v", got)
	}

	// Settings update events use the committed settings revision.
	state := readThemeSettings(t, h, "plain-journal")
	baseline = recorder.count()
	saved := decodePageResponse[themeSettingsResponse](t, editRequest(h, "PUT", "/admin/api/themes/plain-journal/settings", map[string]any{"revision": state.Revision, "values": state.Values}), 200)
	if got := recorder.since(baseline); len(got) != 1 || got[0].Type != events.ThemeSettingsUpdated || got[0].ResourceID != "plain-journal" || got[0].Revision != saved.Revision {
		t.Fatalf("theme settings events: %+v", got)
	}
	baseline = recorder.count()
	if w := editRequest(h, "PUT", "/admin/api/themes/plain-journal/settings", map[string]any{"revision": state.Revision, "values": state.Values}); w.Code != 409 {
		t.Fatalf("stale settings: %d", w.Code)
	}
	if got := recorder.since(baseline); len(got) != 0 {
		t.Fatalf("failed settings save emitted: %+v", got)
	}

	// Activation emits after the commit, deactivation first.
	baseline = recorder.count()
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got := recorder.since(baseline)
	if len(got) != 2 || got[0].Type != events.ThemeDeactivated || got[0].ResourceID != "default" || got[1].Type != events.ThemeActivated || got[1].ResourceID != "plain-journal" || got[0].Revision == "" || got[1].Revision == "" {
		t.Fatalf("activation events: %+v", got)
	}
	baseline = recorder.count()
	editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "plain-journal"})
	if again := recorder.since(baseline); len(again) != 0 {
		t.Fatalf("idempotent activation emitted: %+v", again)
	}

	// A broken candidate cannot become active and cannot emit success.
	if err := os.CopyFS(filepath.Join(data, "themes", "broken"), os.DirFS(filepath.Join(data, "themes", "plain-journal"))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "themes", "broken", "post.html"), []byte("{{.MissingSetting}}"), 0600); err != nil {
		t.Fatal(err)
	}
	baseline = recorder.count()
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "broken"}); w.Code != 400 {
		t.Fatalf("broken theme activated: %d %s", w.Code, w.Body.String())
	}
	if got := recorder.since(baseline); len(got) != 0 || a.publications.PublicTheme() != "plain-journal" {
		t.Fatalf("failed activation emitted or changed active theme: %+v", got)
	}

	// Redelivering the same committed event is a no-op for the dispatcher.
	firstEvent := recorder.snapshot()[0]
	before := recorder.count()
	if a.events.Publish(firstEvent) {
		t.Fatal("duplicate delivery accepted")
	}
	if recorder.count() != before {
		t.Fatal("duplicate delivery reached a sink")
	}
}

func TestBatchAndDateEvents(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	first := publishForTest(t, a, "first.md", nil)
	second := publishForTest(t, a, "second.md", nil)
	recorder := &eventRecorder{}
	a.events.Subscribe(recorder)
	baseline := recorder.count()
	paths := []string{"first.md", "second.md"}
	if w := editRequest(h, "POST", "/admin/api/publications/batch", map[string]any{"paths": paths, "enabled": false}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got := recorder.since(baseline)
	if len(got) != 2 {
		t.Fatalf("batch unpublish events: %+v", got)
	}
	seen := map[string]bool{got[0].ResourceID: true, got[1].ResourceID: true}
	if !seen[first.ID] || !seen[second.ID] || got[0].Type != events.PostUnpublished || got[1].Type != events.PostUnpublished {
		t.Fatalf("batch unpublish identities: %+v", got)
	}
	baseline = recorder.count()
	if w := editRequest(h, "POST", "/admin/api/publications/batch", map[string]any{"paths": paths, "enabled": true}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	got = recorder.since(baseline)
	if len(got) != 2 || got[0].Type != events.PostPublished || got[1].Type != events.PostPublished {
		t.Fatalf("batch publish events: %+v", got)
	}
	baseline = recorder.count()
	date := first.PublishedAt.Add(-48 * time.Hour)
	if w := editRequest(h, "PATCH", "/admin/api/publication", map[string]any{"path": "first.md", "publishedAt": date}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if got = recorder.since(baseline); len(got) != 1 || got[0].Type != events.PostUpdated || got[0].ResourceID != first.ID {
		t.Fatalf("date update event: %+v", got)
	}
	baseline = recorder.count()
	editRequest(h, "PATCH", "/admin/api/publication", map[string]any{"path": "first.md", "publishedAt": date})
	if got = recorder.since(baseline); len(got) != 0 {
		t.Fatalf("no-op date change emitted: %+v", got)
	}
}
