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

func TestResourceConsentAndIsolation(t *testing.T) {
	data := t.TempDir()
	rt := configuredRuntime(t, t.TempDir(), data)
	root := filepath.Join(data, "themes", "paper-notes")
	if err := os.CopyFS(root, os.DirFS("../../examples/themes/paper-notes")); err != nil {
		t.Fatal(err)
	}
	const id = "paper-notes"
	const status = "/admin/api/themes"
	const consent = status + "/" + id + "/scripts"
	if err := rt.app.publications.SetPublicTheme(id); err != nil {
		t.Fatal(err)
	}
	if w := publicGet(rt.app, "/"); w.Code != 200 || strings.Contains(w.Body.String(), "ob-theme-client") || w.Header().Get("Content-Security-Policy") != externalThemeCSP {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := editRequest(testHandler(t, rt.app), "PUT", consent, map[string]any{"revision": "x", "enabled": true}); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if err := rt.ConfigureOrigins(readerHost, managerHost, ""); err != nil {
		t.Fatal(err)
	}
	c := managerLogin(t, rt)
	admin := func(method, path string, body any) *httptest.ResponseRecorder {
		return originCall(rt, managerHost, method, path, managerHost, c, body)
	}
	get := func(path string) *httptest.ResponseRecorder {
		return originCall(rt, readerHost, "GET", path, "", nil, nil)
	}
	info := func(w *httptest.ResponseRecorder) publicThemeInfo {
		t.Helper()
		out := decodePageResponse[struct {
			Themes       []publicThemeInfo
			PublicOrigin string
		}](t, w, 200)
		if out.PublicOrigin != readerHost {
			t.Fatal(out)
		}
		for _, theme := range out.Themes {
			if theme.ID == id && theme.Error == "" && len(theme.Modules) == 1 && theme.ScriptRevision != "" {
				return theme
			}
		}
		t.Fatal(out)
		return publicThemeInfo{}
	}
	state := info(admin("GET", status, nil))
	if state.ScriptsEnabled {
		t.Fatal(state)
	}
	grant := func(rev string, enabled bool) *httptest.ResponseRecorder {
		return admin("PUT", consent, map[string]any{"enabled": enabled, "revision": rev})
	}
	if w := originCall(rt, managerHost, "PUT", consent, managerHost, nil, nil); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := originCall(rt, managerHost, "PUT", consent, readerHost, c, nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := admin("PUT", consent, map[string]any{"revision": state.ScriptRevision}); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if get("/theme-preview/"+id).Code != 404 || strings.Contains(get("/").Body.String(), "ob-theme-client") {
		t.Fatal("implicit execution")
	}
	saved := info(grant(state.ScriptRevision, true))
	if !saved.ScriptsEnabled || saved.ScriptRevision == state.ScriptRevision {
		t.Fatal(saved)
	}
	if w := grant(state.ScriptRevision, false); w.Code != 409 {
		t.Fatal(w.Code)
	}
	type clientConfig struct {
		Theme, Revision, View string
		Preview               bool
		Modules               []string
		Options               map[string]any
	}
	check := func(path string, preview bool) clientConfig {
		t.Helper()
		w := get(path)
		text := w.Body.String()
		policy := w.Header().Get("Content-Security-Policy")
		if w.Code != 200 || !strings.Contains(policy, "script-src 'nonce-") || !strings.Contains(policy, "worker-src 'none'") || !strings.Contains(policy, "connect-src 'self'") || strings.Contains(text, "/admin/") {
			t.Fatal(w.Code, policy, text)
		}
		_, attr, ok := strings.Cut(text, `data-config="`)
		if !ok {
			t.Fatal(text)
		}
		attr, _, _ = strings.Cut(attr, `"`)
		var cfg clientConfig
		if err := json.Unmarshal([]byte(html.UnescapeString(attr)), &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Preview != preview || cfg.Theme != id || len(cfg.Modules) != 1 || len(cfg.Options) != 2 || cfg.Options["fontSize"] == nil || cfg.Options["audioURL"] == nil || cfg.Revision == saved.ScriptRevision {
			t.Fatal(cfg)
		}
		return cfg
	}
	cfg := check("/", false)
	check("/theme-preview/"+id+"?path=/archives", true)
	if get("/theme-preview/"+id+"?path=/admin/api/settings").Code != 404 || originCall(rt, readerHost, "POST", "/theme-preview/"+id, readerHost, c, map[string]string{"values": "draft"}).Code != 404 {
		t.Fatal("private target or draft preview")
	}
	if w := admin("GET", "/admin/theme-preview/"+id, nil); w.Code != 200 || strings.Contains(w.Body.String(), "ob-theme-client") || w.Header().Get("Content-Security-Policy") != externalThemeCSP {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{cfg.Modules[0], "/theme-client.mjs"} {
		if w := get(path); w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
			t.Fatal(path, w.Code, w.Header())
		}
		if admin("GET", path, nil).Code != 404 {
			t.Fatal("module served on admin")
		}
	}
	if get("/theme-assets/"+id+"/interaction.mjs").Code != 404 || get(cfg.Modules[0]+".old").Code != 404 {
		t.Fatal("module exposed as static file")
	}
	other := configuredRuntime(t, t.TempDir(), t.TempDir())
	if err := os.CopyFS(filepath.Join(other.dir, "themes", id), os.DirFS(root)); err != nil {
		t.Fatal(err)
	}
	if theme, err := other.app.loadPublicTheme(id); err != nil || theme.info.ScriptsEnabled {
		t.Fatal("cross-site consent", err)
	}
	reopened := reopenRuntime(t, data)
	if w := runtimeRequest(reopened, "GET", "/", nil, nil); strings.Contains(w.Body.String(), "ob-theme-client") {
		t.Fatal("same-origin restart enabled scripts")
	}
	if err := reopened.ConfigureOrigins(readerHost, managerHost, ""); err != nil {
		t.Fatal(err)
	}
	if w := originCall(reopened, readerHost, "GET", cfg.Modules[0], "", nil, nil); w.Code != 200 {
		t.Fatal("lost approval on reload", w.Code)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "interaction.mjs"), []byte(`export function mount(){}`), 0600); err != nil {
		t.Fatal(err)
	}
	if get(cfg.Modules[0]).Code != 404 || get("/theme-preview/"+id).Code != 404 || strings.Contains(get("/").Body.String(), "ob-theme-client") {
		t.Fatal("changed module kept previous grant")
	}
	if grant(saved.ScriptRevision, true).Code != 409 {
		t.Fatal("stale consent")
	}
	changed := info(admin("GET", status, nil))
	if changed.ScriptsEnabled {
		t.Fatal(changed)
	}
	active := info(grant(changed.ScriptRevision, true))
	next := check("/", false)
	if next.Revision == cfg.Revision {
		t.Fatal(next)
	}
	if info(grant(active.ScriptRevision, false)).ScriptsEnabled || get(next.Modules[0]).Code != 404 {
		t.Fatal("revocation failed")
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
		if _, err := a.loadPublicTheme("resource"); err == nil {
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
