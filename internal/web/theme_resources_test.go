package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstalledThemeRunsOnSameHost(t *testing.T) {
	a, _, data := publishFixture(t)
	root := filepath.Join(data, "themes", "paper-notes")
	if err := os.CopyFS(root, os.DirFS("../../examples/themes/paper-notes")); err != nil {
		t.Fatal(err)
	}
	h := testHandler(t, a)
	const theme = "paper-notes"
	const module = "/theme-assets/paper-notes/interaction.mjs"
	const preview = "/admin/theme-preview/paper-notes"
	check := func(w *httptest.ResponseRecorder, preview bool, font float64) {
		t.Helper()
		if w.Code != 200 || w.Header().Get("Content-Security-Policy") != siteCSP {
			t.Fatal(w.Code, w.Header())
		}
		_, attr, ok := strings.Cut(w.Body.String(), `data-config="`)
		if !ok {
			t.Fatal("missing theme client")
		}
		attr, _, _ = strings.Cut(attr, `"`)
		var cfg struct {
			Theme   string
			Preview bool
			Modules []string
			Options map[string]any
		}
		if err := json.Unmarshal([]byte(html.UnescapeString(attr)), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Theme != theme || cfg.Preview != preview || len(cfg.Modules) != 1 || cfg.Modules[0] != module || len(cfg.Options) != 2 || cfg.Options["fontSize"] != font {
			t.Fatal(cfg)
		}
	}
	// One normal authenticated preview, no public preview service or consent step.
	if w := publicGet(a, preview); w.Code != 303 {
		t.Fatal(w.Code)
	}
	check(editRequest(h, "GET", preview, nil), true, 16)
	state := readThemeSettings(t, h, theme)
	check(editRequest(h, "POST", preview, map[string]any{"revision": state.Revision, "values": map[string]any{"fontSize": 20}}), true, 20)
	if strings.Contains(publicGet(a, "/").Body.String(), "ob-theme-client") {
		t.Fatal("preview activated theme")
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": theme}); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	check(publicGet(a, "/"), false, 16)
	for _, path := range []string{module, "/theme-client.mjs"} {
		w := publicGet(a, path)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
			t.Fatal(path, w.Code, w.Header())
		}
	}
	const replacement = `export function mount() {}`
	if err := os.WriteFile(filepath.Join(root, "assets", "interaction.mjs"), []byte(replacement), 0600); err != nil {
		t.Fatal(err)
	}
	check(publicGet(a, "/"), false, 16)
	if w := publicGet(a, module); w.Body.String() != replacement {
		t.Fatal("module update not visible")
	}
	if w := publicGet(a, "/admin/api/vault"); w.Code != 401 {
		t.Fatal("theme activation changed visitor permissions", w.Code)
	}
	if w := editRequest(h, "POST", "/admin/api/themes", map[string]string{"id": "default"}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if strings.Contains(publicGet(a, "/").Body.String(), "ob-theme-client") {
		t.Fatal("inactive theme still running")
	}
}

func TestThemeResourceManifest(t *testing.T) {
	a, _, data := publishFixture(t)
	root := filepath.Join(data, "themes", "resource")
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"index", "post", "page"} {
		write(name+".html", `<head></head><body>{{.View}}</body>`)
	}
	write("post.html", `<head></head><body><audio src="{{index .Media "music.ogg"}}"></audio></body>`)
	write("assets/music.ogg", "OggS")
	write("assets/read.css", "body{}")
	write("assets/read.mjs", "export const x=1")
	write("assets/hidden.ogg", "not public")
	if err := os.Symlink("read.mjs", filepath.Join(root, "assets", "alias.mjs")); err != nil {
		t.Fatal(err)
	}
	declare := func(text string) {
		write("theme.json", `{"name":"Resources","version":"1","apiVersion":2,"resources":[`+text+`]}`)
	}
	for _, spec := range []string{`{"type":"module","path":"alias.mjs"}`, `{"type":"module","path":"../read.mjs"}`, `{"type":"module","path":"read.css"}`, `{"type":"style","path":"read.css","views":["unknown"]}`, `{"type":"media","path":"read.mjs"}`, `{"type":"module","path":"read.mjs","views":[]}`, `{"type":"module","path":"read.mjs"},{"type":"module","path":"read.mjs"}`, `{"type":"module","path":"missing.mjs"}`} {
		declare(spec)
		if theme, err := a.loadPublicTheme("resource"); err == nil && a.validateTheme(theme) == nil {
			t.Fatal(spec)
		}
	}
	declare(`{"type":"media","path":"music.ogg"},{"type":"style","path":"read.css","views":["index"]},{"type":"module","path":"read.mjs","views":["post"]}`)
	if err := a.publications.SetPublicTheme("resource"); err != nil {
		t.Fatal(err)
	}
	post := publishForTest(t, a, "first.md", nil)
	if !strings.Contains(publicGet(a, "/").Body.String(), "read.css") || strings.Contains(publicGet(a, post.URL).Body.String(), "read.css") {
		t.Fatal("incorrect style scope")
	}
	if strings.Contains(publicGet(a, "/").Body.String(), "ob-theme-client") || !strings.Contains(publicGet(a, post.URL).Body.String(), "/theme-assets/resource/read.mjs") {
		t.Fatal("incorrect module scope")
	}
	if !strings.Contains(publicGet(a, post.URL).Body.String(), "/theme-media/resource/music.ogg") {
		t.Fatal("missing template media URL")
	}
	if publicGet(a, "/theme-media/resource/hidden.ogg").Code != 404 {
		t.Fatal("undeclared audio")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/theme-media/resource/music.ogg", nil)
	r.Header.Set("Range", "bytes=0-2")
	a.Handler().ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "Ogg" || w.Header().Get("Content-Type") != "audio/ogg" {
		t.Fatal(w.Code, w.Body.String())
	}
}
