package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"obblog/internal/publication"
)

func widgetFixture(t *testing.T) (*App, http.Handler, string, func(string, string)) {
	t.Helper()
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	installThemes(t, data)
	if err := a.publications.SetPublicTheme("plain-journal"); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(data, "themes", "plain-journal", name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return a, h, data, write
}

func TestWidgetNoInputsAndRecoverableSettings(t *testing.T) {
	a, h, data, _ := widgetFixture(t)
	installTestPlugin(t, data, "testplugin", 1000)
	manifest := filepath.Join(data, "plugins", "testplugin", "plugin.json")
	change := func(input string) {
		t.Helper()
		raw := `{"apiVersion":1,"name":"demo","version":"1","exec":"plugin.sh","capabilities":[{"id":"cards","kind":"cards.list","version":1,"label":"cards"` + input + `}]}`
		if err := os.WriteFile(manifest, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const typ = "plugin:testplugin:cards"
	for _, input := range []string{"", `,"input":[]`} {
		change(input)
		state := currentEditor(t, h)
		def, ok := widgetTypeFromCatalog(state.Catalog, typ)
		if !ok || def.Fields == nil || len(def.Fields) != 0 {
			t.Fatalf("missing empty array: %+v", def)
		}
		putAreas(t, h, state, map[string]any{"sidebar": []any{map[string]any{"id": "card", "type": typ, "title": "first", "settings": map[string]any{}}}}, 200)
		state = currentEditor(t, h)
		state.Widgets["sidebar"][0].Title = "second"
		state = putAreas(t, h, state, state.Widgets, 200)
		if currentEditor(t, h).Widgets["sidebar"][0].Title != "second" {
			t.Fatal("card was not editable")
		}
		putAreas(t, h, state, map[string]any{"sidebar": []any{}}, 200)
	}
	change(`,"input":null`)
	if state := currentEditor(t, h); len(state.Warnings) == 0 {
		t.Fatal("null input did not produce a catalog warning")
	}
	installTestPlugin(t, data, "testplugin", 1000)
	enablePluginForTest(t, h, "testplugin", nil, nil)
	putAreas(t, h, currentEditor(t, h), map[string]any{"sidebar": []any{pluginWidgetBody("card", "ok", 0, 1, "KEPT")}}, 200)
	change("") // The plugin no longer has the saved fields.
	state := currentEditor(t, h)
	if state.Unavailable["card"] == "" {
		t.Fatal("missing field mismatch warning")
	}
	state.Widgets["sidebar"] = append(fixtureAuthor("author"), state.Widgets["sidebar"]...)
	state = putAreas(t, h, state, state.Widgets, 200)
	state.Widgets["sidebar"][1].Settings["marker"] = "not-allowed"
	putAreas(t, h, state, state.Widgets, 400)
	removeTestPlugin(t, data, "testplugin")
	state = currentEditor(t, h)
	if state.Unavailable["card"] == "" || state.Widgets["sidebar"][1].Settings["marker"] != "KEPT" {
		t.Fatal(state)
	}
	state.Widgets["sidebar"][1].Title = "retained"
	state = putAreas(t, h, state, state.Widgets, 200)
	state.Widgets["sidebar"][1].ID = "forged"
	putAreas(t, h, state, state.Widgets, 400)
	installTestPlugin(t, data, "testplugin", 1000)
	if len(currentEditor(t, h).Unavailable) != 0 || pluginStartedLog(t, data, "testplugin") != "" {
		t.Fatal("recovery should not probe the plugin")
	}
	body := publicGet(a, "/").Body.String()
	if !strings.Contains(body, "Card 1 KEPT") || strings.Index(body, "retained") < strings.Index(body, "visible") {
		t.Fatal("parameters/order lost after recovery")
	}
}

func TestWidgetSlotQueryIsolation(t *testing.T) {
	a, h, _, write := widgetFixture(t)
	publishForTest(t, a, "first.md", nil)
	var body strings.Builder
	body.WriteString(`LAYOUT {{if eq .View "index"}}{{range .Slot "sidebar"}}{{.Title}}{{end}}{{end}}`)
	for i := range 32 {
		fmt.Fprintf(&body, `{{len (queryPosts (dict "q" "query-%d")).Items}}`, i)
	}
	write("index.html", body.String())
	list := func(start int) []any {
		var out []any
		for i := range 8 {
			out = append(out, map[string]any{"id": fmt.Sprintf("w%d", start+i), "type": "recent-posts", "title": fmt.Sprintf("recent-%d;", start+i), "settings": map[string]any{"count": start + i}})
		}
		return out
	}
	putAreas(t, h, currentEditor(t, h), map[string]any{"post.after": list(1)}, 200)
	for _, show := range []bool{false, true} {
		if show {
			putAreas(t, h, currentEditor(t, h), map[string]any{"sidebar": list(9)}, 200)
		}
		for _, w := range []*httptest.ResponseRecorder{publicGet(a, "/"), editRequest(h, "GET", "/admin/theme-preview/plain-journal?path=/", nil)} {
			if w.Code != 200 || !strings.Contains(w.Body.String(), "LAYOUT") || strings.Contains(w.Body.String(), "recent-9;") != show {
				t.Fatal(w.Code, w.Body)
			}
		}
	}
	write("index.html", body.String()+`{{range .Slot "post.after"}}{{.Title}}{{end}}`)
	if got := publicGet(a, "/").Body.String(); strings.Count(got, "recent-") != 8 || !strings.Contains(got, "LAYOUT") {
		t.Fatal("secondary query limit must isolate widgets", got)
	}
}

func TestWidgetLazySlotsCacheAndFallbackBudget(t *testing.T) {
	a, h, data, write := widgetFixture(t)
	installTestPlugin(t, data, "testplugin", 2000)
	enablePluginForTest(t, h, "testplugin", nil, nil)
	n := func() int { return pluginInvokedCount(t, data, "testplugin") }
	write("theme.json", `{"name":"Demo","apiVersion":2,"version":"1","widgetAreas":[{"id":"sidebar","label":"S"},{"id":"footer","label":"F"}]}`)
	write("index.html", `READY {{if .Post}}{{.Slot "sidebar"}}{{end}}`)
	var list []any
	for i := range 7 {
		list = append(list, pluginWidgetBody(fmt.Sprintf("card-%d", i), "ok", 0, 1, "ACTIVE"))
	}
	putAreas(t, h, currentEditor(t, h), map[string]any{"sidebar": list, "footer": []any{pluginWidgetBody("first", "ok", 0, 1, "FIRST"), pluginWidgetBody("second", "ok", 0, 1, "SECOND")}}, 200)
	if got := publicGet(a, "/"); got.Code != 200 || !strings.Contains(got.Body.String(), "READY") || pluginStartedLog(t, data, "testplugin") != "" {
		t.Fatal("unused slot launched a plugin")
	}
	write("index.html", `READY {{$area := "sidebar"}}{{len (.Slot $area)}}/{{len (.Slot "sidebar")}}`)
	if got := editRequest(h, "GET", "/admin/theme-preview/plain-journal", nil); got.Code != 200 || !strings.Contains(got.Body.String(), "0/0") || n() != 0 {
		t.Fatal("server preview called plugin", got.Body)
	}
	if got := publicGet(a, "/"); !strings.Contains(got.Body.String(), "7/7") || n() != 7 {
		t.Fatal(got.Body, n())
	}
	// tag -> archive -> builtin: the second attempt reuses the same slot, and
	// the final attempt may spend only one more call on the common footer.
	for _, name := range []string{"tag.html", "archive.html"} {
		write(name, `{{len (.Slot "sidebar")}}{{.Missing}}`)
	}
	w := publicGet(a, "/archives?tag=demo")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "FIRST") || strings.Contains(w.Body.String(), "SECOND") || n() != 15 {
		t.Fatal(w.Code, w.Body, n())
	}
	putAreas(t, h, currentEditor(t, h), map[string]any{"sidebar": []any{pluginWidgetBody("bad", "invalid", 0, 1, "BAD")}}, 200)
	if got := publicGet(a, "/"); !strings.Contains(got.Body.String(), "0/0") || n() != 16 {
		t.Fatal("failed slot was not memoized", got.Body, n())
	}
	if got := currentEditor(t, h); got.RuntimeErrors["bad"] == "" || n() != 16 {
		t.Fatal("missing diagnostic or editor probed the process", got.RuntimeErrors)
	}
	putAreas(t, h, currentEditor(t, h), map[string]any{"sidebar": []any{pluginWidgetBody("bad", "ok", 0, 1, "OK")}}, 200)
	publicGet(a, "/")
	if currentEditor(t, h).RuntimeErrors["bad"] != "" {
		t.Fatal("successful call did not clear diagnostic")
	}
}

func TestWidgetCancellationAndDeadline(t *testing.T) {
	a, h, data, write := widgetFixture(t)
	installTestPlugin(t, data, "testplugin", 3000)
	enablePluginForTest(t, h, "testplugin", nil, nil)
	write("index.html", `BODY {{len (.Slot "sidebar")}}`)
	putAreas(t, h, currentEditor(t, h), map[string]any{"sidebar": []any{pluginWidgetBody("slow", "sleep", 2500, 1, "SLOW"), pluginWidgetBody("late", "ok", 0, 1, "LATE")}}, 200)
	n := func() int { return pluginInvokedCount(t, data, "testplugin") }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	w := httptest.NewRecorder()
	handler := a.Handler()
	go func() { defer close(done); handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil)) }()
	waitFor(t, 2*time.Second, func() bool { return n() > 0 })
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request cancellation ignored")
	}
	if n() != 1 || w.Code != 200 || !strings.Contains(w.Body.String(), "BODY 0") {
		t.Fatal(n(), w.Body)
	}
	a.pluginRenderBudget = 500 * time.Millisecond
	start := time.Now()
	w = publicGet(a, "/")
	if n() != 2 || time.Since(start) > 2*time.Second || w.Code != 200 || !strings.Contains(w.Body.String(), "BODY 0") {
		t.Fatal("page-wide deadline", n(), w.Body)
	}
}

