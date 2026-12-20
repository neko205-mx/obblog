package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type themeSettingsResponse struct {
	Warnings     []string
	ID, Revision string
	Groups       []themeSettingsGroup
	Values       map[string]any
}

func readThemeSettings(t *testing.T, h http.Handler, id string) themeSettingsResponse {
	t.Helper()
	state := decodePageResponse[themeSettingsResponse](t, editRequest(h, "GET", "/admin/api/themes/"+id+"/settings", nil), 200)
	if state.ID != id || state.Revision == "" || len(state.Groups) == 0 || state.Values == nil {
		t.Fatalf("missing editor data: %+v", state)
	}
	return state
}

func TestThemeSettingsPreviewSaveAndSwitch(t *testing.T) {
	a, _, data := publishFixture(t)
	post := publishForTest(t, a, "first.md", nil)
	h := testHandler(t, a)
	for _, id := range []string{"plain-journal", "paper-notes"} {
		if err := os.CopyFS(filepath.Join(data, "themes", id), os.DirFS("../../examples/themes/"+id)); err != nil {
			t.Fatal(err)
		}
	}
	if w := editRequest(h, "POST", pagesAPI, map[string]string{"slug": "about", "title": "About", "source": "## About\n\nHello"}); w.Code != 201 {
		t.Fatal(w.Body.String())
	}
	const id = "paper-notes"
	const api = "/admin/api/themes/" + id + "/settings"
	const preview = "/admin/theme-preview/" + id
	initial := readThemeSettings(t, h, id)
	draft := map[string]any{"revision": initial.Revision, "values": map[string]any{
		"social":      []any{map[string]string{"label": "M1 <note>", "link": "https://example.org/first"}, map[string]string{"label": "last", "link": "/archives"}},
		"showOutline": false, "fontSize": 17.5, "markerColor": "#aabbcc",
	}}
	for _, endpoint := range []string{api, "/admin/theme-settings.mjs"} {
		if w := publicGet(a, endpoint); w.Code != 401 {
			t.Fatal("unprotected", endpoint, w.Code)
		}
	}
	if w := editRequest(a.Handler(), "PUT", api, draft); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := editRequest(a.Handler(), "POST", preview, draft); w.Code == 200 {
		t.Fatal("unauthenticated preview")
	}
	if w := editRequest(h, "GET", "/admin/theme-settings.mjs", nil); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
		t.Fatal(w.Code, w.Header())
	}
	paths := []string{"/", post.URL, "/pages/about", "/archives"}
	check := func(path, html string) {
		t.Helper()
		if !strings.Contains(html, "M1 &lt;note&gt;") || strings.Index(html, "example.org/first") >= strings.LastIndex(html, ">last</a>") || strings.Contains(html, "ZgotmplZ") || !strings.Contains(html, "#aabbcc") {
			t.Fatalf("%s: %s", path, html)
		}
		if path == post.URL && (!strings.Contains(html, "17.5px") || strings.Contains(html, "paper-outline")) {
			t.Fatal("reading options not applied", html)
		}
	}
	for _, path := range paths {
		w := editRequest(h, "POST", preview+"?"+url.Values{"path": {path}}.Encode(), draft)
		if w.Code != 200 || w.Header().Get("Content-Security-Policy") != siteCSP {
			t.Fatal(w.Code, w.Body.String())
		}
		check(path, w.Body.String())
	}
	if w := editRequest(h, "POST", preview+"?path=/admin/", draft); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if after := readThemeSettings(t, h, id); after.Revision != initial.Revision || after.Values["showOutline"] != true {
		t.Fatal("preview saved draft")
	}
	if w := editRequest(h, "GET", preview, nil); strings.Contains(w.Body.String(), "M1 &lt;") {
		t.Fatal("draft crossed requests")
	}
	saved := decodePageResponse[themeSettingsResponse](t, editRequest(h, "PUT", api, draft), 200)
	if saved.Revision == initial.Revision || saved.Values["showOutline"] != false || a.publications.PublicTheme() != defaultPublicTheme {
		t.Fatal(saved)
	}
	for endpoint, method := range map[string]string{api: "PUT", preview: "POST"} {
		if w := editRequest(h, method, endpoint, draft); w.Code != 409 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	activate := func(name string) {
		t.Helper()
		if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": name}); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	activate(id)
	for _, path := range paths {
		check(path, publicGet(a, path).Body.String())
	}
	activate("plain-journal")
	journal := readThemeSettings(t, h, "plain-journal")
	journal.Values["featured"] = []any{map[string]string{"title": "Featured card"}}
	if w := editRequest(h, "PUT", "/admin/api/themes/plain-journal/settings", map[string]any{"revision": journal.Revision, "values": journal.Values}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if body := publicGet(a, "/").Body.String(); !strings.Contains(body, "Featured card") || strings.Contains(body, "example.org/first") {
		t.Fatal(body)
	}
	activate(id)
	reopened := reopenRuntime(t, data).app
	check("/", publicGet(reopened, "/").Body.String())
	if after := readThemeSettings(t, testHandler(t, reopened), id); after.Revision != saved.Revision {
		t.Fatal("revision changed on reopen")
	}
}

func TestThemeSettingsRejectInvalidSave(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	const id = "plain-journal"
	const api = "/admin/api/themes/" + id + "/settings"
	root := filepath.Join(data, "themes", id)
	if err := os.CopyFS(root, os.DirFS("../../examples/themes/"+id)); err != nil {
		t.Fatal(err)
	}
	state := readThemeSettings(t, h, id)
	for _, values := range []any{nil, map[string]any{"admin": true}, map[string]any{"showExcerpts": 0}, map[string]any{"featured": []any{map[string]string{"image": "missing.png"}}}} {
		if w := editRequest(h, "PUT", api, map[string]any{"values": values, "revision": state.Revision}); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := editRequest(h, "PUT", api, map[string]any{"values": state.Values}); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte(`{{if .Options.showExcerpts}}OK{{else}}{{.MissingField}}{{end}}`), 0600); err != nil {
		t.Fatal(err)
	}
	draft := map[string]any{"revision": state.Revision, "values": map[string]any{"showExcerpts": false}}
	if w := editRequest(h, "PUT", api, draft); w.Code != 400 {
		t.Fatal("broken conditional template saved", w.Code)
	}
	if after := readThemeSettings(t, h, id); after.Revision != state.Revision {
		t.Fatal("failed save changed settings")
	}
	if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(`{"groups":[{"id":"home","title":"Home","fields":[{"id":"showExcerpts","type":"boolean","label":"Show","default":true}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if w := editRequest(h, "PUT", api, draft); w.Code != 409 {
		t.Fatal("changed schema accepted stale draft", w.Code)
	}
	for _, manifest := range []string{`{"name":"test","version":"1","apiVersion":1}`, `{"name":"test","version":"1","apiVersion":2,"id":"bogus"}`, `{"name":"test","version":"1","apiVersion":2,"settings":"../settings.json"}`} {
		if err := os.WriteFile(filepath.Join(root, "theme.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id}); w.Code != 400 {
			t.Fatal(manifest, w.Code)
		}
	}
}

func TestThemeSettingsOptionalAndDamaged(t *testing.T) {
	a, _, data := publishFixture(t)
	h := testHandler(t, a)
	const id = "no-options"
	root := filepath.Join(data, "themes", id)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"theme.json": `{"name":"Minimal","version":"1","apiVersion":2}`,
		"index.html": `{{.Site.Title}}`, "post.html": `{{.Post.Title}}`, "page.html": `{{.Page.Title}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if w := editRequest(h, "GET", "/admin/api/themes/"+id+"/settings", nil); w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": id}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := os.WriteFile(filepath.Join(root, "theme.json"), []byte(`{"name":"Minimal","version":"1","apiVersion":2,"settings":"missing.json"}`), 0600); err != nil {
		t.Fatal(err)
	}
	status := decodePageResponse[struct {
		Active, Effective string
		Themes            []publicThemeInfo
	}](t, editRequest(h, "GET", "/admin/api/themes", nil), 200)
	if status.Active != id || status.Effective != defaultPublicTheme || len(status.Themes) != 2 || status.Themes[1].Error == "" {
		t.Fatalf("missing declaration did not trigger fallback: %+v", status)
	}
	if w := publicGet(a, "/"); w.Code != 200 || !strings.Contains(w.Body.String(), "/blog.css") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestThemeSettingsConcurrentBuiltinPreviews(t *testing.T) {
	a, _, _ := publishFixture(t)
	h := testHandler(t, a)
	const api = "/admin/api/themes/default/settings"
	state := readThemeSettings(t, h, "default")
	request := func(notice string) map[string]any {
		return map[string]any{"revision": state.Revision, "values": map[string]any{"notice": notice}}
	}
	if w := editRequest(h, "PUT", api, request("saved-notice")); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	state = readThemeSettings(t, h, "default")
	for _, marker := range []string{"draft-one", "draft-two"} {
		handler := testHandler(t, a)
		t.Run(marker, func(t *testing.T) {
			t.Parallel()
			w := editRequest(handler, "POST", "/admin/theme-preview/default", request(marker))
			live := publicGet(a, "/").Body.String()
			if w.Code != 200 || !strings.Contains(w.Body.String(), marker) || strings.Contains(live, "draft-") || !strings.Contains(live, "saved-notice") {
				t.Fatal(w.Code, w.Body.String(), live)
			}
		})
	}
}