func TestWidgetFallbackUsesOriginalAreas(t *testing.T) {
	a, h, _, write := widgetFixture(t)
	post := publishForTest(t, a, "first.md", nil)
	page := decodePageResponse[pageDetail](t, editRequest(h, "POST", pagesAPI, map[string]string{"slug": "test", "title": "Page", "source": "DETAIL"}), 201)
	saveWidgets(t, h, "default", map[string]any{"footer": fixtureAuthor("other-footer"), "post.after": fixtureAuthor("shared-slot")})
	nav := menuEditorRequest(t, h, nil)
	nav.Menus = []publication.Menu{{ID: "nav", Name: "Top", Items: []publication.MenuItem{{Title: "SAVED-NAV", Type: "home", Children: []publication.MenuItem{}}}}}
	nav.Bindings["primary"] = "nav"
	menuEditorRequest(t, h, &nav.menuUpdate)
	for _, name := range []string{"post.html", "page.html"} {
		write(name, `{{.NotDefined}}`)
	}
	for _, tc := range []struct {
		path, marker string
		status       int
	}{{"/", "First article", 200}, {"/archives", "First article", 200}, {post.URL, "Complete article body", 200}, {page.URL, "DETAIL", 200}, {"/missing", "404", 404}} {
		w := publicGet(a, tc.path)
		body := w.Body.String()
		if w.Code != tc.status || !strings.Contains(body, tc.marker) || !strings.Contains(body, "SAVED-NAV") || strings.Contains(body, "other-footer") || strings.Contains(body, "shared-slot") != (tc.path == post.URL) {
			t.Fatalf("%s: %d %s", tc.path, w.Code, body)
		}
	}
}
